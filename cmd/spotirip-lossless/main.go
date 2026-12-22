package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"

	librespot "github.com/devgianlu/go-librespot"
	downloadpb "github.com/devgianlu/go-librespot/proto/spotify/download"
	extmetadatapb "github.com/devgianlu/go-librespot/proto/spotify/extendedmetadata"
	audiofilespb "github.com/devgianlu/go-librespot/proto/spotify/extendedmetadata/audiofiles"
	metadatapb "github.com/devgianlu/go-librespot/proto/spotify/metadata"
	"github.com/devgianlu/go-librespot/session"
	"github.com/mcbabel/SpotiRip-Lossless/internal/spotifyclean"
)

var trackURLPattern = regexp.MustCompile(`(?:spotify:track:|open\.spotify\.com/(?:intl-[\w-]+/)?track/)([A-Za-z0-9]{22})`)

type credentials struct {
	Username string `json:"username"`
	Data     []byte `json:"data"`
	DeviceID string `json:"device_id"`
}

type cliOptions struct {
	outputDir      string
	credentialPath string
	configPath     string
	initConfig     bool
	exportPlaylist bool
	inBatch        bool
	searchQuery    string
	searchLimit    int
	pickSearch     bool
	link           string
	selectFormat   bool
	video          bool
	wvdPath        string
	help           bool
	limit          int
	onDuplicate    string
	audioQuality   string
	videoQuality   int
	videoOnly      bool
	outputTemplate string
	lyrics         bool
	subtitles      bool
	verify         bool
	selfTest       bool
	selfUpdate     bool
	showVersion    bool
	updateManifest string
	debugLog       string
	debug          *debugLogger
}

type ctrWriter struct {
	writer io.Writer
	engine *spotifyclean.Engine
	offset uint64
}

func (w *ctrWriter) Write(p []byte) (int, error) {
	if err := w.engine.Decrypt(w.offset, p); err != nil {
		return 0, err
	}
	n, err := w.writer.Write(p)
	w.offset += uint64(n)
	return n, err
}

func loadCredentials(path string) (*credentials, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		deviceID := make([]byte, 20)
		if _, err := rand.Read(deviceID); err != nil {
			return nil, false, err
		}
		return &credentials{DeviceID: hex.EncodeToString(deviceID)}, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var stored credentials
	if err := json.Unmarshal(data, &stored); err != nil {
		return nil, false, fmt.Errorf("invalid credential file: %w", err)
	}
	return &stored, true, nil
}

