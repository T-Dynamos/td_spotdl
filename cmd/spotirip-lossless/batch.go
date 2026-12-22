package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	librespot "github.com/devgianlu/go-librespot"
	connectpb "github.com/devgianlu/go-librespot/proto/spotify/connectstate"
	extmetadatapb "github.com/devgianlu/go-librespot/proto/spotify/extendedmetadata"
	metadatapb "github.com/devgianlu/go-librespot/proto/spotify/metadata"
	"github.com/devgianlu/go-librespot/session"
	"github.com/devgianlu/go-librespot/spclient"
)

type playlistInfo struct {
	name string
}

type spotifyConnection struct {
	sess   *session.Session
	client *http.Client
}

func (c *spotifyConnection) open(ctx context.Context, options cliOptions) error {
	if c.sess != nil {
		return nil
	}
	sess, client, err := openSession(ctx, options)
	if err != nil {
		return err
	}
	c.sess, c.client = sess, client
	return nil
}

func (c *spotifyConnection) close() {
	if c.sess != nil {
		c.sess.Close()
		c.sess = nil
	}
}

var sharedSearchClient = newSearchClient()

func resolveSearchLink(ctx context.Context, sp *spclient.Spclient, client *http.Client, options cliOptions, labels map[string]string) (string, error) {
	ui.Info("Search: %q", options.searchQuery)
	results, err := sharedSearchClient.SearchTracks(ctx, sp, client, options.searchQuery, options.searchLimit)
	if err != nil {
		return "", err
	}
	chosen, err := chooseSearchResult(options.searchQuery, results, options.pickSearch)
	if err != nil {
		return "", err
	}
	ui.Info("Selected: %s — %s", chosen.ArtistString(), chosen.Name)
	if chosen.Name != "" {
		labels[canonicalTrack(chosen.URL)] = chosen.Name + " — " + chosen.ArtistString()
	}
	return chosen.URL, nil
}

