package core

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestLanguoLiveCatalogTitles(t *testing.T) {
	d := &Downloader{
		cfg:           Config{dataDir: t.TempDir(), Retries: 1, PageSize: 30, MaxPagesPerSort: 1},
		client:        &http.Client{},
		limiter:       newRequestLimiter(3, 0),
		providerHosts: map[string]string{},
		proxyRouter:   &proxyRouter{},
	}
	items, _, err := d.fetchLanguoCatalogPage(context.Background(), 1, "")
	if err != nil {
		t.Skipf("网络不可用，跳过：%v", err)
	}
	if len(items) == 0 {
		t.Fatal("未取到任何剧集")
	}
	fallback := 0
	for _, item := range items {
		if strings.HasPrefix(item.Title, "蓝果短剧 ") {
			fallback++
			t.Errorf("走兜底：%s => %s", item.SourceID, item.Title)
		}
	}
	t.Logf("实网卡片数=%d 兜底数=%d", len(items), fallback)
	for i := 0; i < 5 && i < len(items); i++ {
		t.Logf("  %s => %s", items[i].SourceID, items[i].Title)
	}
}