func (c *credentials) save(path string) error {
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	if err := os.WriteFile(path+".tmp", data, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

func parseTrack(value string) (*librespot.SpotifyId, error) {
	match := trackURLPattern.FindStringSubmatch(value)
	if match == nil {
		return nil, fmt.Errorf("a Spotify track link is required")
	}
	id, err := librespot.SpotifyIdFromBase62(librespot.SpotifyIdTypeTrack, match[1])
	if err != nil {
		return nil, err
	}
	return id, nil
}

func nominalAudioBitrate(format metadatapb.AudioFile_Format) int64 {
	switch format {
	case metadatapb.AudioFile_OGG_VORBIS_320:
		return 320000
	case metadatapb.AudioFile_OGG_VORBIS_160, audioFormatOGGVorbis160000Unencrypted:
		return 160000
	case metadatapb.AudioFile_OGG_VORBIS_96:
		return 96000
	}
	return 0
}

func audioQuality(entry *audiofilespb.ExtendedAudioFile) int64 {
	switch entry.File.GetFormat() {
	case metadatapb.AudioFile_FLAC_FLAC_24BIT:
		return 1<<62 + 1
	case metadatapb.AudioFile_FLAC_FLAC:
		return 1 << 62
	}
	if entry.AverageBitrate > 0 {
		return int64(entry.AverageBitrate)
	}
	return nominalAudioBitrate(entry.File.GetFormat())
}

func selectAudio(files []*audiofilespb.ExtendedAudioFile) *audiofilespb.ExtendedAudioFile {
	var selected *audiofilespb.ExtendedAudioFile
	for _, entry := range files {
		if entry == nil || entry.File == nil || entry.File.Format == nil {
			continue
		}
		if selected == nil || audioQuality(entry) > audioQuality(selected) {
			selected = entry
		}
	}
	return selected
}

func audioDescription(entry *audiofilespb.ExtendedAudioFile) string {
	var name string
	switch entry.File.GetFormat() {
	case metadatapb.AudioFile_FLAC_FLAC_24BIT:
		name = "FLAC 24-bit (lossless)"
	case metadatapb.AudioFile_FLAC_FLAC:
		name = "FLAC (lossless)"
	case metadatapb.AudioFile_OGG_VORBIS_96, metadatapb.AudioFile_OGG_VORBIS_160, metadatapb.AudioFile_OGG_VORBIS_320, audioFormatOGGVorbis160000Unencrypted:
		name = "Ogg Vorbis"
	case metadatapb.AudioFile_MP3_256, metadatapb.AudioFile_MP3_320, metadatapb.AudioFile_MP3_160, metadatapb.AudioFile_MP3_96, metadatapb.AudioFile_MP3_160_ENC:
		name = "MP3"
	case metadatapb.AudioFile_AAC_24, metadatapb.AudioFile_AAC_48:
		name = "AAC"
	case metadatapb.AudioFile_XHE_AAC_24, metadatapb.AudioFile_XHE_AAC_16, metadatapb.AudioFile_XHE_AAC_12:
		name = "xHE-AAC"
	default:
		name = entry.File.GetFormat().String()
	}
	if entry.AverageBitrate > 0 {
		return fmt.Sprintf("%s, approximately %.0f kbit/s", name, float64(entry.AverageBitrate)/1000)
	}
	return name
}

func matchesAudioQuality(format metadatapb.AudioFile_Format, quality string) bool {
	switch quality {
	case "", "best":
		return true
	case "flac":
		return format == metadatapb.AudioFile_FLAC_FLAC || format == metadatapb.AudioFile_FLAC_FLAC_24BIT
	case "ogg320":
		return format == metadatapb.AudioFile_OGG_VORBIS_320
	case "ogg160":
		return format == metadatapb.AudioFile_OGG_VORBIS_160
	case "aac":
		switch format {
		case metadatapb.AudioFile_AAC_24, metadatapb.AudioFile_AAC_48, metadatapb.AudioFile_XHE_AAC_24, metadatapb.AudioFile_XHE_AAC_16, metadatapb.AudioFile_XHE_AAC_12:
			return true
		}
	}
	return false
}

func audioExtension(format metadatapb.AudioFile_Format) string {
	switch format {
	case metadatapb.AudioFile_FLAC_FLAC, metadatapb.AudioFile_FLAC_FLAC_24BIT:
		return ".flac"
	case metadatapb.AudioFile_OGG_VORBIS_96, metadatapb.AudioFile_OGG_VORBIS_160, metadatapb.AudioFile_OGG_VORBIS_320, audioFormatOGGVorbis160000Unencrypted:
		return ".ogg"
	case metadatapb.AudioFile_MP3_256, metadatapb.AudioFile_MP3_320, metadatapb.AudioFile_MP3_160, metadatapb.AudioFile_MP3_96, metadatapb.AudioFile_MP3_160_ENC:
		return ".mp3"
	case metadatapb.AudioFile_AAC_24, metadatapb.AudioFile_AAC_48, metadatapb.AudioFile_XHE_AAC_24, metadatapb.AudioFile_XHE_AAC_16, metadatapb.AudioFile_XHE_AAC_12:
		return ".m4a"
	default:
		return ".audio"
	}
}

func safeName(value string) string {
	return safeNameForOS(value, runtime.GOOS)
}

func trimFileName(value string) string {
	for {
		trimmed := strings.Trim(strings.TrimSpace(value), ".")
		if trimmed == value {
			return trimmed
		}
		value = trimmed
	}
}

func safeNameForOS(value, goos string) string {
	value = regexp.MustCompile(`[\x00-\x1f/\\]+`).ReplaceAllString(value, "_")
	if goos == "windows" {
		value = regexp.MustCompile(`[<>:"|?*]+`).ReplaceAllString(value, "_")
	}
	value = trimFileName(value)
	if len(value) > 160 {
		cut := 160
		for cut > 0 && !utf8.RuneStart(value[cut]) {
			cut--
		}
		value = trimFileName(value[:cut])
	}
	if value == "" {
		return "Unknown"
	}
	if goos == "windows" {
		base := strings.ToUpper(strings.SplitN(value, ".", 2)[0])
		reserved := base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" || base == "CLOCK$"
		if len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '1' && base[3] <= '9' {
			reserved = true
		}
		if reserved {
			value = "_" + value
		}
	}
	return value
}

func download(ctx context.Context, licenseCtx context.Context, options cliOptions, sess *session.Session, client *http.Client, savedPath *string) error {
	kind, id := splitSpotifyLink(options.link)
	options.debug.Printf("download_start kind=%s id=%s audio_quality=%s video=%t video_only=%t", kind, id, options.audioQuality, options.video, options.videoOnly)
	if kind == "episode" && (options.video || options.videoOnly) {
		return fmt.Errorf("video options are not supported for podcast episodes")
	}
	sp := sess.Spclient()
	outputDir := options.outputDir
	var track *metadatapb.Track
	var mediaID librespot.SpotifyId
	var audioFiles []*audiofilespb.ExtendedAudioFile
	if kind == "episode" {
		episodeID, err := librespot.SpotifyIdFromBase62(librespot.SpotifyIdTypeEpisode, id)
		if err != nil {
			return err
		}
		var episode metadatapb.Episode
		if err := sp.ExtendedMetadataSimple(ctx, *episodeID, extmetadatapb.ExtensionKind_EPISODE_V4, &episode); err != nil {
			return fmt.Errorf("episode metadata: %w", err)
		}
		mediaID = *episodeID
		options.link = canonicalTrack(mediaID.Uri())
		track = episodeTrack(&episode)
		for _, file := range supportedEpisodeAudio(episode.Audio) {
			audioFiles = append(audioFiles, &audiofilespb.ExtendedAudioFile{File: file})
		}
		if options.lyrics {
			fmt.Println("Lyrics are only supported for music tracks")
		}
	} else {
		trackID, err := parseTrack(options.link)
		if err != nil {
			return err
		}
		track = &metadatapb.Track{}
		if err := withActivityProgress("Track metadata", func() error {
			return sp.ExtendedMetadataSimple(ctx, *trackID, extmetadatapb.ExtensionKind_TRACK_V4, track)
		}); err != nil {
			return fmt.Errorf("track metadata: %w", err)
		}
		mediaID = librespot.SpotifyIdFromGid(librespot.SpotifyIdTypeTrack, track.Gid)
		options.link = canonicalTrack(mediaID.Uri())
		if err := ensureCoverMetadata(ctx, sp, track); err != nil {
			fmt.Printf("Warning: %v\n", err)
		}
		if options.videoOnly {
			return downloadVideo(ctx, sp, client, track, options)
		}
		var audioFilesResponse audiofilespb.AudioFilesExtensionResponse
		if err := withActivityProgress("Audio formats", func() error {
			return sp.ExtendedMetadataSimple(ctx, mediaID, extmetadatapb.ExtensionKind_AUDIO_FILES, &audioFilesResponse)
		}); err != nil {
			return fmt.Errorf("audio formats: %w", err)
		}
		audioFiles = audioFilesResponse.Files
	}
	candidates := audioCandidates(audioFiles, options.audioQuality)
	if len(candidates) == 0 {
		if kind == "episode" {
			return fmt.Errorf("no supported podcast audio format is available; supported formats: OGG Vorbis 96/160/320 and AAC 24")
		}
		return candidateError(options.audioQuality)
	}
	start := 0
	if options.selectFormat {
		chosen, err := promptCandidate(candidates)
		if err != nil {
			return err
		}
		start = chosen
	}
	allowFallback := !options.selectFormat && (options.audioQuality == "" || options.audioQuality == "best")
	var choice candidateChoice
	err := withActivityProgress("License", func() error {
		var licenseErr error
		choice, licenseErr = pickCandidate(candidates, start, allowFallback, func(file *metadatapb.AudioFile) (*spotifyclean.Engine, error) {
			return acquireLicense(licenseCtx, sp, file)
		})
		return licenseErr
	})
	if err != nil {
		if isRateLimited(err) {
			options.debug.Printf("rate_limited kind=%s id=%s", kind, id)
		}
		return err
	}
	selected := candidates[choice.index]
	file := selected.File
	engine := choice.engine
	if engine != nil {
		defer engine.Close()
	}
	fresh := choice.index != start
	if len(choice.tried) > 0 {
		refused := strings.Join(choice.tried, ", ")
		ui.Info("Fallback: %s → %s", refused, audioDescription(selected))
		options.debug.Printf("format_fallback refused=%q selected=%s", refused, file.GetFormat())
	}
	ui.Info("Audio: %s", file.Format.String())

	var resolved *downloadpb.StorageResolveResponse
	err = withActivityProgress("Storage resolve", func() error {
		var resolveErr error
		resolved, resolveErr = sp.ResolveStorageInteractive(ctx, file.FileId, file.Format, false)
		return resolveErr
	})
	if err != nil {
		return fmt.Errorf("Storage Resolve: %w", err)
	}
	if len(resolved.Cdnurl) == 0 {
		return fmt.Errorf("Spotify returned no CDN URL")
	}

	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return err
	}
	outputPath, err := renderOutputPath(options, track, audioExtension(file.GetFormat()))
	if err != nil {
		return err
	}
	renderedPath := outputPath
	outputPath, err = prepareOutputPath(outputPath, options.onDuplicate)
	if err != nil {
		if errors.Is(err, errDuplicate) && savedPath != nil {
			*savedPath = renderedPath
		}
		return err
	}
	if err := os.MkdirAll(filepath.Dir(outputPath), 0o755); err != nil {
		return err
	}
	if err != nil {
		return err
	}
	partPath := outputPath + ".part"
	partFlags := os.O_CREATE | os.O_RDWR
	if fresh {
		partFlags |= os.O_TRUNC
	}
	out, err := os.OpenFile(partPath, partFlags, 0o644)
	if err != nil {
		return fmt.Errorf("output file: %w", err)
	}
	defer out.Close()
	resumeOffset, err := out.Seek(0, io.SeekEnd)
	if err != nil {
		return fmt.Errorf("resume position: %w", err)
	}

	downloadClient := *client
	downloadClient.Timeout = 0
	var lastErr error
	refreshCount := 0
	for attempt := 0; attempt < len(resolved.Cdnurl); attempt++ {
		cdnURL := resolved.Cdnurl[attempt]
		if _, err := out.Seek(resumeOffset, io.SeekStart); err != nil {
			return err
		}
		if err := out.Truncate(resumeOffset); err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, cdnURL, nil)
		if err != nil {
			lastErr = err
			continue
		}
		if resumeOffset > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", resumeOffset))
		}
		var resp *http.Response
		err = withActivityProgress("CDN request", func() error {
			var requestErr error
			resp, requestErr = doWithRetry(ctx, &downloadClient, req)
			return requestErr
		})
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && resumeOffset > 0 {
			resp.Body.Close()
			resumeOffset = 0
			if _, err := out.Seek(0, io.SeekStart); err != nil {
				return err
			}
			if err := out.Truncate(0); err != nil {
				return err
			}
			attempt--
			continue
		}
		if resp.StatusCode == http.StatusForbidden && refreshCount == 0 {
			resp.Body.Close()
			refreshCount++
			err = withActivityProgress("Refresh storage", func() error {
				var resolveErr error
				resolved, resolveErr = sp.ResolveStorageInteractive(ctx, file.FileId, file.Format, false)
				return resolveErr
			})
			if err != nil {
				lastErr = err
				continue
			}
			if len(resolved.Cdnurl) == 0 {
				lastErr = fmt.Errorf("the renewed storage resolve response contains no CDN URL")
				break
			}
			attempt = -1
			continue
		}
		if resp.StatusCode != http.StatusOK && !(resumeOffset > 0 && resp.StatusCode == http.StatusPartialContent) {
			resp.Body.Close()
			lastErr = fmt.Errorf("CDN HTTP %d", resp.StatusCode)
			continue
		}
		if resumeOffset > 0 && resp.StatusCode == http.StatusPartialContent {
			var start int64
			if _, err := fmt.Sscanf(resp.Header.Get("Content-Range"), "bytes %d-", &start); err != nil || start != resumeOffset {
				resp.Body.Close()
				resumeOffset = 0
				if _, err := out.Seek(0, io.SeekStart); err != nil {
					return err
				}
				if err := out.Truncate(0); err != nil {
					return err
				}
				attempt--
				continue
			}
		}
		if resumeOffset > 0 && resp.StatusCode == http.StatusOK {
			resumeOffset = 0
			if _, err := out.Seek(0, 0); err != nil {
				return err
			}
			if err := out.Truncate(0); err != nil {
				return err
			}
		}
		var writer io.Writer = out
		if engine != nil {
			writer = &ctrWriter{writer: out, engine: engine, offset: uint64(resumeOffset)}
		}
		var bar *progressBar
		if !options.inBatch {
			var totalBytes int64
			if resp.ContentLength > 0 {
				totalBytes = resumeOffset + resp.ContentLength
			}
			bar = ui.NewByteProgress(file.Format.String(), totalBytes, resumeOffset)
			writer = &progressWriter{writer: writer, bar: bar}
		}
		_, err = io.CopyBuffer(writer, resp.Body, make([]byte, 256*1024))
		resp.Body.Close()
		if err == nil {
			if bar != nil {
				bar.Finish()
			}
			if err := out.Sync(); err != nil {
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
			if err := validateAudio(partPath, file.GetFormat()); err != nil {
				return err
			}
			if err := normalizeAudio(partPath, file.GetFormat()); err != nil {
				return err
			}
			if err := os.Rename(partPath, outputPath); err != nil {
				return err
			}
			ui.Success("Saved: %s", outputPath)
			if savedPath != nil {
				*savedPath = outputPath
			}
			var lyricsText, lyricsExt string
			if options.lyrics && kind != "episode" {
				lyricsText, lyricsExt, err = fetchLyrics(ctx, client, track)
				if err != nil {
					ui.Warn("Could not download lyrics: %v", err)
				}
			}
			if err := embedMetadata(ctx, client, track, options.link, outputPath, outputDir, lyricsText); err != nil {
				ui.Warn("Could not embed metadata/cover: %v", err)
			}
			if options.lyrics && kind != "episode" && err == nil {
				if lyricsText != "" {
					lyricsPath, writeErr := writeLyricsFile(outputPath, lyricsText, lyricsExt)
					if writeErr != nil {
						ui.Warn("Could not write lyrics file: %v", writeErr)
					} else {
						ui.Success("Lyrics saved: %s", lyricsPath)
					}
				} else {
					ui.Info("No lyrics found")
				}
			}
			if options.verify {
				if err := verifyMedia(ctx, outputPath); err != nil {
					return err
				}
				ui.Success("Validated: %s", outputPath)
			}
			if options.video {
				if err := downloadVideo(ctx, sp, client, track, options); err != nil {
					return fmt.Errorf("video download: %w", err)
				}
			}
			return nil
		}
		lastErr = err
		resumeOffset, _ = out.Seek(0, io.SeekEnd)
	}
	return fmt.Errorf("CDN download: %w", lastErr)
}

