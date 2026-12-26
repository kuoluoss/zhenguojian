package core

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// 蓝果短剧（languo.ai）站源实现（0.7.19）。
//
// 站点结构（2026-11-11 实测）：
//   - 列表：`/duanju/`，分页 `/duanju/{n}/`（每页约 25 部）
//   - 排行：`/ranking/`，热门 `/duanju/hot/`
//   - 搜索：`/search/?q=关键词`
//   - 详情：`/video/{id}/`，分集 `/video/{id}/ep-{n}/`
//
// 页面是服务端渲染的 HTML，详情页内嵌 JSON：
//   `"epPlaySrcs":{"1":"https://...m3u8","2":"..."}`
// 播放地址是标准 HLS（m3u8 + AES-128，密钥在播放列表内），**无需 Referer**、
// 无需签名 —— 是目前各站源里取流最简单的一个。
//
// 注意：`auth_key` 有时效（实测约 1~2 小时），播放地址必须即时解析、不可长缓存。

const (
	sourceLanguo = "languo"
	// 站点已从 languo.ai 迁到 languodrama.com：旧域名返回 301 跨域跳转，
	// 而主 client 的 CheckRedirect 明确禁止跨主机跳转（防 SSRF），
	// 继续用旧域名会稳定报「蓝果站点访问失败：languo.ai HTTP 404」。
	languoBaseURL = "https://languodrama.com"
	// 蓝果封面图 CDN：列表卡片的 data-src 与详情 JSON 的相对 cover 都落在这里。
	// （2026-12-25 实测：详情相对路径拼到 languodrama.com 会 404，拼到该 CDN 才 200。）
	languoCoverBaseURL = "https://pic.bnghgs.cn"
	languoChannel      = "蓝果短剧"
)

var (
	languoVideoLinkPattern = regexp.MustCompile(`href="(/video/(\d+)/)"`)
	languoTitlePattern     = regexp.MustCompile(`<strong>([^<]{1,120})</strong>`)
	languoCardPattern      = regexp.MustCompile(`(?s)<article class="ll-card"[^>]*>.*?</article>`)
	languoCardH3Pattern    = regexp.MustCompile(`<h3>([^<]{1,120})</h3>`)
	languoCardTrackPattern = regexp.MustCompile(`data-track-title="([^"]{1,120})"`)
	languoCardAltPattern   = regexp.MustCompile(`alt="([^"]{1,120})"`)
	// 列表卡片封面是懒加载：src 是占位图，真地址在 data-src（带 auth_key，去掉 query 仍 200）。
	languoCardDataSrcPattern = regexp.MustCompile(`data-src="([^"]{1,1000})"`)
	// 详情页主海报（JSON cover 缺失时的兜底）。
	languoDetailPosterPattern = regexp.MustCompile(`(?s)<img[^>]*class="[^"]*lw-frame__poster[^"]*"[^>]*data-src="([^"]{1,1000})"`)
	languoCardTitlePatterns   = []struct {
		pattern *regexp.Regexp
		group   int
	}{
		{languoCardH3Pattern, 1},
		{languoCardTrackPattern, 1},
		{languoTitlePattern, 1},
		{languoCardAltPattern, 1},
	}
	languoEpLinkPattern    = regexp.MustCompile(`/video/(\d+)/ep-(\d+)/`)
	languoPlaySrcPattern   = regexp.MustCompile(`"epPlaySrcs"\s*:\s*\{([^}]*)\}`)
	languoPlayEntryPattern = regexp.MustCompile(`"(\d{1,4})"\s*:\s*"(https:[^"]+\.m3u8[^"]*)"`)
	languoNextPagePattern  = regexp.MustCompile(`ll-pager__step`)
	languoTitleJSONPattern = regexp.MustCompile(`"title"\s*:\s*"([^"]{1,120})"`)
	languoDescPattern      = regexp.MustCompile(`"desc"\s*:\s*"([^"]{0,600})"`)
	languoCoverPattern     = regexp.MustCompile(`"cover"\s*:\s*"([^"]{0,300})"`)
	languoScorePattern     = regexp.MustCompile(`"score"\s*:\s*"([0-9.]{1,8})"`)
	languoTagsPattern      = regexp.MustCompile(`"tags"\s*:\s*"([^"]{0,200})"`)
	languoRemarkPattern    = regexp.MustCompile(`"episode"\s*:\s*"([^"]{0,40})"`)
	languoHTMLTitlePattern = regexp.MustCompile(`<title>([^<]{1,160})</title>`)
	languoDeclaredAll      = regexp.MustCompile(`全\s*(\d{1,4})\s*集`)
	languoDeclaredUpdate   = regexp.MustCompile(`更新至\s*(\d{1,4})\s*集`)
)

