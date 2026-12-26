package core

import "testing"

func TestParseLanguoCatalogCardsExcludesHotSearch(t *testing.T) {
	page := `<div class="ll-sp-hot"><a class="ll-sp-row" href="/video/991468/" data-ll-hot="x"><b>1</b><strong>热榜标题</strong></a></div>` +
		`<article class="ll-card" data-track-id="992014" data-track-title="卡片标题A"><a class="ll-card__body" href="/video/992014/"><h3>卡片标题A</h3></a></article>` +
		`<article class="ll-card" data-track-id="992013"><a class="ll-card__body" href="/video/992013/"><img alt="封面别名"><h3>卡片标题B</h3></a></article>`
	items := parseLanguoCatalogCards(page, "")
	if len(items) != 2 {
		t.Fatalf("应只解析 2 张卡片，实际 %d", len(items))
	}
	for _, item := range items {
		if item.Title == "热榜标题" {
			t.Fatalf("热榜标题混入列表：%s", item.SourceID)
		}
		if item.SourceID == "991468" {
			t.Fatalf("热榜链接被当成卡片：%s", item.SourceID)
		}
	}
	if items[0].Title != "卡片标题A" || items[1].Title != "卡片标题B" {
		t.Fatalf("标题解析错误：%q / %q", items[0].Title, items[1].Title)
	}
}

func TestParseLanguoCardTitleFallbacks(t *testing.T) {
	cases := []struct{ card, want string }{
		{`<article class="ll-card"><h3>优先h3</h3><strong>次选strong</strong></article>`, "优先h3"},
		{`<article class="ll-card" data-track-title="属性标题"><strong>旧strong</strong></article>`, "属性标题"},
		{`<article class="ll-card"><strong>旧结构strong</strong></article>`, "旧结构strong"},
		{`<article class="ll-card"><img alt="封面alt"></article>`, "封面alt"},
	}
	for _, c := range cases {
		if got := parseLanguoCardTitle(c.card); got != c.want {
			t.Errorf("card=%s got=%q want=%q", c.card, got, c.want)
		}
	}
}

func TestParseLanguoCatalogCardsCover(t *testing.T) {
	page := `<article class="ll-card" data-track-id="993796" data-track-title="有封面"><a class="ll-card__body" href="/video/993796/"><span class="ll-card__art"><img src="/static/web/images/cover-placeholder.png?v=20261219001" data-src="https://pic.bnghgs.cn/upload_01/upload/20261225/2026122503000747179.webp?auth_key=123-0-0-abc#fb=https%3A%2F%2Fexample" alt="有封面" loading="lazy"></span><h3>有封面</h3></a></article>` +
		`<article class="ll-card" data-track-id="993797"><a class="ll-card__body" href="/video/993797/"><span class="ll-card__art"><img src="/static/web/images/cover-placeholder.png?v=20261219001"></span><h3>无封面</h3></a></article>`
	items := parseLanguoCatalogCards(page, "")
	if len(items) != 2 {
		t.Fatalf("应解析 2 张卡片，实际 %d", len(items))
	}
	want := "https://pic.bnghgs.cn/upload_01/upload/20261225/2026122503000747179.webp"
	if items[0].Cover != want || items[0].CoverURL != want {
		t.Fatalf("封面解析错误：cover=%q coverURL=%q want=%q", items[0].Cover, items[0].CoverURL, want)
	}
	if items[1].Cover != "" || items[1].CoverURL != "" {
		t.Fatalf("占位图不应被当成封面：%q / %q", items[1].Cover, items[1].CoverURL)
	}
}

func TestLanguoCoverURLUsesImageCDN(t *testing.T) {
	cases := []struct{ raw, want string }{
		{`/upload_01/upload/20261224/2026122420284327741.jpeg`, "https://pic.bnghgs.cn/upload_01/upload/20261224/2026122420284327741.jpeg"},
		{`https://pic.bnghgs.cn/upload_01/upload/x.webp?auth_key=1-0-0-abc#fb=https%3A%2F%2Fexample`, "https://pic.bnghgs.cn/upload_01/upload/x.webp"},
		{`//pic.bnghgs.cn/upload_01/upload/x.webp?auth_key=1`, "https://pic.bnghgs.cn/upload_01/upload/x.webp"},
		{``, ""},
	}
	for _, c := range cases {
		if got := languoCoverURL(c.raw); got != c.want {
			t.Errorf("raw=%q got=%q want=%q", c.raw, got, c.want)
		}
	}
}

func TestParseLanguoDetailMetaCoverUsesImageCDN(t *testing.T) {
	body := `<script>{"data":{"cover":"/upload_01/upload/20261224/2026122420284327741.jpeg"}}</script>`
	if got := parseLanguoDetailMeta(body, "993796").Cover; got != "https://pic.bnghgs.cn/upload_01/upload/20261224/2026122420284327741.jpeg" {
		t.Fatalf("详情相对 cover 应拼图片 CDN，实际 %q", got)
	}
	escaped := `<script>{&#34;cover&#34;:&#34;/upload_01/upload/20261224/2026122420284327741.jpeg&#34;}</script>`
	if got := parseLanguoDetailMeta(escaped, "993796").Cover; got != "https://pic.bnghgs.cn/upload_01/upload/20261224/2026122420284327741.jpeg" {
		t.Fatalf("详情转义 cover 应拼图片 CDN，实际 %q", got)
	}
}
