package core

import "testing"

func TestLanguoTitleIsPlaceholder(t *testing.T) {
	cases := []struct {
		title string
		want  bool
	}{
		{"蓝果短剧 991420", true},
		{"蓝果短剧 1", true},
		{"蓝果短剧 ", true},
		{"", true},
		{"  ", true},
		{"蓝果短剧 991420 加料", false},
		{"寄生虫认主靠接吻传讯", false},
		{"蓝果短剧", true},
		{"制服诱惑群P派对", false},
	}
	for _, c := range cases {
		if got := languoTitleIsPlaceholder(c.title); got != c.want {
			t.Errorf("title=%q got=%v want=%v", c.title, got, c.want)
		}
	}
}

func TestSourceNeedsTitleRepair(t *testing.T) {
	cases := []struct {
		drama nativeDrama
		want  bool
	}{
		{nativeDrama{Source: sourceLanguo, Title: "蓝果短剧 991420"}, true},
		{nativeDrama{Source: sourceLanguo, Title: ""}, true},
		{nativeDrama{Source: sourceLanguo, Title: "寄生虫认主靠接吻传讯"}, false},
		{nativeDrama{Source: sourceHuangdou, Title: "蓝果短剧 991420"}, false},
		{nativeDrama{Source: sourceHuangdou, Title: ""}, false},
	}
	for _, c := range cases {
		if got := sourceNeedsTitleRepair(c.drama); got != c.want {
			t.Errorf("drama=%+v got=%v want=%v", c.drama, got, c.want)
		}
	}
}