// languoGet 抓取页面（该站对标准 HTTP 客户端友好，无需特殊 TLS 指纹）。
//
// 超时单独放宽到 30 秒：languo.ai 走 Cloudflare，用户开 VPN/代理时
// 代理节点到 Cloudflare 常需 15~25 秒，默认 12 秒会误判超时（实测现象：
// 「Get https://languo.ai/duanju/: context deadline exceeded」）。
func (d *Downloader) languoGet(ctx context.Context, address string) (string, error) {
	return d.fetchProviderTextTimeout(ctx, address, address, languoBaseURL+"/", 30*time.Second)
}

// languoGetDirect 优先直连抓取（代理失败时的第二轮）。
//
// 需求：用户开了 VPN 也必须能用。若代理路径超时/报错，这里强制直连再试一次，
// 避免「一开 VPN，蓝果整源不可用」。
func (d *Downloader) languoGetDirect(ctx context.Context, address string) (string, error) {
	directCtx := context.WithValue(ctx, forceDirectKey{}, true)
	return d.fetchProviderTextTimeout(directCtx, address, address, languoBaseURL+"/", 30*time.Second)
}

// languoFetch 先走常规路径，失败再强制直连。
//
// 两轮都失败时给出**可操作的提示**：蓝果站（languo.ai）在部分网络环境下
// 必须经代理/VPN 才可达（2026-11-15 实测：国内直连超时，走代理 200）。
// 直接抛原始网络错误会让用户以为是软件坏了。
func (d *Downloader) languoFetch(ctx context.Context, address string) (string, error) {
	body, err := d.languoGet(ctx, address)
	if err == nil {
		return body, nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return "", ctxErr
	}
	body, directErr := d.languoGetDirect(ctx, address)
	if directErr == nil {
		return body, nil
	}
	return "", errors.New(languoNetworkHint(err, directErr))
}

// languoNetworkHint 归并两轮失败原因，生成面向用户的提示。
//
// 把技术性网络错误（context deadline exceeded / connection reset 等）
// 统一换成一句用户能照着操作的话。
func languoNetworkHint(first, second error) string {
	reason := second
	if reason == nil {
		reason = first
	}
	text := ""
	if reason != nil {
		text = strings.TrimSpace(fmt.Sprintf("%v", reason))
	}
	lower := strings.ToLower(text)
	networkIssue := text == "" ||
		strings.Contains(lower, "deadline exceeded") ||
		strings.Contains(lower, "timeout") ||
		strings.Contains(lower, "connection reset") ||
		strings.Contains(lower, "eof") ||
		strings.Contains(lower, "no such host") ||
		strings.Contains(lower, "network is unreachable") ||
		strings.Contains(lower, "tls handshake timeout")
	if networkIssue {
		return "蓝果站点在当前网络下不可访问。该站需要代理或 VPN 才能连接，请在开启代理后重试。"
	}
	return "蓝果站点访问失败：" + text
}

// ---- 列表 ----

// fetchLanguoCatalogPage 取列表页（page 从 1 开始）。
func (d *Downloader) fetchLanguoCatalogPage(ctx context.Context, page int, category string) ([]Drama, bool, error) {
	var address string
	switch {
	case category == "hot" || category == "热门":
		if page <= 1 {
			address = languoBaseURL + "/duanju/hot/"
		} else {
			address = fmt.Sprintf("%s/duanju/hot/%d/", languoBaseURL, page)
		}
	case category == "ranking" || category == "排行榜":
		address = languoBaseURL + "/ranking/"
	default:
		if page <= 1 {
			address = languoBaseURL + "/duanju/"
		} else {
			address = fmt.Sprintf("%s/duanju/%d/", languoBaseURL, page)
		}
	}
	body, err := d.languoFetch(ctx, address)
	if err != nil {
		return nil, false, err
	}
	items := parseLanguoCatalogCards(body, category)
	hasMore := languoNextPagePattern.MatchString(body) && len(items) > 0
	return items, hasMore, nil
}

