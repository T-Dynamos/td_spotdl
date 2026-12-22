package main

import (
	"strings"
	"testing"

	metadatapb "github.com/devgianlu/go-librespot/proto/spotify/metadata"
)

func TestMetadataTrackLabel(t *testing.T) {
	track := &metadatapb.Track{
		Name:   ptr("Song"),
		Artist: []*metadatapb.Artist{{Name: ptr("Artist")}},
	}
	if got := metadataTrackLabel(track); got != "Song — Artist" {
		t.Fatalf("unexpected track label: %q", got)
	}
}

func TestTrackQueueLineFallbackAndTruncation(t *testing.T) {
	fallback := trackQueueLine(0, "spotify:track:abc123", "")
	if fallback != "01. Track abc123" {
		t.Fatalf("unexpected fallback queue line: %q", fallback)
	}

	line := trackQueueLine(1, "spotify:track:abc123", strings.Repeat("x", 100))
	if len([]rune(line)) > 72 || !strings.HasSuffix(line, "...") {
		t.Fatalf("queue line should be truncated: %q", line)
	}
}
