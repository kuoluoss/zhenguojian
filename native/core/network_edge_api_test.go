package core

import (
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
	"strings"
	"sync"
	"testing"
	"time"
)

type edgeAPIFixture struct {
	t        *testing.T
	mu       sync.Mutex
	handshakes int
	response func(request map[string]any) (int, string)
	reader   *ecdh.PrivateKey
	salt     []byte
	info     string
	requestKey  []byte
	responseKey []byte
}

func (f *edgeAPIFixture) roundTrip(request *http.Request) (*http.Response, error) {
	raw, _ := io.ReadAll(request.Body)
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		f.t.Fatalf("fixture body: %v", err)
	}
	switch body["type"] {
	case "hello":
		return f.hello(request, body)
	case "call":
		return f.call(request, body)
	default:
		f.t.Fatalf("unexpected envelope type %v", body["type"])
		return nil, nil
	}
}

func (f *edgeAPIFixture) hello(request *http.Request, body map[string]any) (*http.Response, error) {
	f.mu.Lock()
	f.handshakes++
	f.mu.Unlock()
	clientPubBytes, err := edgeAPIBase64URL.DecodeString(body["client_pub"].(string))
	if err != nil {
		f.t.Fatalf("client pub: %v", err)
	}
	curve := ecdh.P256()
	clientPub, err := curve.NewPublicKey(clientPubBytes)
	if err != nil {
		f.t.Fatalf("client pub key: %v", err)
	}
	serverKey, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		f.t.Fatal(err)
	}
	shared, err := serverKey.ECDH(clientPub)
	if err != nil {
		f.t.Fatal(err)
	}
	f.reader = serverKey
	f.salt = make([]byte, 32)
	if _, err := rand.Read(f.salt); err != nil {
		f.t.Fatal(err)
	}
	f.info = strings.Join([]string{edgeAPIProtocol, "playback", "mirror.test", "kid-fixture", "sid-fixture-0123456789"}, "\n")
	f.requestKey, err = hkdf.Key(sha256.New, shared, f.salt, f.info+"\nreq", edgeAPIKeyLength)
	if err != nil {
		f.t.Fatal(err)
	}
	f.responseKey, err = hkdf.Key(sha256.New, shared, f.salt, f.info+"\nres", edgeAPIKeyLength)
	if err != nil {
		f.t.Fatal(err)
	}
	now := time.Now().Unix()
	payload, _ := json.Marshal(map[string]any{
		"v": 1, "type": "hello", "kid": "kid-fixture", "sid": "sid-fixture-0123456789",
		"site": "mirror.test", "server_pub": edgeAPIBase64URL.EncodeToString(serverKey.PublicKey().Bytes()),
		"salt": edgeAPIBase64URL.EncodeToString(f.salt), "server_time": now, "expires_at": now + 300,
	})
	return sourceFixtureResponse(request, 200, string(payload)), nil
}

func (f *edgeAPIFixture) call(request *http.Request, body map[string]any) (*http.Response, error) {
	sequence := int(body["seq"].(float64))
	timestamp := int64(body["ts"].(float64))
	iv := make([]byte, 12)
	binary.BigEndian.PutUint32(iv[8:], uint32(sequence))
	ciphertext, err := edgeAPIBase64URL.DecodeString(body["ciphertext"].(string))
	if err != nil {
		f.t.Fatalf("ciphertext: %v", err)
	}
	plain, err := edgeAPIDecrypt(f.requestKey, iv, []byte(fmt.Sprintf("%s\nreq\n%d\n%d", f.info, sequence, timestamp)), ciphertext)
	if err != nil {
		f.t.Fatalf("request decrypt: %v", err)
	}
	var packet struct {
		Request map[string]any `json:"request"`
	}
	if err := json.Unmarshal(plain, &packet); err != nil {
		f.t.Fatalf("packet: %v", err)
	}
	status, responseBody := f.response(packet.Request)
	envelope, _ := json.Marshal(map[string]any{
		"status": status, "headers": map[string][]string{"content-type": {"application/json"}},
		"body": base64.StdEncoding.EncodeToString([]byte(responseBody)),
	})
	sealed, err := edgeAPIEncrypt(f.responseKey, iv, []byte(fmt.Sprintf("%s\nres\n%d\n%d", f.info, sequence, timestamp)), envelope)
	if err != nil {
		f.t.Fatalf("response encrypt: %v", err)
	}
	payload, _ := json.Marshal(map[string]any{
		"v": 1, "type": "result", "kid": "kid-fixture", "sid": "sid-fixture-0123456789",
		"seq": sequence, "ts": timestamp, "ciphertext": edgeAPIBase64URL.EncodeToString(sealed),
	})
	return sourceFixtureResponse(request, 200, string(payload)), nil
}

func TestEdgeAPIPlaybackResolvesThroughEncryptedChannel(t *testing.T) {
	var paths []string
	fixture := &edgeAPIFixture{t: t, response: func(request map[string]any) (int, string) {
		paths = append(paths, request["path"].(string))
		body, _ := base64.StdEncoding.DecodeString(request["body"].(string))
		if request["path"] != "/api/videos/12/episodes/3/playback" || strings.TrimSpace(string(body)) != "{}" {
			t.Errorf("设备请求不符合取址协议：%v %s", request["path"], body)
		}
		return 200, `{"data":{"streams":{"main":"https://cdn.example.test/videos/synthetic.m3u8?auth_key=1-2-3"}},"status":1,"msg":""}`
	}}
	d := sourceFixtureDownloader(t, fixture.roundTrip)
	d.cfg.HuangguoAIURL = "https://mirror.test"

	first, err := d.fetchHuangguoAIPlaybackURL(t.Context(), "12", "3")
	if err != nil || first != "https://cdn.example.test/videos/synthetic.m3u8?auth_key=1-2-3" {
		t.Fatal("首次取址失败", first, err)
	}
	if _, err := d.fetchHuangguoAIPlaybackURL(t.Context(), "12", "3"); err != nil {
		t.Fatal("二次取址失败", err)
	}
	if len(paths) != 2 {
		t.Fatalf("取址请求次数异常：%d", len(paths))
	}
	if fixture.handshakes != 1 {
		t.Fatalf("会话没有复用：握手 %d 次", fixture.handshakes)
	}
}

func TestEdgeAPIEmptyPlaybackIsReported(t *testing.T) {
	fixture := &edgeAPIFixture{t: t, response: func(request map[string]any) (int, string) {
		return 200, `{"data":{"streams":{}},"status":1,"msg":""}`
	}}
	d := sourceFixtureDownloader(t, fixture.roundTrip)
	d.cfg.HuangguoAIURL = "https://mirror.test"
	if _, err := d.fetchHuangguoAIPlaybackURL(t.Context(), "12", "1"); err == nil {
		t.Fatal("空播放地址未报错")
	}
}
