package core

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// 黄果站点 2026-12 起把部分接口改成了边缘加密通道：客户端用 ECDH 握手换出
// 一次会话密钥，业务请求/响应整体 AES-GCM 加密后投递到 /api/<scope>/request。
// 播放取址（POST /api/videos/:id/episodes/:ep/playback）就在这条通道后面，
// 明面上 POST /api/videos/:id/play 只会返回空 data。

const (
	edgeAPIProtocol   = "dx150-edge-v1"
	edgeAPIKeyLength  = 32
	edgeAPIMaxAttempt = 4
)

var edgeAPIBase64URL = base64.RawURLEncoding

type edgeAPISession struct {
	kid         string
	sid         string
	info        string
	requestKey  []byte
	responseKey []byte
	sequence    int
	expiresAt   time.Time
	clockOffset time.Duration
}

type edgeAPIHello struct {
	Version    int    `json:"v"`
	Type       string `json:"type"`
	Kid        string `json:"kid"`
	Sid        string `json:"sid"`
	Site       string `json:"site"`
	ServerPub  string `json:"server_pub"`
	Salt       string `json:"salt"`
	ServerTime int64  `json:"server_time"`
	ExpiresAt  int64  `json:"expires_at"`
}

type edgeAPIResult struct {
	Version    int    `json:"v"`
	Type       string `json:"type"`
	Kid        string `json:"kid"`
	Sid        string `json:"sid"`
	Seq        int    `json:"seq"`
	Ts         int64  `json:"ts"`
	Ciphertext string `json:"ciphertext"`
}

type edgeAPIEnvelope struct {
	Status  int                 `json:"status"`
	Headers map[string][]string `json:"headers"`
	Body    string              `json:"body"`
}

func edgeAPIEndpoint(base, scope string) string {
	return strings.TrimRight(base, "/") + "/api/" + scope + "/request"
}

