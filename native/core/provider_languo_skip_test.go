package core

import (
	"testing"
	"time"
)

// 模拟 app_sources.go 的筛选逻辑：占位标题必须绕过 24 小时跳过。
func TestPlaceholderBypassesMetadataSkip(t *testing.T) {
	source := sourceLanguo
	operation := "metadata"

	items := []nativeDrama{
		{ID: "languo:992014", Source: source, Title: "蓝果短剧 992014"},
		{ID: "languo:992013", Source: source, Title: "和邻居交换了身体三天"},
	}
	checked := map[string]time.Time{
		"languo:992014": time.Now(), // 刚检查过（模拟旧数据）
		"languo:992013": time.Now(),
	}
	retry := map[string]time.Time{}

	var pending []nativeDrama
	for _, drama := range items {
		placeholder := sourceNeedsTitleRepair(drama)
		if !placeholder && operation != "vipMetadata" && time.Since(checked[drama.ID]) < 24*time.Hour {
			continue
		}
		if time.Now().Before(retry[drama.ID]) {
			continue
		}
		pending = append(pending, drama)
	}

	if len(pending) != 1 {
		t.Fatalf("应只选中 1 条占位条目，实际 %d 条：%+v", len(pending), pending)
	}
	if pending[0].ID != "languo:992014" {
		t.Fatalf("选中的条目错误：%s", pending[0].ID)
	}
	t.Logf("✅ 占位条目 %s 正确绕过 24 小时跳过，正常条目被跳过", pending[0].ID)
}
