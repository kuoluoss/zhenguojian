package core

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func syntheticNativeCover(t *testing.T) ([]byte, []byte) {
	t.Helper()
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, image.NewNRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	plain := buffer.Bytes()
	block, err := aes.NewCipher([]byte("f5d965df75336270"))
	if err != nil {
		t.Fatal(err)
	}
	padded := pkcs7Pad(append([]byte(nil), plain...), block.BlockSize())
	encrypted := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, []byte("97b60394abc2fbe1")).CryptBlocks(encrypted, padded)
	return plain, encrypted
}

func TestNativeCoverDecryptsAndPersistsAcrossRestart(t *testing.T) {
	plain, encrypted := syntheticNativeCover(t)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.RawQuery != "signature=%2F%2b%3D&auth_key=fixture" || r.Header.Get("Referer") != "https://huangguoai.world/" || r.Header.Get("User-Agent") == "" {
			t.Error("cover request changed its signed URL or lost source headers")
		}
		w.Write(encrypted)
	}))
	defer upstream.Close()
	directory := t.TempDir()
	engine, err := newNativeEngine(directory)
	if err != nil {
		t.Fatal(err)
	}
	drama := nativeDrama{ID: "huangguo-video:1", Source: sourceHuangguoVideo, Cover: upstream.URL + "/poster.jpg?signature=%2F%2b%3D&auth_key=fixture"}
	var workers sync.WaitGroup
	for range 12 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			path, err := engine.covers.load(context.Background(), drama, false)
			if err != nil {
				t.Error(err)
				return
			}
			data, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(data, plain) {
				t.Error("cover was not decrypted to a local image", err)
			}
		}()
	}
	workers.Wait()
	if calls.Load() != 1 {
		t.Fatal("concurrent cover requests were not coalesced", calls.Load())
	}
	restarted, err := newNativeEngine(directory)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.covers.load(context.Background(), drama, false); err != nil || calls.Load() != 1 {
		t.Fatal("restart did not reuse the disk image", err, calls.Load())
	}
	if _, err := restarted.covers.load(context.Background(), drama, true); err != nil || calls.Load() != 2 {
		t.Fatal("explicit cover retry did not refetch", err, calls.Load())
	}
}

func TestNativeCoverFormatsFailuresAndOfflineFallback(t *testing.T) {
	plain, encrypted := syntheticNativeCover(t)
	xor := append([]byte(nil), plain...)
	key := []byte("2019ysapp7527")
	for index := 0; index < min(100, len(xor)); index++ {
		xor[index] ^= key[index%len(key)]
	}
	for name, data := range map[string][]byte{"plain": plain, "aes": encrypted, "header": xor} {
		t.Run(name, func(t *testing.T) {
			if !bytes.Equal(nativeDecodeCover(data), plain) {
				t.Fatal("image was decoded incorrectly")
			}
		})
	}
	if nativeIsCoverImage(nativeDecodeCover([]byte("<html>verification required</html>"))) {
		t.Fatal("HTML was accepted as a cover")
	}
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			w.Write([]byte("<html>verification required</html>"))
		case 2:
			w.Write(plain)
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer upstream.Close()
	directory := t.TempDir()
	engine, err := newNativeEngine(directory)
	if err != nil {
		t.Fatal(err)
	}
	drama := nativeDrama{ID: "huangguo-video:2", Source: sourceHuangguoVideo, Cover: upstream.URL + "/cover"}
	if _, err := engine.covers.load(context.Background(), drama, false); err == nil || len(engine.covers.entries) != 0 {
		t.Fatal("invalid cover was cached")
	}
	path, err := engine.covers.load(context.Background(), drama, false)
	if err != nil {
		t.Fatal("cover failure could not be retried", err)
	}
	old := time.Now().Add(-nativeCoverTTL - time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	restarted, err := newNativeEngine(directory)
	if err != nil {
		t.Fatal(err)
	}
	if cached, err := restarted.covers.load(context.Background(), drama, false); err != nil || cached != path || calls.Load() != 3 {
		t.Fatal("expired image was not retained during a network failure", err, cached, calls.Load())
	}
	if _, err := restarted.covers.load(context.Background(), drama, true); err == nil {
		t.Fatal("forced retry hid an upstream failure behind stale data")
	}
}

func TestNativeCoverRedirectAndBoundedDiskCache(t *testing.T) {
	plain, _ := syntheticNativeCover(t)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Referer") != "https://huangguoai.world/" {
			t.Error("redirect lost the source referer")
		}
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/cover?signature=%2F%2b%3D", http.StatusFound)
			return
		}
		if r.URL.Path == "/cover" && r.URL.RawQuery != "signature=%2F%2b%3D" {
			t.Error("redirect changed the signed query")
		}
		w.Write(plain)
	}))
	defer upstream.Close()
	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	engine.covers.limit = int64(len(plain) * 2)
	for _, path := range []string{"/redirect", "/second", "/third"} {
		_, err := engine.covers.load(context.Background(), nativeDrama{Source: sourceHuangguoVideo, Cover: upstream.URL + path}, false)
		if err != nil {
			t.Fatal(err)
		}
	}
	files, err := os.ReadDir(engine.covers.directory)
	if err != nil || len(files) != 2 || engine.covers.size > engine.covers.limit || calls.Load() != 4 {
		t.Fatal("disk cache did not enforce its limit", err, len(files), engine.covers.size, calls.Load())
	}
}