func edgeAPIPost(ctx context.Context, d *Downloader, address, referer string, payload any, timeout time.Duration) ([]byte, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", userAgent)
	request.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	request.Header.Set("Origin", edgeAPIOrigin(address))
	if referer != "" {
		request.Header.Set("Referer", referer)
	}
	response, err := d.doCatalogRequestWithTimeout(request, timeout)
	if err != nil {
		return nil, err
	}
	body, readErr := io.ReadAll(io.LimitReader(response.Body, providerMaxBodyBytes+1))
	closeErr := response.Body.Close()
	if readErr != nil {
		return nil, readErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if len(body) > providerMaxBodyBytes {
		return nil, fmt.Errorf("response exceeds %d bytes", providerMaxBodyBytes)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return body, fmt.Errorf("%s HTTP %d", edgeAPIHost(address), response.StatusCode)
	}
	return body, nil
}

func edgeAPIOrigin(address string) string {
	parsed, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return parsed.Scheme + "://" + parsed.Host
}

func edgeAPIHost(address string) string {
	parsed, err := url.Parse(address)
	if err != nil {
		return address
	}
	return parsed.Host
}

// edgeAPIOpenSession 完成一次 ECDH 握手并推导出请求/响应双密钥。
func edgeAPIOpenSession(ctx context.Context, d *Downloader, base, scope string) (*edgeAPISession, error) {
	endpoint := edgeAPIEndpoint(base, scope)
	referer := strings.TrimRight(base, "/") + "/"
	curve := ecdh.P256()
	privateKey, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	clientPub := edgeAPIBase64URL.EncodeToString(privateKey.PublicKey().Bytes())
	body, err := edgeAPIPost(ctx, d, endpoint, referer, map[string]any{
		"v": 1, "type": "hello", "client_pub": clientPub,
	}, 8*time.Second)
	if err != nil {
		return nil, err
	}
	var hello edgeAPIHello
	if err := json.Unmarshal(body, &hello); err != nil {
		return nil, fmt.Errorf("加密握手响应无法解析: %w", err)
	}
	if hello.Version != 1 || hello.Type != "hello" || hello.Kid == "" || hello.Sid == "" ||
		hello.ServerPub == "" || hello.Salt == "" || hello.ExpiresAt <= hello.ServerTime {
		return nil, fmt.Errorf("加密握手响应无效")
	}
	serverPubBytes, err := edgeAPIBase64URL.DecodeString(hello.ServerPub)
	if err != nil {
		return nil, fmt.Errorf("加密握手公钥无效: %w", err)
	}
	serverPub, err := curve.NewPublicKey(serverPubBytes)
	if err != nil {
		return nil, fmt.Errorf("加密握手公钥无效: %w", err)
	}
	shared, err := privateKey.ECDH(serverPub)
	if err != nil {
		return nil, fmt.Errorf("加密握手协商失败: %w", err)
	}
	salt, err := edgeAPIBase64URL.DecodeString(hello.Salt)
	if err != nil {
		return nil, fmt.Errorf("加密握手盐值无效: %w", err)
	}
	info := strings.Join([]string{edgeAPIProtocol, scope, hello.Site, hello.Kid, hello.Sid}, "\n")
	requestKey, err := hkdf.Key(sha256.New, shared, salt, info+"\nreq", edgeAPIKeyLength)
	if err != nil {
		return nil, err
	}
	responseKey, err := hkdf.Key(sha256.New, shared, salt, info+"\nres", edgeAPIKeyLength)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	lifetime := time.Duration(hello.ExpiresAt-hello.ServerTime) * time.Second
	return &edgeAPISession{
		kid:         hello.Kid,
		sid:         hello.Sid,
		info:        info,
		requestKey:  requestKey,
		responseKey: responseKey,
		expiresAt:   now.Add(lifetime),
		clockOffset: time.Duration(hello.ServerTime-now.Unix()) * time.Second,
	}, nil
}

func edgeAPIEncrypt(key, iv, aad, plain []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return gcm.Seal(nil, iv, plain, aad), nil
}

func edgeAPIDecrypt(key, iv, aad, ciphertext []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return gcm.Open(nil, iv, ciphertext, aad)
}

func edgeAPIRequest(ctx context.Context, d *Downloader, base, scope, method, path string, body []byte) ([]byte, error) {
	session := d.edgeAPISessionFor(ctx, base, scope)
	if session == nil {
		return nil, fmt.Errorf("加密通道握手失败")
	}
	session.sequence++
	sequence := session.sequence
	if sequence > 16384 {
		d.edgeAPIDropSession(base, scope)
		return nil, fmt.Errorf("加密会话已到期")
	}
	timestamp := time.Now().Add(session.clockOffset).Unix()
	iv := make([]byte, 12)
	binary.BigEndian.PutUint32(iv[8:], uint32(sequence))
	packet := map[string]any{
		"request": map[string]any{
			"method":       method,
			"path":         path,
			"body":         base64.StdEncoding.EncodeToString(body),
			"content_type": "application/json",
		},
	}
	plain, err := json.Marshal(packet)
	if err != nil {
		return nil, err
	}
	requestAAD := []byte(fmt.Sprintf("%s\nreq\n%d\n%d", session.info, sequence, timestamp))
	ciphertext, err := edgeAPIEncrypt(session.requestKey, iv, requestAAD, plain)
	if err != nil {
		return nil, err
	}
	raw, err := edgeAPIPost(ctx, d, edgeAPIEndpoint(base, scope), strings.TrimRight(base, "/")+"/", map[string]any{
		"v": 1, "type": "call", "kid": session.kid, "sid": session.sid,
		"seq": sequence, "ts": timestamp,
		"ciphertext": edgeAPIBase64URL.EncodeToString(ciphertext),
	}, 10*time.Second)
	if err != nil {
		if strings.Contains(err.Error(), "HTTP 409") || strings.Contains(err.Error(), "HTTP 400") {
			d.edgeAPIDropSession(base, scope)
		}
		return nil, err
	}
	var result edgeAPIResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("加密接口响应无法解析: %w", err)
	}
	if result.Type != "result" || result.Sid != session.sid || result.Seq != sequence {
		d.edgeAPIDropSession(base, scope)
		return nil, fmt.Errorf("加密接口响应不匹配")
	}
	payload, err := edgeAPIBase64URL.DecodeString(result.Ciphertext)
	if err != nil {
		return nil, err
	}
	responseAAD := []byte(fmt.Sprintf("%s\nres\n%d\n%d", session.info, sequence, timestamp))
	inner, err := edgeAPIDecrypt(session.responseKey, iv, responseAAD, payload)
	if err != nil {
		d.edgeAPIDropSession(base, scope)
		return nil, fmt.Errorf("加密接口响应解密失败: %w", err)
	}
	var envelope edgeAPIEnvelope
	if err := json.Unmarshal(inner, &envelope); err != nil {
		return nil, fmt.Errorf("加密接口响应格式无效: %w", err)
	}
	if envelope.Status < 200 || envelope.Status >= 300 {
		return nil, fmt.Errorf("%s HTTP %d", edgeAPIHost(base), envelope.Status)
	}
	decoded, err := base64.StdEncoding.DecodeString(envelope.Body)
	if err != nil {
		return nil, err
	}
	return decoded, nil
}

