package core

import "testing"

func TestHuangguoVideoCandidatesStaySingleAfterRedirect(t *testing.T) {
	downloader := &Downloader{providerHosts: map[string]string{sourceHuangguoVideo: "https://huangguoai.world"}}
	candidates := downloader.providerURLCandidates("https://huangguoai.fit/series/synthetic")
	if len(candidates) != 1 || candidates[0] != "https://huangguoai.world/series/synthetic" {
		t.Fatalf("huangguo-video redirect is not a mirror race, got %v", candidates)
	}
}

func TestHuangguoVideoBaseURLFollowsRecordedRedirect(t *testing.T) {
	downloader := &Downloader{providerHosts: map[string]string{sourceHuangguoVideo: "https://huangguoai.world"}}
	if got := downloader.providerBaseURL(sourceHuangguoVideo); got != "https://huangguoai.world" {
		t.Fatalf("expected recorded redirect host, got %q", got)
	}
	if got := providerSourceForURL("https://huangguoai.world/series/synthetic"); got != sourceHuangguoVideo {
		t.Fatalf("huangguoai.world must stay huangguo-video, got %q", got)
	}
}
