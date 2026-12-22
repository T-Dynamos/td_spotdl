package main

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestParseArgumentsExportPlaylistRequiresPlaylistURL(t *testing.T) {
	options, err := parseArguments([]string{
		"--export-playlist",
		"https://open.spotify.com/playlist/37i9dQZF1DXcBWIGoYBM5M",
	})
	if err != nil {
		t.Fatalf("parseArguments failed: %v", err)
	}
	if !options.exportPlaylist {
		t.Fatal("expected playlist export mode")
	}

	if _, err := parseArguments([]string{
		"--export-playlist",
		"https://open.spotify.com/track/5HNCy40Ni5BZJFw1TKzRsC",
	}); err == nil {
		t.Fatal("expected non-playlist URL to be rejected")
	}
}

func TestWriteSpotifyPlaylistExportJSON(t *testing.T) {
	want := spotifyPlaylistExport{
		PlaylistID: "37i9dQZF1DXcBWIGoYBM5M",
		Title:      "Playlist",
		TotalItems: 2,
		Tracks: []spotifyPlaylistTrackExport{{
			Position:  1,
			SpotifyID: "5HNCy40Ni5BZJFw1TKzRsC",
			Title:     "Song",
			Artists:   []string{"Artist"},
			ISRC:      "USABC1234567",
			Duration:  180000,
		}},
		Unavailable: []spotifyPlaylistUnavailableItem{{
			Position: 2,
			Title:    "Unavailable playlist item",
			Reason:   "item is not a Spotify track",
		}},
	}
	var output bytes.Buffer
	if err := writeSpotifyPlaylistExport(&output, want); err != nil {
		t.Fatalf("writeSpotifyPlaylistExport failed: %v", err)
	}
	var got spotifyPlaylistExport
	if err := json.Unmarshal(output.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON output: %v", err)
	}
	if got.PlaylistID != want.PlaylistID || got.Title != want.Title ||
		got.TotalItems != want.TotalItems || len(got.Tracks) != 1 ||
		got.Tracks[0].ISRC != want.Tracks[0].ISRC ||
		len(got.Unavailable) != 1 ||
		got.Unavailable[0].Position != want.Unavailable[0].Position {
		t.Fatalf("unexpected JSON export: %+v", got)
	}
}
