package main

import (
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	metadatapb "github.com/devgianlu/go-librespot/proto/spotify/metadata"
)

func TestSafeNameForOS(t *testing.T) {
	tests := []struct {
		input, goos, expected string
	}{
		{"Artist: Title", "linux", "Artist: Title"},
		{"Artist: Title", "windows", "Artist_ Title"},
		{"A/B\\C", "windows", "A_B_C"},
		{"CON.flac", "windows", "_CON.flac"},
		{"LPT9", "windows", "_LPT9"},
		{"COM0", "windows", "COM0"},
		{"normal", "windows", "normal"},
		{"...", "windows", "Unknown"},
		{"Night , Blooming Jasmine .", "linux", "Night , Blooming Jasmine"},
		{"Night , Blooming Jasmine .", "windows", "Night , Blooming Jasmine"},
		{" Title . ", "windows", "Title"},
		{"..Title..", "linux", "Title"},
		{"   .   ", "linux", "Unknown"},
	}
	for _, test := range tests {
		if actual := safeNameForOS(test.input, test.goos); actual != test.expected {
			t.Errorf("safeNameForOS(%q, %q) = %q, expected %q", test.input, test.goos, actual, test.expected)
		}
	}
}

func TestSafeNameTruncatesAtRuneBoundary(t *testing.T) {
	name := safeNameForOS(strings.Repeat("界", 60), "linux")
	if !utf8.ValidString(name) {
		t.Fatalf("safeNameForOS returned invalid UTF-8: %q", name)
	}
	if len(name) > 160 {
		t.Fatalf("safeNameForOS returned %d bytes, expected at most 160", len(name))
	}
}

func TestRenderOutputPathTrimsTrailingNamePunctuation(t *testing.T) {
	title := "Night , Blooming Jasmine ."
	track := &metadatapb.Track{
		Name:   ptr(title),
		Number: ptr(int32(1)),
		Album:  &metadatapb.Album{Name: ptr(title)},
		Artist: []*metadatapb.Artist{{Name: ptr("fakemink")}},
	}
	path, err := renderOutputPath(cliOptions{outputDir: "."}, track, ".flac")
	if err != nil {
		t.Fatal(err)
	}
	expected := filepath.Join(".", "fakemink - Night , Blooming Jasmine.flac")
	if path != expected {
		t.Fatalf("renderOutputPath = %q, expected %q", path, expected)
	}

	nested, err := renderOutputPath(cliOptions{
		outputDir:      "downloads",
		outputTemplate: "{artist}/{album}/{track} - {title}.{ext}",
	}, track, ".flac")
	if err != nil {
		t.Fatal(err)
	}
	expectedNested := filepath.Join("downloads", "fakemink", "Night , Blooming Jasmine", "1 - Night , Blooming Jasmine.flac")
	if nested != expectedNested {
		t.Fatalf("renderOutputPath nested = %q, expected %q", nested, expectedNested)
	}
}