func resolveLinks(ctx context.Context, options cliOptions, connection *spotifyConnection, labels map[string]string) ([]string, *playlistInfo, error) {
	if options.searchQuery != "" {
		if err := connection.open(ctx, options); err != nil {
			return nil, nil, err
		}
		trackURL, err := resolveSearchLink(ctx, connection.sess.Spclient(), connection.client, options, labels)
		if err != nil {
			return nil, nil, err
		}
		return []string{trackURL}, nil, nil
	}
	if info, err := os.Stat(options.link); err == nil && info.Mode().IsRegular() {
		data, err := os.ReadFile(options.link)
		if err != nil {
			return nil, nil, err
		}
		var links []string
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			nested := options
			if looksLikeSearchQuery(line) {
				if _, statErr := os.Stat(line); errors.Is(statErr, os.ErrNotExist) {
					if err := connection.open(ctx, options); err != nil {
						return nil, nil, err
					}
					nested.searchQuery = line
					nested.link = ""
					trackURL, err := resolveSearchLink(ctx, connection.sess.Spclient(), connection.client, nested, labels)
					if err != nil {
						return nil, nil, fmt.Errorf("%s: %w", line, err)
					}
					links = append(links, trackURL)
					continue
				}
			}
			nested.link = line
			resolved, _, err := resolveLinks(ctx, nested, connection, labels)
			if err != nil {
				return nil, nil, fmt.Errorf("%s: %w", line, err)
			}
			links = append(links, resolved...)
		}
		return uniqueTrackLinks(links), nil, nil
	}
	kind, id := splitSpotifyLink(options.link)
	if kind == "track" || kind == "episode" {
		canonical := canonicalTrack(options.link)
		if canonical == "" {
			return nil, nil, fmt.Errorf("a valid Spotify track or episode link is required")
		}
		return []string{canonical}, nil, nil
	}
	if kind != "album" && kind != "artist" && kind != "playlist" {
		return nil, nil, fmt.Errorf("a supported Spotify link or link list is required")
	}
	if err := connection.open(ctx, options); err != nil {
		return nil, nil, err
	}
	sp := connection.sess.Spclient()
	var links []string
	var info *playlistInfo
	switch kind {
	case "album":
		ui.Info("Resolving album")
		albumID, err := librespot.SpotifyIdFromBase62(librespot.SpotifyIdTypeAlbum, id)
		if err != nil {
			return nil, nil, err
		}
		var album metadatapb.Album
		if err := withActivityProgress("Album metadata", func() error {
			return sp.ExtendedMetadataSimple(ctx, *albumID, extmetadatapb.ExtensionKind_ALBUM_V4, &album)
		}); err != nil {
			return nil, nil, fmt.Errorf("album metadata: %w", err)
		}
		for _, disc := range album.Disc {
			for _, track := range disc.Track {
				link := trackLink(track)
				links = append(links, link)
				if label := metadataTrackLabel(track); label != "" {
					labels[canonicalTrack(link)] = label
				}
			}
		}
	case "artist":
		artistID, err := librespot.SpotifyIdFromBase62(librespot.SpotifyIdTypeArtist, id)
		if err != nil {
			return nil, nil, err
		}
		var artist metadatapb.Artist
		if err := withActivityProgress("Artist metadata", func() error {
			return sp.ExtendedMetadataSimple(ctx, *artistID, extmetadatapb.ExtensionKind_ARTIST_V4, &artist)
		}); err != nil {
			return nil, nil, fmt.Errorf("artist metadata: %w", err)
		}
		for _, group := range artist.TopTrack {
			for _, track := range group.Track {
				link := trackLink(track)
				links = append(links, link)
				if label := metadataTrackLabel(track); label != "" {
					labels[canonicalTrack(link)] = label
				}
			}
		}
		for _, group := range [][]*metadatapb.AlbumGroup{artist.AlbumGroup, artist.SingleGroup, artist.CompilationGroup, artist.AppearsOnGroup} {
			for _, albumGroup := range group {
				for _, album := range albumGroup.Album {
					for _, disc := range album.Disc {
						for _, track := range disc.Track {
							link := trackLink(track)
							links = append(links, link)
							if label := metadataTrackLabel(track); label != "" {
								labels[canonicalTrack(link)] = label
							}
						}
					}
				}
			}
		}
	case "playlist":
		playlistID, err := librespot.SpotifyIdFromBase62(librespot.SpotifyIdTypePlaylist, id)
		if err != nil {
			return nil, nil, err
		}
		var playlist *connectpb.Context
		err = withActivityProgress("Playlist metadata", func() error {
			var playlistErr error
			playlist, playlistErr = sp.PlaylistContext(ctx, *playlistID)
			return playlistErr
		})
		if err != nil {
			return nil, nil, fmt.Errorf("Playlist: %w", err)
		}
		if len(playlist.Pages) == 0 {
			return nil, nil, fmt.Errorf("playlist contains no track page")
		}
		info = &playlistInfo{name: playlist.Metadata["context_description"]}
		if info.name == "" {
			info.name = id
		}
		if owner := playlist.Metadata["context_owner"]; owner != "" {
			info.name += " by " + owner
		}
		page := playlist.Pages[0]
		for {
			for _, track := range page.Tracks {
				link := track.GetUri()
				links = append(links, link)
				title := track.Metadata["title"]
				artist := track.Metadata["artist_name"]
				if artist == "" {
					artist = track.Metadata["artist"]
				}
				if title != "" {
					label := title
					if artist != "" {
						label += " — " + artist
					}
					labels[canonicalTrack(link)] = label
				}
			}
			if page.NextPageUrl == "" {
				break
			}
			err = withActivityProgress("Playlist page", func() error {
				var pageErr error
				page, pageErr = sp.PlaylistPage(ctx, page.NextPageUrl)
				return pageErr
			})
			if err != nil {
				return nil, nil, fmt.Errorf("playlist page: %w", err)
			}
		}
	}
	if options.exportPlaylist {
		return links, info, nil
	}
	return uniqueTrackLinks(links), info, nil
}

