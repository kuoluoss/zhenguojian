package core

import "testing"

func TestHuangguoVideoCandidatesCoverRenamedDomain(t *testing.T) {
	candidates := providerURLCandidates("https://huangguoai.world/videos?sort=hot")
	if len(candidates) != 2 {
		t.Fatalf("剧场候选域名数量异常：%v", candidates)
	}
	if candidates[0] != "https://huangguoai.world/videos?sort=hot" ||
		candidates[1] != "https://huangguoai.fit/videos?sort=hot" {
		t.Fatalf("剧场候选域名顺序异常：%v", candidates)
	}
	if providerSourceForURL("https://huangguoai.world/series/abc") != sourceHuangguoVideo {
		t.Fatal("新域名没有归到剧场站源")
	}
	if source := providerSourceForURL("https://huangguoai.fit/series/abc"); source != sourceHuangguoVideo {
		t.Fatal("旧域名没有归到剧场站源", source)
	}
}
