package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	metadatapb "github.com/devgianlu/go-librespot/proto/spotify/metadata"
)

func vorbisIdentificationPacket() []byte {
	packet := append([]byte{1}, []byte("vorbis")...)
	packet = binary.LittleEndian.AppendUint32(packet, 0)
	packet = append(packet, 2)
	packet = binary.LittleEndian.AppendUint32(packet, 44100)
	packet = binary.LittleEndian.AppendUint32(packet, 0)
	packet = binary.LittleEndian.AppendUint32(packet, 160000)
	packet = binary.LittleEndian.AppendUint32(packet, 0)
	return append(packet, 0xb8, 1)
}

func vorbisCommentPacket(comments ...string) []byte {
	packet := append([]byte{3}, []byte("vorbis")...)
	vendor := "spotirip-test"
	packet = binary.LittleEndian.AppendUint32(packet, uint32(len(vendor)))
	packet = append(packet, vendor...)
	packet = binary.LittleEndian.AppendUint32(packet, uint32(len(comments)))
	for _, comment := range comments {
		packet = binary.LittleEndian.AppendUint32(packet, uint32(len(comment)))
		packet = append(packet, comment...)
	}
	return append(packet, 1)
}

func testOggStream() []byte {
	packets := [][]byte{
		vorbisIdentificationPacket(),
		vorbisCommentPacket("TITLE=Old Title", "ENCODER=test"),
		append([]byte{5}, []byte("vorbis")...),
		{0x00, 0x01, 0x02, 0x03},
	}
	var stream []byte
	sequence := uint32(0)
	for index, packet := range packets {
		pages := packetPages(0x1234, packet)
		for pageIndex, page := range pages {
			if index == 0 && pageIndex == 0 {
				page.flags |= 0x02
			}
			if index == len(packets)-1 && pageIndex == len(pages)-1 {
				page.flags |= 0x04
			}
			page.sequence = sequence
			sequence++
			stream = append(stream, encodeOggPage(page)...)
		}
	}
	return stream
}

func TestParseOggPagesIgnoresTrailingData(t *testing.T) {
	stream := testOggStream()
	clean, err := parseOggPages(stream)
	if err != nil {
		t.Fatal(err)
	}
	trailing := [][]byte{{0x00}, {0x01, 0x02}, bytes.Repeat([]byte{0x00}, 40), []byte("padding")}
	for _, extra := range trailing {
		pages, err := parseOggPages(append(append([]byte(nil), stream...), extra...))
		if err != nil {
			t.Fatalf("parseOggPages with %d trailing bytes: %v", len(extra), err)
		}
		if len(pages) != len(clean) {
			t.Fatalf("parseOggPages with %d trailing bytes returned %d pages, expected %d", len(extra), len(pages), len(clean))
		}
	}
}

func TestParseOggPagesRejectsIncompletePages(t *testing.T) {
	stream := testOggStream()
	if _, err := parseOggPages(append(append([]byte(nil), stream...), []byte("OggS")...)); err == nil {
		t.Fatal("expected an error for a truncated page header")
	}
	if _, err := parseOggPages(stream[:len(stream)-1]); err == nil {
		t.Fatal("expected an error for a truncated page payload")
	}
	if _, err := parseOggPages([]byte("not an ogg file")); err == nil {
		t.Fatal("expected an error for data without pages")
	}
}

func TestOggStreamComplete(t *testing.T) {
	pages, err := parseOggPages(testOggStream())
	if err != nil {
		t.Fatal(err)
	}
	if !oggStreamComplete(pages) {
		t.Fatal("oggStreamComplete reported an incomplete stream for a finished file")
	}
	pages[len(pages)-1].flags &^= 0x04
	if oggStreamComplete(pages) {
		t.Fatal("oggStreamComplete reported a complete stream without an end-of-stream page")
	}
	if oggStreamComplete(nil) {
		t.Fatal("oggStreamComplete reported a complete stream for no pages")
	}
}

func TestEmbedOggMetadataReplacesTagsAndDropsTrailingData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "track.ogg")
	if err := os.WriteFile(path, append(testOggStream(), []byte("TRAILINGDATA")...), 0o644); err != nil {
		t.Fatal(err)
	}
	track := &metadatapb.Track{
		Name:   ptr("New Title"),
		Number: ptr(int32(3)),
		Album:  &metadatapb.Album{Name: ptr("Album"), Artist: []*metadatapb.Artist{{Name: ptr("Album Artist")}}},
		Artist: []*metadatapb.Artist{{Name: ptr("Artist")}},
	}
	if err := embedOggMetadataWithLyrics(path, "", "[00:01.00] Hello\n", track, "https://open.spotify.com/track/0"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("TRAILINGDATA")) {
		t.Fatal("embedOggMetadata kept the trailing data")
	}
	pages, err := parseOggPages(data)
	if err != nil {
		t.Fatal(err)
	}
	if !oggStreamComplete(pages) {
		t.Fatal("embedOggMetadata dropped the end-of-stream page")
	}
	_, packet, err := findVorbisComment(pages)
	if err != nil {
		t.Fatal(err)
	}
	expected := []string{
		"TITLE=New Title", "ARTIST=Artist", "ALBUM=Album", "ALBUMARTIST=Album Artist",
		"TRACKNUMBER=3", "SPOTIFY_URL=https://open.spotify.com/track/0", "ENCODER=test",
		"LYRICS=[00:01.00] Hello\n",
	}
	for _, comment := range expected {
		if !bytes.Contains(packet, []byte(comment)) {
			t.Errorf("comment packet does not contain %q", comment)
		}
	}
	if bytes.Contains(packet, []byte("TITLE=Old Title")) {
		t.Error("comment packet kept the previous title")
	}
}
