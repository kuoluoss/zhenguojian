package core

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNativeMetadataPreservesIdentityAndCover(t *testing.T) {
	value := true
	drama := nativeNormalize(Drama{ID: "hongguo:7399988776655443322", Title: "合成测试剧",
		Cover: map[string]any{"url": "https://example.test/poster.webp"}, TotalEpisode: json.Number("24"), VIP: &value})
	if drama.ID != "hongguo:7399988776655443322" || drama.SourceID != "7399988776655443322" ||
		drama.Cover != "https://example.test/poster.webp" || drama.Episodes != 24 || drama.VIP == nil || !*drama.VIP {
		t.Fatalf("metadata lost: %+v", drama)
	}
}

func TestNativeBoundaryRejectsInvalidInput(t *testing.T) {
	for _, input := range []string{"{", strings.Repeat("x", 1<<20+1)} {
		var result map[string]any
		if err := json.Unmarshal([]byte(NativeRequest(input)), &result); err != nil || result["ok"] != false {
			t.Fatal("invalid request accepted")
		}
	}
	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.nativeCatalog(context.Background(), nativeInput{Source: "invalid"}); err == nil {
		t.Fatal("invalid source accepted")
	}
	if _, err := engine.nativeDetail(context.Background(), nativeDrama{ID: "invalid"}); err == nil {
		t.Fatal("invalid drama accepted")
	}
}

func TestNativeHLSReadsNestedPlaylistKeyAndRanges(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Referer") != "https://example.test/watch" {
			t.Error("media referer missing")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/master.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			io.WriteString(w, "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=200000\nvideo/media.m3u8\n")
		case "/video/media.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			io.WriteString(w, "#EXTM3U\n#EXT-X-TARGETDURATION:3\n#EXT-X-KEY:METHOD=AES-128,URI=\"secret.key\",IV=0x00000000000000000000000000000001\n#EXT-X-MAP:URI=\"init.mp4\"\n#EXTINF:3.0,\nsegment.ts\n#EXT-X-ENDLIST\n")
		case "/video/secret.key":
			t.Error("the source key should be replaced by the resolved key")
			w.WriteHeader(http.StatusForbidden)
		case "/video/segment.ts":
			if r.Header.Get("Range") != "bytes=1-3" {
				t.Error("range missing")
			}
			w.Header().Set("Content-Range", "bytes 1-3/7")
			w.Header().Set("Accept-Ranges", "bytes")
			w.WriteHeader(http.StatusPartialContent)
			io.WriteString(w, "123")
		default:
			io.WriteString(w, "init")
		}
	}))
	defer upstream.Close()
	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stream, err := newNativeStreamServer(engine.downloader)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.server.Close()
	address, token := stream.nativeOpen(providerMedia{URL: upstream.URL + "/master.m3u8",
		Referer: "https://example.test/watch", HLSKey: []byte("0123456789abcdef")})
	defer stream.nativeRelease(token)
	read := func(address string) string {
		t.Helper()
		response, err := http.Get(address)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != 200 {
			t.Fatalf("HTTP %d", response.StatusCode)
		}
		body, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	master := read(address)
	child := ""
	for _, line := range strings.Split(master, "\n") {
		if strings.HasPrefix(line, "http:") {
			child = line
		}
	}
	if child == "" || strings.Contains(master, upstream.URL) {
		t.Fatal("master playlist not rewritten")
	}
	media := read(child)
	matches := nativePlaylistURI.FindAllStringSubmatch(media, -1)
	if len(matches) != 2 {
		t.Fatalf("missing rewritten key or init: %s", media)
	}
	if key := read(matches[0][1]); key != "0123456789abcdef" {
		t.Fatal("wrong key")
	}
	segment := ""
	for _, line := range strings.Split(media, "\n") {
		if strings.HasPrefix(line, "http:") {
			segment = line
		}
	}
	request, _ := http.NewRequest(http.MethodGet, segment, nil)
	request.Header.Set("Range", "bytes=1-3")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != 206 || string(body) != "123" || response.Header.Get("Content-Range") != "bytes 1-3/7" {
		t.Fatal("range was not preserved")
	}
	stream.nativeRelease(token)
	response, err = http.Get(address)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusGone {
		t.Fatal("released stream remained accessible")
	}
}