// parseLanguoCatalogCards 从列表页 HTML 解析剧集卡片。
//
// 解析范围必须限定在卡片边界内（`<article class="ll-card" ...>` … `</article>`）：
// 列表页顶部还有「搜索热榜」区，其中 `ll-sp-row` 也含 `href="/video/{id}/"`，
// 且热榜标题用 `<strong>` 包裹 —— 若全页扫描链接，热榜会被当成卡片抓走，
// 结果是「少量热榜标题 + 大量兜底名」的混合错误（坑 101，2026-11-18/11-27 两次实测）。
func parseLanguoCatalogCards(body, category string) []Drama {
	var out []Drama
	seen := map[string]bool{}
	for _, card := range languoCardPattern.FindAllString(body, 300) {
		id := ""
		if found := languoVideoLinkPattern.FindStringSubmatch(card); len(found) > 2 {
			id = found[2]
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		title := parseLanguoCardTitle(card)
		if title == "" {
			title = languoChannel + " " + id
		}
		cover := ""
		if found := languoCardDataSrcPattern.FindStringSubmatch(card); len(found) > 1 {
			cover = languoCoverURL(found[1])
		}
		out = append(out, Drama{
			ID:           providerDramaID(sourceLanguo, id),
			Source:       sourceLanguo,
			SourceID:     id,
			Title:        title,
			Name:         title,
			Cover:        cover,
			CoverURL:     cover,
			CategoryName: category,
			ChannelName:  languoChannel,
		})
	}
	return out
}

// parseLanguoCardTitle 按优先级从单个卡片里提取剧名。
//
// 优先级：`<h3>`（当前站点结构）→ `data-track-title` 属性 → `<strong>`（旧结构兼容）
// → 封面 `alt` → 空串（交由调用方兜底）。站点改过版（`strong` → `h3`），
// 保留多级兜底以免下次改版再次整列失名。
func parseLanguoCardTitle(card string) string {
	for _, pattern := range languoCardTitlePatterns {
		if found := pattern.pattern.FindStringSubmatch(card); len(found) > pattern.group {
			title := strings.TrimSpace(languoUnescape(found[pattern.group]))
			if title != "" {
				return title
			}
		}
	}
	return ""
}

// languoCoverURL 把蓝果的封面地址规范成可长期使用的绝对 URL。
//
// 列表 data-src 与详情 JSON cover 都带时效签名（auth_key，#fb=…）；2026-12-25
// 实测去掉 query / fragment 后 CDN 仍 200，所以这里统一剥掉，避免缓存里的封面
// 过期失效。相对路径（/upload_01/...）归一到图片 CDN，而不是站点主域（主域 404）。
func languoCoverURL(raw string) string {
	value := strings.TrimSpace(languoUnescape(raw))
	if value == "" {
		return ""
	}
	if strings.HasPrefix(value, "//") {
		value = "https:" + value
	}
	if index := strings.IndexAny(value, "?#"); index >= 0 {
		value = value[:index]
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if strings.HasPrefix(value, "/") {
		value = languoCoverBaseURL + value
	} else if !strings.HasPrefix(strings.ToLower(value), "http://") && !strings.HasPrefix(strings.ToLower(value), "https://") {
		value = languoCoverBaseURL + "/" + strings.TrimPrefix(value, "/")
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Hostname() == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return ""
	}
	return parsed.String()
}

// ---- 详情 ----

// fetchLanguoDetail 取详情页，返回元数据与分集列表。
func (d *Downloader) fetchLanguoDetail(ctx context.Context, sourceID string) (Drama, []Chapter, error) {
	if !languoIDValid(sourceID) {
		return Drama{}, nil, errors.New("蓝果剧集 ID 无效")
	}
	address := languoBaseURL + "/video/" + url.PathEscape(sourceID) + "/"
	body, err := d.languoFetch(ctx, address)
	if err != nil {
		return Drama{}, nil, err
	}
	drama := parseLanguoDetailMeta(body, sourceID)
	chapters := parseLanguoChapters(body, sourceID)
	if len(chapters) == 0 {
		return drama, nil, errors.New("蓝果该剧未提供可播放剧集")
	}
	if drama.TotalEpisode == "" {
		drama.TotalEpisode = strconv.Itoa(len(chapters))
		drama.EpisodeCount = drama.TotalEpisode
	}
	return drama, chapters, nil
}

// parseLanguoDetailMeta 解析详情页元数据。
func parseLanguoDetailMeta(body, sourceID string) Drama {
	decoded := languoUnescape(body)
	title := ""
	if found := languoTitleJSONPattern.FindStringSubmatch(decoded); len(found) > 1 {
		title = strings.TrimSpace(found[1])
	}
	if title == "" {
		if found := languoHTMLTitlePattern.FindStringSubmatch(body); len(found) > 1 {
			title = strings.TrimSpace(strings.Split(found[1], "-")[0])
		}
	}
	desc := ""
	if found := languoDescPattern.FindStringSubmatch(decoded); len(found) > 1 {
		desc = strings.TrimSpace(found[1])
	}
	cover := ""
	if found := languoCoverPattern.FindStringSubmatch(decoded); len(found) > 1 {
		cover = languoCoverURL(found[1])
	}
	if cover == "" {
		if found := languoDetailPosterPattern.FindStringSubmatch(decoded); len(found) > 1 {
			cover = languoCoverURL(found[1])
		}
	}
	score := ""
	if found := languoScorePattern.FindStringSubmatch(decoded); len(found) > 1 {
		score = found[1]
	}
	remark := ""
	if found := languoRemarkPattern.FindStringSubmatch(decoded); len(found) > 1 {
		remark = strings.TrimSpace(found[1])
	}
	var tags []string
	if found := languoTagsPattern.FindStringSubmatch(decoded); len(found) > 1 {
		for _, tag := range strings.Split(found[1], ",") {
			if trimmed := strings.TrimSpace(tag); trimmed != "" {
				tags = append(tags, trimmed)
			}
		}
	}
	category := ""
	if len(tags) > 0 {
		category = tags[0]
	}
	return Drama{
		ID:           providerDramaID(sourceLanguo, sourceID),
		Source:       sourceLanguo,
		SourceID:     sourceID,
		Title:        title,
		Name:         title,
		Desc:         desc,
		Intro:        desc,
		Cover:        cover,
		CoverURL:     cover,
		Score:        score,
		CategoryName: category,
		ChannelName:  languoChannel,
		Remark:       remark,
		Tags:         tags,
	}
}

// parseLanguoChapters 从详情页解析分集。
func parseLanguoChapters(body, sourceID string) []Chapter {
	decoded := languoUnescape(body)
	direct := map[int]string{}
	if found := languoPlaySrcPattern.FindStringSubmatch(decoded); len(found) > 1 {
		for _, entry := range languoPlayEntryPattern.FindAllStringSubmatch(found[1], 200) {
			if number, err := strconv.Atoi(entry[1]); err == nil && number > 0 {
				direct[number] = entry[2]
			}
		}
	}
	maxEpisode := 0
	for _, found := range languoEpLinkPattern.FindAllStringSubmatch(decoded, 300) {
		if found[1] != sourceID {
			continue
		}
		if number, err := strconv.Atoi(found[2]); err == nil && number > maxEpisode {
			maxEpisode = number
		}
	}
	if found := languoDeclaredAll.FindStringSubmatch(decoded); len(found) > 1 {
		if declared, err := strconv.Atoi(found[1]); err == nil && declared > maxEpisode {
			maxEpisode = declared
		}
	}
	if found := languoDeclaredUpdate.FindStringSubmatch(decoded); len(found) > 1 {
		if declared, err := strconv.Atoi(found[1]); err == nil && declared > maxEpisode {
			maxEpisode = declared
		}
	}
	if maxEpisode == 0 {
		maxEpisode = 1
	}
	chapters := make([]Chapter, 0, maxEpisode)
	for number := 1; number <= maxEpisode; number++ {
		pageURL := fmt.Sprintf("%s/video/%s/", languoBaseURL, url.PathEscape(sourceID))
		if number > 1 {
			pageURL = fmt.Sprintf("%s/video/%s/ep-%d/", languoBaseURL, url.PathEscape(sourceID), number)
		}
		chapters = append(chapters, Chapter{
			ID:             providerChapterID(sourceLanguo, sourceID, strconv.Itoa(number)),
			Source:         sourceLanguo,
			Title:          fmt.Sprintf("第%d集", number),
			VideoURL:       direct[number],
			PageURL:        pageURL,
			CurrentEpisode: rawEpisode(number),
		})
	}
	return chapters
}

// ---- 播放 ----

// resolveLanguoMedia 解析某集的播放地址（标准 HLS，密钥在 m3u8 内）。
func (d *Downloader) resolveLanguoMedia(ctx context.Context, sourceID, episode string) (providerMedia, error) {
	if !languoIDValid(sourceID) {
		return providerMedia{}, errors.New("蓝果剧集 ID 无效")
	}
	number, err := strconv.Atoi(episode)
	if err != nil || number < 1 {
		return providerMedia{}, errors.New("蓝果分集编号无效")
	}
	address := fmt.Sprintf("%s/video/%s/", languoBaseURL, url.PathEscape(sourceID))
	if number > 1 {
		address = fmt.Sprintf("%s/video/%s/ep-%d/", languoBaseURL, url.PathEscape(sourceID), number)
	}
	body, err := d.languoFetch(ctx, address)
	if err != nil {
		return providerMedia{}, err
	}
	decoded := languoUnescape(body)
	found := languoPlaySrcPattern.FindStringSubmatch(decoded)
	if len(found) < 2 {
		return providerMedia{}, errors.New("蓝果该集未提供播放地址")
	}
	entries := languoPlayEntryPattern.FindAllStringSubmatch(found[1], 200)
	want := strconv.Itoa(number)
	for _, entry := range entries {
		if entry[1] != want {
			continue
		}
		if mediaURL := entry[2]; isProviderHTTPMediaURL(mediaURL) {
			return providerMedia{URL: mediaURL, Referer: address}, nil
		}
	}
	// 兜底：该页任意一条可用 m3u8
	for _, entry := range entries {
		if mediaURL := entry[2]; isProviderHTTPMediaURL(mediaURL) {
			return providerMedia{URL: mediaURL, Referer: address}, nil
		}
	}
	return providerMedia{}, errors.New("蓝果该集播放地址不可用")
}

// ---- 工具 ----

// languoIDValid 蓝果剧集 ID 为纯数字。
func languoIDValid(id string) bool {
	if id == "" || len(id) > 20 {
		return false
	}
	for index := 0; index < len(id); index++ {
		if id[index] < '0' || id[index] > '9' {
			return false
		}
	}
	return true
}

// languoUnescape 还原与数据相关的 HTML 实体和 JSON 转义。
func languoUnescape(value string) string {
	replacer := strings.NewReplacer(
		"&#34;", `"`,
		"&#39;", "'",
		"&quot;", `"`,
		"&amp;", "&",
		"&lt;", "<",
		"&gt;", ">",
		`\u0026`, "&",
		`\/`, "/",
	)
	return replacer.Replace(value)
}

// languoTitleIsPlaceholder 判断标题是否是「蓝果短剧 + 编号」的兜底占位名。
//
// 用途：老版本把列表标题解析失败时写入了占位名并落库；升级后这些旧条目
// 会因「24 小时内已检查」被更新流程跳过（见 app_sources.go 的 MetadataChecked），
// 导致用户看到的仍是错误剧名。识别出占位名后强制重新解析即可自愈。
func languoTitleIsPlaceholder(title string) bool {
	title = strings.TrimSpace(title)
	if title == "" {
		return true
	}
	if title == languoChannel {
		return true
	}
	prefix := languoChannel + " "
	if !strings.HasPrefix(title, prefix) {
		return false
	}
	rest := strings.TrimPrefix(title, prefix)
	if rest == "" {
		return true
	}
	for index := 0; index < len(rest); index++ {
		if rest[index] < '0' || rest[index] > '9' {
			return false
		}
	}
	return true
}
