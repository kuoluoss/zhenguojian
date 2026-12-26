package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"duanjuapp/native/core/hgsign"
)

// 红果 V5 播放/详情请求（v04.10.03 Medusa/Helios/Khronos 签名）。
//
// 2026-12-24 起旧六头 sign6 失效：详情/推荐返回 110001，旧视频接口返回 200 空体。
// 当前有效的协议是：先用平台 device_register 注册匿名身份（device_id/iid/cdid），
// 然后明文 JSON POST reading.snssdk.com/novel/player/video_model/v1/，
// 签名头 x-khronos/x-helios/x-medusa 由 hgsign 生成。
// 参考：hongguo-web 1.4.7（MIT；其中 portable signer 为 GPL，未引入）；
// hgsign 来自 MyDouyin（Apache-2.0），源码与许可随包放在 core/hgsign 下。

const (
	hongguoV5SingleModelAPI = "https://reading.snssdk.com/novel/player/video_model/v1/"
	hongguoV5AppVersion     = "7.3.9.32"
	hongguoV5AppVersionCode = "73932"
	hongguoV5SingleUA       = "com.phoenix.read/71332 (Linux; U; Android 16; zh_CN; 25053RT47C; Build/BP2A.250605.031.A3; Cronet/TTNetVersion:04657795 2026-01-23 QuicVersion:c67e9834 2025-09-08)"
)

// hongguoV5EmptyResponse 是 V5 取流的限流信号：网关以「200 + 空体」或 429/403
// 表达节流。上层据此跳过旧矩阵组合风暴（风暴会延长封禁窗口），只做退避重试。
var hongguoV5EmptyResponse = errors.New("红果取流接口限流（网关返回空体或 429/403）")

// 限流冷却：一次限流确认后 60 秒内不再请求 V5 单集接口，避免用户连点重试继续加重封禁。
const hongguoV5LimitCooldown = 60 * time.Second

var (
	hongguoV5LimitMu    sync.Mutex
	hongguoV5LimitUntil time.Time
)

func hongguoV5LimitCooldownLeft() time.Duration {
	hongguoV5LimitMu.Lock()
	defer hongguoV5LimitMu.Unlock()
	return time.Until(hongguoV5LimitUntil)
}

func hongguoV5MarkLimited() {
	hongguoV5LimitMu.Lock()
	hongguoV5LimitUntil = time.Now().Add(hongguoV5LimitCooldown)
	hongguoV5LimitMu.Unlock()
}

func hongguoV5ClearLimit() {
	hongguoV5LimitMu.Lock()
	hongguoV5LimitUntil = time.Time{}
	hongguoV5LimitMu.Unlock()
}

// hongguoV5SingleMedia 用注册匿名身份 + V5 签名取单集片源模型，并按既有选流规则返回 providerMedia。
//
// 与矩阵链路共用 hongguoMediaFromModel：主选流 → fallback_api → fplay 兜底，
// 缺任何一段时 V5 链路都能接上（此前 V5 链路漏掉 fplay，导致 fallback 也缺直链时直接失败）。
func (downloader *Downloader) hongguoV5SingleMedia(ctx context.Context, videoID string) (providerMedia, error) {
	model, err := downloader.hongguoV5SingleModel(ctx, videoID)
	if err != nil {
		return providerMedia{}, err
	}
	return downloader.hongguoMediaFromModel(ctx, model)
}

// hongguoV5SingleModel 发单集取流请求（含空体退避重试）。
//
// 2026-12-25：空体「200 + 0 字节」是网关限流的典型表现。旧实现在 V5 单次失败后
// 立即跑旧矩阵 8 组合 + 换身份轰炸，反而触发更长冷却，越失败越被禁。
// 现改为：V5 空体时先退避重试 1 次，仍失败返回可识别错误，由上层决定是否走矩阵。
func (downloader *Downloader) hongguoV5SingleModel(ctx context.Context, videoID string) (map[string]any, error) {
	if !hongguoNumericID.MatchString(videoID) {
		return nil, errors.New("红果视频 ID 无效")
	}
	if left := hongguoV5LimitCooldownLeft(); left > 0 {
		return nil, fmt.Errorf("%w（冷却中，约 %d 秒后可重试）", hongguoV5EmptyResponse, int(left.Seconds())+1)
	}
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			select {
			case <-time.After(3 * time.Second):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if err := hongguoAppThrottle(ctx); err != nil {
			return nil, err
		}
		model, err := downloader.hongguoV5SingleModelOnce(ctx, videoID)
		if err == nil {
			hongguoV5ClearLimit()
			return model, nil
		}
		if !errors.Is(err, hongguoV5EmptyResponse) {
			return nil, err
		}
		// 限流可能绑定在当前匿名身份上（实测强杀重开 App 后即恢复）：换一个
		// 新注册的匿名身份再试一次，而不是继续用被限的那个身份空转。
		resetHongguoPlaybackIdentity()
	}
	hongguoV5MarkLimited()
	return nil, hongguoV5EmptyResponse
}

