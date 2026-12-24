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