func metadataTrackLabel(track *metadatapb.Track) string {
	if track == nil {
		return ""
	}
	artists := make([]string, 0, len(track.Artist))
	for _, artist := range track.Artist {
		if name := strings.TrimSpace(artist.GetName()); name != "" {
			artists = append(artists, name)
		}
	}
	title := strings.TrimSpace(track.GetName())
	switch {
	case title != "" && len(artists) > 0:
		return title + " — " + strings.Join(artists, ", ")
	case title != "":
		return title
	case len(artists) > 0:
		return strings.Join(artists, ", ")
	default:
		return ""
	}
}

func trackQueueLine(index int, link, label string) string {
	if strings.TrimSpace(label) == "" {
		_, id := splitSpotifyLink(link)
		label = "Track " + id
	}
	line := fmt.Sprintf("%02d. %s", index+1, strings.Join(strings.Fields(label), " "))
	const maxRunes = 72
	runes := []rune(line)
	if len(runes) > maxRunes {
		line = string(runes[:maxRunes-3]) + "..."
	}
	return line
}

func splitSpotifyLink(link string) (string, string) {
	for _, prefix := range []string{"track", "episode", "album", "artist", "playlist"} {
		if strings.HasPrefix(link, "spotify:"+prefix+":") {
			return prefix, strings.TrimPrefix(link, "spotify:"+prefix+":")
		}
		marker := "/" + prefix + "/"
		if strings.Contains(link, marker) {
			tail := strings.SplitN(strings.SplitN(link, marker, 2)[1], "?", 2)[0]
			if prefix == "track" && strings.HasPrefix(tail, "spotify:track:") {
				return "track", tail
			}
			return prefix, tail
		}
	}
	if strings.HasPrefix(link, "spotify:track:") {
		return "track", strings.TrimPrefix(link, "spotify:track:")
	}
	return "", ""
}

func trackLink(track *metadatapb.Track) string {
	if uri := track.GetCanonicalUri(); uri != "" {
		return uri
	}
	if len(track.GetGid()) == 16 {
		return librespot.SpotifyIdFromGid(librespot.SpotifyIdTypeTrack, track.GetGid()).Uri()
	}
	return ""
}

func uniqueTrackLinks(links []string) []string {
	seen := make(map[string]bool)
	var result []string
	for _, link := range links {
		canonical := canonicalTrack(link)
		if canonical == "" || seen[canonical] {
			continue
		}
		seen[canonical] = true
		result = append(result, canonical)
	}
	return result
}

