package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	librespot "github.com/devgianlu/go-librespot"
	extmetadatapb "github.com/devgianlu/go-librespot/proto/spotify/extendedmetadata"
	metadatapb "github.com/devgianlu/go-librespot/proto/spotify/metadata"
	"github.com/devgianlu/go-librespot/spclient"
)

type spotifyPlaylistExport struct {
	PlaylistID  string                           `json:"playlist_id"`
	Title       string                           `json:"title"`
	TotalItems  int                              `json:"total_items"`
	Tracks      []spotifyPlaylistTrackExport     `json:"tracks"`
	Unavailable []spotifyPlaylistUnavailableItem `json:"unavailable"`
}

type spotifyPlaylistTrackExport struct {
	Position  int      `json:"position"`
	SpotifyID string   `json:"spotify_id"`
	Title     string   `json:"title"`
	Artists   []string `json:"artists"`
	ISRC      string   `json:"isrc"`
	Duration  int64    `json:"duration_ms,omitempty"`
}

type spotifyPlaylistUnavailableItem struct {
	Position int    `json:"position"`
	Title    string `json:"title"`
	Reason   string `json:"reason"`
}

func exportSpotifyPlaylist(
	ctx context.Context,
	writer io.Writer,
	sp *spclient.Spclient,
	playlistID string,
	playlistName string,
	links []string,
) error {
	export := spotifyPlaylistExport{
		PlaylistID:  playlistID,
		Title:       playlistName,
		TotalItems:  len(links),
		Tracks:      make([]spotifyPlaylistTrackExport, 0, len(links)),
		Unavailable: make([]spotifyPlaylistUnavailableItem, 0),
	}
	if export.Title == "" {
		export.Title = playlistID
	}

	for index, link := range links {
		kind, spotifyID := splitSpotifyLink(link)
		if kind != "track" || spotifyID == "" {
			export.Unavailable = append(export.Unavailable, spotifyPlaylistUnavailableItem{
				Position: index + 1,
				Title:    "Unavailable playlist item",
				Reason:   "item is not a Spotify track",
			})
			continue
		}

		trackID, err := librespot.SpotifyIdFromBase62(librespot.SpotifyIdTypeTrack, spotifyID)
		if err != nil {
			return fmt.Errorf("playlist item %d has an invalid track ID: %w", index+1, err)
		}
		var metadata metadatapb.Track
		if err := withActivityProgress(fmt.Sprintf("Playlist track %d metadata", index+1), func() error {
			return sp.ExtendedMetadataSimple(ctx, *trackID, extmetadatapb.ExtensionKind_TRACK_V4, &metadata)
		}); err != nil {
			return fmt.Errorf("playlist item %d metadata: %w", index+1, err)
		}

		artists := make([]string, 0, len(metadata.GetArtist()))
		for _, artist := range metadata.GetArtist() {
			if name := strings.TrimSpace(artist.GetName()); name != "" {
				artists = append(artists, name)
			}
		}
		isrc := ""
		for _, externalID := range metadata.GetExternalId() {
			if strings.EqualFold(externalID.GetType(), "isrc") {
				isrc = strings.TrimSpace(externalID.GetId())
				break
			}
		}
		track := spotifyPlaylistTrackExport{
			Position:  index + 1,
			SpotifyID: spotifyID,
			Title:     strings.TrimSpace(metadata.GetName()),
			Artists:   artists,
			ISRC:      isrc,
		}
		if duration := metadata.GetDuration(); duration > 0 {
			track.Duration = int64(duration)
		}
		export.Tracks = append(export.Tracks, track)
	}

	return writeSpotifyPlaylistExport(writer, export)
}

func writeSpotifyPlaylistExport(writer io.Writer, playlist spotifyPlaylistExport) error {
	if err := json.NewEncoder(writer).Encode(playlist); err != nil {
		return fmt.Errorf("write playlist JSON: %w", err)
	}
	return nil
}