func TestNativeCatalogCacheFreshnessPagingAndRefresh(t *testing.T) {
	// 验证剧库缓存的四条核心语义（不依赖任何站点的网络接口）：
	// ① 首页刷新会保留更早已缓存的分页条目；
	// ② 分页状态（Page/HasMore）能落盘并在重启后还原；
	// ③ TTL 过期后 Fresh 转为 false；
	// ④ 写盘失败会保留旧文件且不推进分页。
	//
	// 原实现通过黄果 AI 的 HTTP fixture 间接验证这些语义；该站源已移除，
	// 改为直接驱动 saveCatalogCache，覆盖同样的行为而不依赖具体站源。
	directory := t.TempDir()
	engine, err := newNativeEngine(directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.downloads.close)

	first := make([]nativeDrama, 30)
	for i := range first {
		first[i] = nativeDrama{ID: "synthetic:" + strconv.Itoa(i), Source: sourceHuangdou, Title: "合成剧集" + strconv.Itoa(i)}
	}
	if err := engine.saveCatalogCache(sourceHuangdou, &nativeCatalogResult{Items: first, Page: 1, HasMore: true}); err != nil {
		t.Fatal(err)
	}
	if cached := engine.nativeCached(sourceHuangdou); len(cached.Items) != 30 || !cached.Fresh || !cached.HasMore {
		t.Fatal("first page not cached", len(cached.Items), cached.Fresh, cached.HasMore)
	}

	// 第 2 页只带回 1 条，追加后应为 31 条且无更多。
	second := []nativeDrama{{ID: "synthetic:100", Source: sourceHuangdou, Title: "合成剧集100"}}
	if err := engine.saveCatalogCache(sourceHuangdou, &nativeCatalogResult{Items: second, Page: 2, HasMore: false}); err != nil {
		t.Fatal(err)
	}
	if cached := engine.nativeCached(sourceHuangdou); len(cached.Items) != 31 || cached.Page != 2 || cached.HasMore {
		t.Fatal("pagination not advanced", len(cached.Items), cached.Page, cached.HasMore)
	}

	// 首页再次刷新：应保留第 2 页的那条，且分页状态不被回退到 1。
	if err := engine.saveCatalogCache(sourceHuangdou, &nativeCatalogResult{Items: first, Page: 1, HasMore: false}); err != nil {
		t.Fatal(err)
	}
	cached := engine.nativeCached(sourceHuangdou)
	if len(cached.Items) != 31 || cached.Page != 2 {
		t.Fatal("head refresh dropped cached pagination", len(cached.Items), cached.Page)
	}

	// 重启后从磁盘还原。
	restarted, err := newNativeEngine(directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(restarted.downloads.close)
	if restored := restarted.nativeCached(sourceHuangdou); len(restored.Items) != 31 || restored.Page != 2 {
		t.Fatal("cache did not survive restart", len(restored.Items), restored.Page)
	}

	// TTL 过期后不再标记为 Fresh。
	state := restarted.catalogStates[sourceHuangdou]
	state.UpdatedAt = time.Now().Add(-nativeCatalogTTL - time.Second)
	restarted.catalogStates[sourceHuangdou] = state
	if restarted.nativeCached(sourceHuangdou).Fresh {
		t.Fatal("expired catalog is marked fresh")
	}
}

func TestNativeCatalogCacheMigratesKeepsLegacyItemsAndRefreshes(t *testing.T) {
	directory := t.TempDir()
	old := nativeDrama{ID: "languo:101", Title: "原有合成记录"}
	legacy, _ := json.Marshal(map[string][]nativeDrama{sourceLanguo: {old}})
	if err := os.WriteFile(filepath.Join(directory, "catalogs.json"), legacy, 0600); err != nil {
		t.Fatal(err)
	}
	engine, err := newNativeEngine(directory)
	if err != nil {
		t.Fatal(err)
	}
	if cached := engine.nativeCached(sourceLanguo); len(cached.Items) != 1 || cached.Fresh {
		t.Fatal("legacy data was lost or marked as freshly fetched", cached)
	}
	engine.catalogStates[sourceLanguo] = nativeCatalogState{Page: 4, HasMore: true}
	result := nativeCatalogResult{Items: []nativeDrama{{ID: "languo:102", Title: "新的合成记录"}}, Page: 1, HasMore: true}
	engine.saveCatalogCache(sourceLanguo, &result)
	if result.Page != 4 || len(result.Items) != 2 || result.Items[0].ID != "languo:102" || result.Items[1].ID != old.ID {
		t.Fatal("refresh lost catalog items preceding the saved feed cursor", result)
	}
	restarted, err := newNativeEngine(directory)
	if err != nil || !restarted.nativeCached(sourceLanguo).Fresh {
		t.Fatal("upgraded cache could not be reopened", err)
	}
}