func validateAudio(path string, format metadatapb.AudioFile_Format) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	header := make([]byte, 12)
	if _, err := io.ReadFull(file, header); err != nil {
		return fmt.Errorf("audio header: %w", err)
	}
	valid := true
	switch format {
	case metadatapb.AudioFile_FLAC_FLAC, metadatapb.AudioFile_FLAC_FLAC_24BIT:
		valid = string(header[:4]) == "fLaC"
	case metadatapb.AudioFile_OGG_VORBIS_96, metadatapb.AudioFile_OGG_VORBIS_160, metadatapb.AudioFile_OGG_VORBIS_320, audioFormatOGGVorbis160000Unencrypted:
		valid = string(header[:4]) == "OggS"
	case metadatapb.AudioFile_MP3_256, metadatapb.AudioFile_MP3_320, metadatapb.AudioFile_MP3_160, metadatapb.AudioFile_MP3_96, metadatapb.AudioFile_MP3_160_ENC:
		valid = string(header[:3]) == "ID3" || header[0] == 0xff && header[1]&0xe0 == 0xe0
	case metadatapb.AudioFile_AAC_24, metadatapb.AudioFile_AAC_48, metadatapb.AudioFile_XHE_AAC_24, metadatapb.AudioFile_XHE_AAC_16, metadatapb.AudioFile_XHE_AAC_12:
		valid = string(header[4:8]) == "ftyp" || header[0] == 0xff && header[1]&0xf0 == 0xf0
	}
	if isSpACAudioFormat(format) {
		valid = string(header[:4]) == spacMagic
	}
	if !valid {
		return fmt.Errorf("the decoded file does not match format %s", format.String())
	}
	return nil
}