func TestHongguoDetailAndPlayableQuality(t *testing.T) {
	detail := map[string]any{"series_id": "700001", "series_title": "合成测试", "episode_cnt": 2,
		"video_list": []any{
			map[string]any{"vid": "800002", "vid_index": 2, "series_id": "700001"},
			map[string]any{"vid": "800001", "vid_index": 1, "series_id": "700001"},
		}}
	result := map[string]any{"data": map[string]any{"video_data": detail}}
	entry, err := parseHongguoAppDetail(result, "700001")
	if err != nil || len(entry.Chapters) != 2 || entry.Chapters[0].VideoURL != "hongguo-cenc://800001" {
		t.Fatalf("wrong episode ordering: %v", err)
	}
	if _, err := parseHongguoAppDetail(result, "700002"); err == nil {
		t.Fatal("wrong drama accepted")
	}
	detail["episode_cnt"] = 3
	if _, err := parseHongguoAppDetail(result, "700001"); err == nil {
		t.Fatal("incomplete details accepted")
	}
	media, err := selectHongguoAppMedia(map[string]any{"video_list": []any{
		map[string]any{"main_url": "https://media.example.test/new.mp4", "video_meta": map[string]any{"codec_type": "bytevc2", "definition": "2160p"}},
		map[string]any{"main_url": "https://media.example.test/low.mp4", "video_meta": map[string]any{"codec_type": "h264", "definition": "720p"}},
		map[string]any{"main_url": "https://media.example.test/high.mp4", "video_meta": map[string]any{"codec_type": "hevc", "definition": "1080p"}},
	}})
	if err != nil || media.Quality != 1080 || !strings.HasSuffix(media.URL, "high.mp4") {
		t.Fatalf("wrong playable quality: %v", err)
	}
}

func TestHongguoWebEpisodeIDsAndPublicMedia(t *testing.T) {
	const seriesID = "700001"
	const firstID = "v1_abcdefghijklmnopqrstuvwxyzA"
	const thirdID = "v1_ABCDEFGHIJKLMNOPQRSTUVWXYZb"
	const firstMedia = hongguoBaseURL + "/video/public/" + firstID + "/360p.mp4"
	const firstPage = `_ROUTER_DATA = {"loaderData":{"player_(series_id)/page":{"vid":"` + firstID +
		`","series_id":"` + seriesID + `"}}};<script type="application/ld+json">{"@type":"VideoObject","contentUrl":"` +
		firstMedia + `"}</script>`

	downloader := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		var body string
		switch request.URL.Path {
		case "/detail":
			body = `_ROUTER_DATA = {"loaderData":{"detail_page":{"seriesDetail":{"vid_list":["` +
				firstID + `","invalid/vid","` + thirdID + `"]}}}};`
		case "/player/" + seriesID:
			body = firstPage
		case "/player/" + seriesID + "/" + thirdID:
			body = `_ROUTER_DATA = {"loaderData":{"player_(series_id)/(vid)/page":{"vid":"` +
				thirdID + `","series_id":"` + seriesID + `","protectedPlayback":true}}};`
		default:
			t.Errorf("unexpected request: %s", request.URL.Path)
			return sourceFixtureResponse(request, 404, ""), nil
		}
		return sourceFixtureResponse(request, 200, body), nil
	})
	ctx := context.Background()
	_, chapters, err := downloader.fetchHongguoWebChapters(ctx, seriesID)
	if err != nil || len(chapters) != 2 || chapters[1].EpisodeString(0) != "3" {
		t.Fatalf("web chapter parsing failed: %v, %+v", err, chapters)
	}
	media, err := downloader.resolveHongguoMedia(ctx, Task{DramaID: "hongguo:" + seriesID, Chapter: chapters[0]})
	if err != nil || media.URL != firstMedia {
		t.Fatalf("first episode did not use public media: %v, %s", err, media.URL)
	}
	if media := hongguoPublicWebVideo(firstPage, thirdID); media != "" {
		t.Fatalf("accepted public media for another episode: %s", media)
	}
	if _, err := downloader.resolveHongguoMedia(ctx, Task{DramaID: "hongguo:" + seriesID, Chapter: chapters[1]}); err == nil ||
		!strings.Contains(err.Error(), "未提供此集的公开播放地址") {
		t.Fatalf("unexpected result for episode without public media: %v", err)
	}
}

func TestHongguoPlaybackRefreshesInvalidChapterByEpisode(t *testing.T) {
	const seriesID = "700091"
	const videoID = "800092"
	const address = "https://media.example.test/episode-2.mp4"
	downloader := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		t.Fatalf("unexpected network request: %s", request.URL.Path)
		return nil, nil
	})
	downloader.hongguoClient().details[seriesID] = hongguoDetailEntry{
		Chapters: []Chapter{
			{VideoURL: "hongguo-cenc://800091", CurrentEpisode: rawEpisode(1)},
			{VideoURL: "hongguo-cenc://" + videoID, CurrentEpisode: rawEpisode(2)},
		},
		ExpiresAt: time.Now().Add(time.Minute),
	}
	hongguoMediaCachePut(videoID, providerMedia{URL: address})
	t.Cleanup(func() { hongguoMediaCacheDrop(videoID) })

	media, err := downloader.resolveHongguoMedia(context.Background(), Task{
		DramaID: "hongguo:" + seriesID,
		Chapter: Chapter{VideoURL: "hongguo-cenc://invalid", CurrentEpisode: rawEpisode(2)},
		Index:   1,
	})
	if err != nil || media.URL != address {
		t.Fatalf("invalid cached ID did not recover the same episode: %v, %s", err, media.URL)
	}
}