func (d *Downloader) edgeAPISessionFor(ctx context.Context, base, scope string) *edgeAPISession {
	key := strings.ToLower(strings.TrimRight(base, "/")) + "|" + scope
	d.edgeMu.Lock()
	if session := d.edgeSessions[key]; session != nil && time.Until(session.expiresAt) > 5*time.Second {
		d.edgeMu.Unlock()
		return session
	}
	d.edgeMu.Unlock()
	session, err := edgeAPIOpenSession(ctx, d, base, scope)
	if err != nil {
		return nil
	}
	d.edgeMu.Lock()
	if d.edgeSessions == nil {
		d.edgeSessions = map[string]*edgeAPISession{}
	}
	d.edgeSessions[key] = session
	d.edgeMu.Unlock()
	return session
}

func (d *Downloader) edgeAPIDropSession(base, scope string) {
	key := strings.ToLower(strings.TrimRight(base, "/")) + "|" + scope
	d.edgeMu.Lock()
	delete(d.edgeSessions, key)
	d.edgeMu.Unlock()
}

// edgeAPICall 依次尝试已知可用域名与镜像域名，首个成功的答复即为结果。
func (d *Downloader) edgeAPICall(ctx context.Context, source, scope, method, path string, body []byte) ([]byte, error) {
	bases := d.edgeAPIBaseCandidates(source)
	if len(bases) == 0 {
		return nil, fmt.Errorf("没有可用的加密接口域名")
	}
	if len(bases) > edgeAPIMaxAttempt {
		bases = bases[:edgeAPIMaxAttempt]
	}
	var lastErr error
	for _, base := range bases {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		directCtx := context.WithValue(ctx, forceDirectKey{}, true)
		payload, err := edgeAPIRequest(directCtx, d, base, scope, method, path, body)
		if err == nil {
			return payload, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("加密接口均未返回内容")
	}
	return nil, lastErr
}

func (d *Downloader) edgeAPIBaseCandidates(source string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(base string) {
		base = strings.TrimRight(strings.TrimSpace(base), "/")
		if base == "" || seen[base] {
			return
		}
		seen[base] = true
		out = append(out, base)
	}
	d.providerMu.Lock()
	preferred := d.providerHosts[source]
	d.providerMu.Unlock()
	add(preferred)
	add(d.providerBaseURL(source))
	for _, mirror := range huangguoAIBaseMirrors {
		add(mirror)
	}
	return out
}