func normalizeAudio(path string, format metadatapb.AudioFile_Format) error {
	if isSpACAudioFormat(format) {
		return convertSpACToM4A(path)
	}
	switch format {
	case metadatapb.AudioFile_OGG_VORBIS_96, metadatapb.AudioFile_OGG_VORBIS_160, metadatapb.AudioFile_OGG_VORBIS_320, audioFormatOGGVorbis160000Unencrypted:
	default:
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	for offset := 0; offset+27 <= len(data); {
		if string(data[offset:offset+4]) != "OggS" {
			return fmt.Errorf("invalid OGG page at byte %d", offset)
		}
		segments := int(data[offset+26])
		headerSize := 27 + segments
		if offset+headerSize > len(data) {
			return fmt.Errorf("truncated OGG page")
		}
		payload := offset + headerSize
		if payload+7 <= len(data) && data[payload] == 1 && string(data[payload+1:payload+7]) == "vorbis" {
			if offset == 0 {
				return nil
			}
			return os.WriteFile(path, data[offset:], 0o644)
		}
		pageSize := headerSize
		for _, size := range data[offset+27 : offset+headerSize] {
			pageSize += int(size)
		}
		if pageSize <= 0 || offset+pageSize > len(data) {
			return fmt.Errorf("invalid OGG page size")
		}
		offset += pageSize
	}
	return fmt.Errorf("no Vorbis header found in OGG file")
}

func ptr[T any](value T) *T { return &value }

func parseArguments(args []string) (cliOptions, error) {
	configPath, explicitConfig, err := findConfigFlag(args)
	if err != nil {
		return cliOptions{}, err
	}
	options := cliOptions{
		outputDir:    ".",
		configPath:   configPath,
		onDuplicate:  "skip",
		audioQuality: "ogg320",
		searchLimit:  defaultSearchLimit,
	}
	cfg, foundConfig, err := loadUserConfig(configPath)
	if err != nil {
		return options, err
	}
	if foundConfig {
		applyUserConfig(&options, cfg)
	}
	if options.credentialPath == "" {
		options.credentialPath = resolveDefaultCredentialPath()
	}
	if options.wvdPath == "" {
		options.wvdPath = resolveDefaultWVDPath()
	}
	positionalOnly := false
	for i := 0; i < len(args); i++ {
		argument := args[i]
		if positionalOnly {
			if options.link != "" {
				return options, fmt.Errorf("only one Spotify link is allowed")
			}
			options.link = argument
			continue
		}
		if argument == "--" {
			positionalOnly = true
			continue
		}
		var value string
		switch {
		case argument == "-h" || argument == "--help":
			options.help = true
		case argument == "--select":
			options.selectFormat = true
		case argument == "--pick":
			options.pickSearch = true
		case argument == "--video":
			options.video = true
		case argument == "--video-only":
			options.video = true
			options.videoOnly = true
		case argument == "--lyrics":
			options.lyrics = true
		case argument == "--subtitles":
			options.subtitles = true
		case argument == "--verify":
			options.verify = true
		case argument == "--self-test":
			options.selfTest = true
		case argument == "--self-update" || argument == "--update":
			options.selfUpdate = true
		case argument == "--version":
			options.showVersion = true
		case argument == "--init-config":
			options.initConfig = true
		case argument == "--export-playlist":
			options.exportPlaylist = true
		case argument == "--config":
			if i+1 >= len(args) {
				return options, fmt.Errorf("--config requires a file path")
			}
			i++
			options.configPath = expandHomePath(args[i])
		case strings.HasPrefix(argument, "--config="):
			options.configPath = expandHomePath(strings.TrimPrefix(argument, "--config="))
		case argument == "--update-manifest":
			if i+1 >= len(args) {
				return options, fmt.Errorf("--update-manifest requires a URL")
			}
			i++
			options.updateManifest = args[i]
		case argument == "--debug-log":
			if i+1 >= len(args) {
				return options, fmt.Errorf("--debug-log requires a file path")
			}
			i++
			options.debugLog = args[i]
		case argument == "--limit" || argument == "--video-quality" || argument == "--search-limit":
			if i+1 >= len(args) {
				return options, fmt.Errorf("%s requires a value", argument)
			}
			i++
			value = args[i]
			number, err := strconv.Atoi(value)
			if err != nil || number <= 0 {
				return options, fmt.Errorf("%s expects a positive integer", argument)
			}
			switch argument {
			case "--limit":
				options.limit = number
			case "--video-quality":
				options.videoQuality = number
			case "--search-limit":
				if number > maxSearchLimit {
					number = maxSearchLimit
				}
				options.searchLimit = number
			}
		case argument == "--on-duplicate":
			if i+1 >= len(args) {
				return options, fmt.Errorf("--on-duplicate requires skip, replace, or new")
			}
			i++
			value = args[i]
			if value != "skip" && value != "replace" && value != "new" {
				return options, fmt.Errorf("--on-duplicate expects skip, replace, or new")
			}
			options.onDuplicate = value
		case argument == "--audio-quality":
			if i+1 >= len(args) {
				return options, fmt.Errorf("--audio-quality requires a value")
			}
			i++
			value = args[i]
			switch value {
			case "best", "flac", "ogg320", "ogg160", "aac":
				options.audioQuality = value
			default:
				return options, fmt.Errorf("unknown audio quality: %s", value)
			}
		case argument == "--output-template":
			if i+1 >= len(args) {
				return options, fmt.Errorf("--output-template requires a value")
			}
			i++
			options.outputTemplate = args[i]
		case argument == "-s" || argument == "--search":
			if i+1 >= len(args) {
				return options, fmt.Errorf("%s requires a search query", argument)
			}
			i++
			options.searchQuery = args[i]
		case strings.HasPrefix(argument, "-s="):
			options.searchQuery = strings.TrimPrefix(argument, "-s=")
		case strings.HasPrefix(argument, "--search="):
			options.searchQuery = strings.TrimPrefix(argument, "--search=")
		case argument == "-o" || argument == "--output" || argument == "-credentials" || argument == "--credentials" || argument == "--wvd":
			if i+1 >= len(args) {
				return options, fmt.Errorf("%s requires a value", argument)
			}
			i++
			value = args[i]
			if argument == "-o" || argument == "--output" {
				options.outputDir = value
			} else if argument == "--wvd" {
				options.wvdPath = value
			} else {
				options.credentialPath = value
			}
		case strings.HasPrefix(argument, "-o="):
			options.outputDir = strings.TrimPrefix(argument, "-o=")
		case strings.HasPrefix(argument, "--output="):
			options.outputDir = strings.TrimPrefix(argument, "--output=")
		case strings.HasPrefix(argument, "-credentials="):
			options.credentialPath = strings.TrimPrefix(argument, "-credentials=")
		case strings.HasPrefix(argument, "--credentials="):
			options.credentialPath = strings.TrimPrefix(argument, "--credentials=")
		case strings.HasPrefix(argument, "--wvd="):
			options.wvdPath = strings.TrimPrefix(argument, "--wvd=")
		case strings.HasPrefix(argument, "--update-manifest="):
			options.updateManifest = strings.TrimPrefix(argument, "--update-manifest=")
		case strings.HasPrefix(argument, "--debug-log="):
			options.debugLog = strings.TrimPrefix(argument, "--debug-log=")
		case strings.HasPrefix(argument, "-"):
			return options, fmt.Errorf("unknown argument: %s", argument)
		default:
			if options.link != "" {
				return options, fmt.Errorf("only one Spotify link is allowed")
			}
			options.link = argument
		}
	}
	if explicitConfig && !foundConfig && !options.initConfig {
		return options, fmt.Errorf("config file not found: %s", configPath)
	}
	if options.searchQuery == "" && options.link != "" && looksLikeSearchQuery(options.link) {
		if _, statErr := os.Stat(options.link); errors.Is(statErr, os.ErrNotExist) {
			options.searchQuery = options.link
			options.link = ""
		}
	}
	if options.exportPlaylist {
		kind, _ := splitSpotifyLink(options.link)
		if options.searchQuery != "" || kind != "playlist" {
			return options, fmt.Errorf("--export-playlist requires a Spotify playlist link")
		}
	}
	if options.selfTest && options.link == "" && options.searchQuery == "" {
		options.link = "https://open.spotify.com/track/5HNCy40Ni5BZJFw1TKzRsC"
	}
	if !options.help && !options.selfUpdate && !options.showVersion && !options.initConfig && options.link == "" && options.searchQuery == "" {
		return options, fmt.Errorf("Spotify link or search query is required")
	}
	if err := validateDebugLogPath(options); err != nil {
		return options, err
	}
	return options, nil
}

func printUsage(writer io.Writer) {
	fmt.Fprintln(writer, "Usage: spotirip-lossless [-o .] [-s \"Artist - Song\"] [--select] [--video] <Spotify-Link-Or-Query>")
	fmt.Fprintln(writer, "  -s, --search   Search Spotify and download the best matching track")
	fmt.Fprintln(writer, "  --pick         Interactively choose from top search results")
	fmt.Fprintln(writer, "  --search-limit Number of search results to fetch (1-10, default: 5)")
	fmt.Fprintln(writer, "  --select       Interactively select the audio format")
	fmt.Fprintln(writer, "  --video        Also download the available music video")
	fmt.Fprintln(writer, "  --video-only   Download only the music video")
	fmt.Fprintln(writer, "  --wvd          Widevine device file for --video")
	fmt.Fprintln(writer, "  -o, --output   Output directory (default: .)")
	fmt.Fprintln(writer, "  --credentials  Credential file path (default: ~/.local/share/spotirip-lossless/credentials.json)")
	fmt.Fprintln(writer, "  --config FILE  Config file path (default: ~/.config/spotirip-lossless/config.json)")
	fmt.Fprintln(writer, "  --init-config  Create a default config file and data directory")
	fmt.Fprintln(writer, "  --export-playlist  Export Spotify playlist metadata as JSON without downloading")
	fmt.Fprintln(writer, "  --limit        Maximum number of tracks")
	fmt.Fprintln(writer, "  --on-duplicate skip, replace, or new (default: skip)")
	fmt.Fprintln(writer, "  --audio-quality best, flac, ogg320, ogg160, or aac")
	fmt.Fprintln(writer, "  --video-quality Maximum height in pixels")
	fmt.Fprintln(writer, "  --output-template {artist}/{album}/{track} - {title}.{ext}")
	fmt.Fprintln(writer, "  --lyrics       Download lyrics from LRCLIB")
	fmt.Fprintln(writer, "  --subtitles    Download and embed available video subtitles")
	fmt.Fprintln(writer, "  --verify       Fully decode downloaded files for verification")
	fmt.Fprintln(writer, "  --debug-log FILE  Write sanitized HTTP diagnostics to FILE")
	fmt.Fprintln(writer, "  --self-test    Verify login, metadata, PlayPlay, and cipher")
	fmt.Fprintln(writer, "  --self-update  Update the program from an update manifest")
	fmt.Fprintln(writer, "  --update-manifest URL  Update manifest URL")
	fmt.Fprintln(writer, "  --version      Show the program version")
}

func main() {
	options, err := parseArguments(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		printUsage(os.Stderr)
		os.Exit(2)
	}
	if options.help {
		printUsage(os.Stdout)
		return
	}
	if options.showVersion {
		fmt.Println(currentVersion)
		return
	}
	if options.initConfig {
		created, err := initUserConfig(options.configPath)
		if err != nil {
			fmt.Fprintln(os.Stderr, "Error: init config:", err)
			os.Exit(1)
		}
		if created {
			fmt.Printf("Created config: %s\n", options.configPath)
		} else {
			fmt.Printf("Config already exists: %s\n", options.configPath)
		}
		if dataDir, err := userDataDir(); err == nil {
			fmt.Printf("Data directory: %s\n", dataDir)
		}
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if options.selfUpdate {
		if _, err := runSelfUpdate(ctx, options); err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			os.Exit(1)
		}
		return
	}
	if options.debugLog != "" {
		options.debug, err = openDebugLog(options.debugLog)
		if err != nil {
			fmt.Fprintln(os.Stderr, "Error: debug log:", err)
			os.Exit(1)
		}
		fmt.Printf("Debug log: %s\n", options.debugLog)
		protectedPaths := []string{options.debugLog, options.credentialPath, options.wvdPath, options.outputDir}
		if kind, _ := splitSpotifyLink(options.link); kind == "" {
			protectedPaths = append(protectedPaths, options.link)
		}
		options.debug.ProtectPaths(protectedPaths...)
		options.debug.Printf("debug_start version=%s go=%s platform=%s/%s pid=%d", currentVersion, runtime.Version(), runtime.GOOS, runtime.GOARCH, os.Getpid())
	}
	if err := run(ctx, options); err != nil {
		options.debug.Printf("command_failed error=%q", err)
		ui.ErrorLine("Error: %v", err)
		if closeErr := options.debug.Close(); closeErr != nil {
			ui.ErrorLine("Error: close debug log: %v", closeErr)
		}
		os.Exit(1)
	}
	options.debug.Printf("command_completed")
	if err := options.debug.Close(); err != nil {
		fmt.Fprintln(os.Stderr, "Error: close debug log:", err)
		os.Exit(1)
	}
}