// hongguoV5SingleModelOnce 发一次单集取流请求。
func (downloader *Downloader) hongguoV5SingleModelOnce(ctx context.Context, videoID string) (map[string]any, error) {
	deviceID, installID, err := downloader.hongguoPlaybackIdentity(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	ts := strconv.FormatInt(now/1000, 10)
	cdid := hongguoPlaybackCDID()
	pairs := [][2]string{
		{"ac", "wifi"}, {"channel", "update_64"}, {"aid", "8662"}, {"app_name", "novelread"},
		{"version_code", hongguoV5AppVersionCode}, {"version_name", hongguoV5AppVersion},
		{"device_platform", "android"}, {"os", "android"}, {"ssmix", "a"},
		{"device_type", "25053RT47C"}, {"device_brand", "Redmi"}, {"language", "zh"},
		{"os_api", "36"}, {"os_version", "16"},
		{"manifest_version_code", hongguoV5AppVersionCode}, {"resolution", "1280*2772"}, {"dpi", "520"},
		{"update_version_code", hongguoV5AppVersionCode}, {"host_abi", "arm64-v8a"}, {"dragon_device_type", "phone"},
		{"pv_player", hongguoV5AppVersionCode}, {"compliance_status", "0"}, {"need_personal_recommend", "1"},
		{"player_so_load", "1"}, {"is_android_pad_screen", "0"},
		{"iid", installID}, {"cdid", cdid}, {"device_id", deviceID}, {"ts", ts},
	}
	payload, err := json.Marshal(map[string]any{
		"video_id": videoID, "content_type": 1,
		"biz_param": map[string]any{
			"detail_page_version": 0, "device_level": 3, "disable_digg_stat": false,
			"need_all_video_definition": true, "need_mp4_align": false,
			"use_os_player": false, "use_server_dns": false, "video_platform": 1024,
		},
	})
	if err != nil {
		return nil, err
	}
	query, headers, err := hgsign.SignPlaybackV5(pairs, now, payload, hgsign.DefaultPlaybackProfile(), nil)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, hongguoV5SingleModelAPI+"?"+query, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	request.Header.Set("User-Agent", hongguoV5SingleUA)
	request.Header.Set("Accept", "application/json; charset=utf-8,application/x-protobuf")
	request.Header.Set("Content-Type", "application/json; charset=UTF-8")
	request.Header.Set("x-xs-from-web", "0")
	request.Header.Set("x-ss-req-ticket", strconv.FormatInt(now, 10))
	request.Header.Set("x-tt-request-tag", "t=0;n=0")
	request.Header.Set("sdk-version", "2")
	request.Header.Set("passport-sdk-version", "50561")
	request.Header.Set("x-vc-bdturing-sdk-version", "3.7.2.cn")
	request.Header.Set("x-tt-dt", "")
	response, err := downloader.doPreparedCatalogRequest(request, 20*time.Second, nil)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	content, err := io.ReadAll(io.LimitReader(response.Body, providerMaxBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		if response.StatusCode == http.StatusTooManyRequests || response.StatusCode == http.StatusForbidden {
			return nil, fmt.Errorf("%w: HTTP %d", hongguoV5EmptyResponse, response.StatusCode)
		}
		return nil, fmt.Errorf("红果取流接口 HTTP %d", response.StatusCode)
	}
	if len(content) == 0 {
		return nil, hongguoV5EmptyResponse
	}
	var parsed map[string]any
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.UseNumber()
	if err := decoder.Decode(&parsed); err != nil || parsed == nil {
		return nil, errors.New("红果取流接口返回格式异常")
	}
	if code := mapString(parsed, "code", "Code"); code != "" && code != "0" {
		return nil, fmt.Errorf("红果取流接口暂不可用（%s）", truncate(code, 20))
	}
	model := hongguoVideoModel(nestedMap(parsed, "data")["video_model"])
	if len(model) == 0 {
		return nil, errors.New("红果取流接口未返回片源模型")
	}
	return model, nil
}

// hongguoV5Detail 用 V5 签名取单剧详情（App 接口），解析出可播放分集。
func (downloader *Downloader) hongguoV5Detail(ctx context.Context, seriesID string) (hongguoDetailEntry, error) {
	if !hongguoNumericID.MatchString(seriesID) {
		return hongguoDetailEntry{}, errors.New("红果剧集 ID 无效")
	}
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			select {
			case <-time.After(650 * time.Millisecond):
			case <-ctx.Done():
				return hongguoDetailEntry{}, ctx.Err()
			}
		}
		deviceID, installID, err := downloader.hongguoPlaybackIdentity(ctx)
		if err != nil {
			return hongguoDetailEntry{}, err
		}
		now := time.Now().UnixMilli()
		ts := strconv.FormatInt(now/1000, 10)
		cdid := hongguoPlaybackCDID()
		pairs := [][2]string{
			{"ac", "wifi"}, {"channel", "update_64"}, {"aid", "8662"}, {"app_name", "novelread"},
			{"version_code", hongguoV5AppVersionCode}, {"version_name", hongguoV5AppVersion},
			{"device_platform", "android"}, {"os", "android"}, {"ssmix", "a"},
			{"device_type", "25053RT47C"}, {"device_brand", "Redmi"}, {"language", "zh"},
			{"os_api", "36"}, {"os_version", "16"},
			{"manifest_version_code", hongguoV5AppVersionCode}, {"resolution", "1280*2772"}, {"dpi", "520"},
			{"update_version_code", hongguoV5AppVersionCode}, {"host_abi", "arm64-v8a"}, {"dragon_device_type", "phone"},
			{"pv_player", hongguoV5AppVersionCode}, {"compliance_status", "0"}, {"need_personal_recommend", "1"},
			{"player_so_load", "1"}, {"is_android_pad_screen", "0"},
			{"iid", installID}, {"cdid", cdid}, {"device_id", deviceID}, {"ts", ts},
		}
		payload, err := json.Marshal(map[string]any{
			"series_id": seriesID,
			"biz_param": map[string]any{"video_id_type": 1, "source": 5, "detail_page_version": 0},
		})
		if err != nil {
			return hongguoDetailEntry{}, err
		}
		query, headers, err := hgsign.SignPlaybackV5(pairs, now, payload, hgsign.DefaultPlaybackProfile(), nil)
		if err != nil {
			return hongguoDetailEntry{}, err
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://reading.snssdk.com/novel/player/video_detail/v1/?"+query, bytes.NewReader(payload))
		if err != nil {
			return hongguoDetailEntry{}, err
		}
		for key, value := range headers {
			request.Header.Set(key, value)
		}
		request.Header.Set("User-Agent", hongguoV5SingleUA)
		request.Header.Set("Accept", "application/json; charset=utf-8,application/x-protobuf")
		request.Header.Set("Content-Type", "application/json; charset=UTF-8")
		request.Header.Set("x-xs-from-web", "0")
		request.Header.Set("x-ss-req-ticket", strconv.FormatInt(now, 10))
		request.Header.Set("x-tt-request-tag", "t=0;n=0")
		request.Header.Set("sdk-version", "2")
		request.Header.Set("passport-sdk-version", "50561")
		request.Header.Set("x-vc-bdturing-sdk-version", "3.7.2.cn")
		request.Header.Set("x-tt-dt", "")
		response, err := downloader.doPreparedCatalogRequest(request, 20*time.Second, nil)
		if err != nil {
			return hongguoDetailEntry{}, err
		}
		content, readErr := io.ReadAll(io.LimitReader(response.Body, providerMaxBodyBytes+1))
		response.Body.Close()
		if readErr != nil {
			return hongguoDetailEntry{}, readErr
		}
		if response.StatusCode != http.StatusOK {
			return hongguoDetailEntry{}, fmt.Errorf("红果详情接口 HTTP %d", response.StatusCode)
		}
		if len(content) == 0 {
			return hongguoDetailEntry{}, errors.New("红果详情接口未返回数据")
		}
		var parsed map[string]any
		decoder := json.NewDecoder(bytes.NewReader(content))
		decoder.UseNumber()
		if err := decoder.Decode(&parsed); err != nil || parsed == nil {
			return hongguoDetailEntry{}, errors.New("红果详情接口返回格式异常")
		}
		if code := mapString(parsed, "code", "Code"); code != "" && code != "0" {
			return hongguoDetailEntry{}, fmt.Errorf("红果详情接口暂不可用（%s）", truncate(code, 20))
		}
		entry, err := parseHongguoAppDetail(parsed, seriesID)
		if err == nil {
			entry.ExpiresAt = time.Now().Add(5 * time.Minute)
			return entry, nil
		}
		if attempt == 1 {
			return hongguoDetailEntry{}, err
		}
	}
	return hongguoDetailEntry{}, errors.New("红果详情接口暂不可用")
}
