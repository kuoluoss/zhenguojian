package core

import "testing"

func hongguoVvcVariant(codec, definition, height, width string) map[string]any {
	return map[string]any{
		"main_url": "https://cdn.example.test/" + height + ".mp4",
		"video_meta": map[string]any{
			"codec_type": codec,
			"vheight":    height,
			"vwidth":     width,
			"definition": definition,
		},
		"gear_des_key": "0:MP4|2:" + codec + "|4:" + definition,
	}
}

func TestHongguoAppMediaSelectsByteVC2ForTranscode(t *testing.T) {
	model := map[string]any{
		"video_duration": 60,
		"video_list": []any{
			hongguoVvcVariant("bytevc2", "1080p", "1080", "1920"),
			hongguoVvcVariant("bytevc2", "720p", "720", "1280"),
			hongguoVvcVariant("bytevc2", "360p", "360", "640"),
		},
	}
	media, err := selectHongguoAppMedia(model)
	if err != nil {
		t.Fatalf("expected bytevc2 to be selected for transcode, got %v", err)
	}
	if !media.Transcode {
		t.Fatal("expected transcode marker on bytevc2 media")
	}
	if media.Quality != 720 {
		t.Fatalf("expected 720p fallback selection, got %d", media.Quality)
	}
	if len(media.Variants) != 3 {
		t.Fatalf("expected all transcode variants, got %d", len(media.Variants))
	}
	for _, variant := range media.Variants {
		if !variant.Transcode {
			t.Fatal("expected every bytevc2 variant to keep the transcode marker")
		}
	}
	choice := nativePlaybackChoices(media, 0)
	if len(choice.media) == 0 || !choice.media[0].Transcode {
		t.Fatal("expected native playback choices to keep transcode marker")
	}
	if choice.media[0].Quality != 1080 {
		t.Fatalf("expected auto quality to keep the highest transcode variant, got %d", choice.media[0].Quality)
	}
}

func TestHongguoAppMediaPrefersCompatibleCodecOverTranscode(t *testing.T) {
	model := map[string]any{
		"video_duration": 60,
		"video_list": []any{
			hongguoVvcVariant("bytevc2", "1080p", "1080", "1920"),
			hongguoVvcVariant("bytevc1", "720p", "720", "1280"),
		},
	}
	media, err := selectHongguoAppMedia(model)
	if err != nil {
		t.Fatal(err)
	}
	if media.Transcode {
		t.Fatal("expected native-compatible bytevc1 to win without transcode")
	}
	if media.Quality != 720 {
		t.Fatalf("expected bytevc1 720p, got %d", media.Quality)
	}
}