func run(ctx context.Context, options cliOptions) error {
	if options.exportPlaylist {
		originalUI := ui
		ui = newTerminalUI(os.Stderr, os.Stderr)
		defer func() { ui = originalUI }()
	}
	kind, id := splitSpotifyLink(options.link)
	if options.searchQuery != "" {
		kind = "search"
		id = "<redacted>"
	} else if kind == "" {
		kind = "file"
		id = "<redacted>"
	}
	options.debug.Printf("command_start version=%s input_kind=%s input_id=%s audio_quality=%s video=%t video_only=%t verify=%t", currentVersion, kind, id, options.audioQuality, options.video, options.videoOnly, options.verify)
	if options.selfTest {
		sess, client, err := openSession(ctx, options)
		if err != nil {
			return err
		}
		defer sess.Close()
		return selfTest(ctx, sess.Spclient(), client)
	}
	connection := &spotifyConnection{}
	defer connection.close()
	trackLabels := make(map[string]string)
	links, playlist, err := resolveLinks(ctx, options, connection, trackLabels)
	if err != nil {
		return err
	}
	if !options.exportPlaylist && options.limit > 0 && len(links) > options.limit {
		links = links[:options.limit]
	}
	if options.exportPlaylist {
		if playlist == nil || connection.sess == nil {
			return fmt.Errorf("--export-playlist requires a Spotify playlist")
		}
		_, playlistID := splitSpotifyLink(options.link)
		return exportSpotifyPlaylist(
			ctx,
			os.Stdout,
			connection.sess.Spclient(),
			playlistID,
			playlist.name,
			links,
		)
	}
	if len(links) == 0 {
		return fmt.Errorf("no tracks found to download")
	}
	allLinks := links
	paths := make(map[string]string)
	if options.onDuplicate == "skip" {
		index, err := buildDuplicateIndex(options.outputDir)
		if err != nil {
			return err
		}
		for _, link := range links {
			if path, ok := index[link]; ok {
				paths[link] = path
			}
		}
		links = filterDuplicateLinks(links, index)
		if len(links) == 0 {
			ui.Info("Nothing to download")
			if playlist != nil {
				return savePlaylist(options.outputDir, playlist, allLinks, paths)
			}
			return nil
		}
	}
	queueLines := []string{
		fmt.Sprintf("Tracks:  %d", len(links)),
		"Mode:    sequential",
		fmt.Sprintf("Output:  %s", options.outputDir),
		"Queue:",
	}
	for index, link := range links {
		queueLines = append(queueLines, trackQueueLine(index, link, trackLabels[canonicalTrack(link)]))
	}
	ui.Panel("Download Queue", queueLines)
	var failures []string
	succeeded, notStarted := 0, 0
	var sessionErr error
	if connection.sess == nil {
		ui.Info("Opening download session")
		sessionErr = connection.open(ctx, options)
	}
	if sessionErr != nil {
		failures = append(failures, fmt.Sprintf("%s: %v", links[0], sessionErr))
		notStarted = len(links) - 1
	}
	batchBar := ui.NewItemProgress("Downloads", len(links))
	received := 0
	if sessionErr != nil {
		received = 1
		batchBar.Set(1)
	}
	rateLimited := false
	for i, link := range links {
		if sessionErr != nil {
			break
		}
		if i > 0 {
			eta := formatETA(int64(received), int64(len(links)), time.Since(batchBar.started).Seconds())
			cooldown := jitterAround(15*time.Second, 5*time.Second)
			label := "Cooldown • download ETA " + eta
			if i%7 == 0 {
				cooldown += 30*time.Second + randomJitter(90*time.Second)
				label = "Cooldown • occasional pause • download ETA " + eta
			}
			if err := waitWithProgress(ctx, label, cooldown); err != nil {
				failures = append(failures, fmt.Sprintf("waiting before next track: %v", err))
				notStarted = len(links) - received
				break
			}
		}
		ui.Info("Track %d/%d", i+1, len(links))
		jobOptions := options
		jobOptions.link = link
		jobOptions.inBatch = false
		var path string
		err := download(ctx, ctx, jobOptions, connection.sess, connection.client, &path)
		received++
		batchBar.Set(int64(received))
		if path != "" {
			paths[link] = path
		}
		if err == nil || errors.Is(err, errDuplicate) {
			succeeded++
			continue
		}
		if errors.Is(err, errRateLimited) {
			rateLimited = true
			notStarted = len(links) - received
			break
		}
		failures = append(failures, fmt.Sprintf("%s: %v", link, err))
		if ctx.Err() != nil {
			notStarted = len(links) - received
			break
		}
	}
	if received == len(links) {
		batchBar.Finish()
	} else {
		batchBar.Stop()
	}
	summaryLines := []string{
		fmt.Sprintf("Succeeded: %d", succeeded),
		fmt.Sprintf("Failed:    %d", len(failures)),
	}
	if notStarted > 0 {
		summaryLines = append(summaryLines, fmt.Sprintf("Not started: %d", notStarted))
	}
	ui.Panel("Batch Summary", summaryLines)
	if playlist != nil {
		if err := savePlaylist(options.outputDir, playlist, allLinks, paths); err != nil {
			failures = append(failures, err.Error())
		}
	}
	var messages []string
	if len(failures) > 0 {
		messages = append(messages, fmt.Sprintf("failed downloads:\n%s", strings.Join(failures, "\n")))
	}
	if rateLimited {
		messages = append(messages, fmt.Sprintf("%v; wait and run the command again, completed files are kept", errRateLimited))
	}
	if len(messages) > 0 {
		return errors.New(strings.Join(messages, "\n"))
	}
	return nil
}
