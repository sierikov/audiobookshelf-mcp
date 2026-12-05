package tools

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/sierikov/audiobookshelf-mcp/internal/abs/abstest"
)

type ChaptersWiringSuite struct {
	wiringSuite
}

func TestChaptersSuite(t *testing.T) {
	suite.Run(t, new(ChaptersWiringSuite))
}

func (s *ChaptersWiringSuite) TestSetChapters_FullStack() {
	s.routes["/api/items/item-1"] = abstest.BookWithChapters("item-1", "Dune", "Frank Herbert", "", 3600,
		[]any{abstest.Chapter(0, 0, 3600, "Chapter 1")},
		[]any{abstest.Track(1, "m001.mp3", 0, 3600)},
	)
	s.routes["/api/items/item-1/chapters"] = map[string]any{"success": true, "updated": true}
	s.StartServer()

	result := s.callTool(s.tool("set_chapters"), map[string]any{
		"itemId": "item-1",
		"chapters": []any{
			map[string]any{"start": 0.0, "title": "Opening"},
			map[string]any{"start": 600.0, "title": "One"},
		},
	})

	s.Require().False(result.IsError, resultText(result))
	s.JSONEq(`{"chapters":[
		{"id":0,"start":0,"end":600,"title":"Opening"},
		{"id":1,"start":600,"end":3600,"title":"One"}
	]}`, string(s.srv.LastBody()))

	var out changeOutput
	s.resultJSON(result, &out)
	s.True(out.Updated)
	s.Require().Len(out.Previous, 1)
	s.Equal("Chapter 1", out.Previous[0].Title)
	s.Len(out.Chapters, 2)
}

// ffmpegOrSkip returns the path of ffmpeg, or skips the test when it isn't
// installed: on CI, where the workflow installs it, it fails the test
// instead. It looks where the server does.
func ffmpegOrSkip(t *testing.T) string {
	t.Helper()
	candidates := []string{os.Getenv("AUDIOBOOKSHELF_MCP_FFMPEG")}
	if path, err := exec.LookPath("ffmpeg"); err == nil {
		candidates = append(candidates, path)
	}
	candidates = append(candidates, "/opt/homebrew/bin/ffmpeg", "/usr/local/bin/ffmpeg", "/usr/bin/ffmpeg")
	for _, path := range candidates {
		if info, err := os.Stat(path); path != "" && err == nil && info.Mode().IsRegular() { //nolint:gosec // G703: a test looking for ffmpeg where the server does
			return path
		}
	}
	if os.Getenv("CI") != "" {
		t.Fatal("ffmpeg is not installed, and CI installs it for these tests")
	}
	t.Skip("ffmpeg is not installed")
	return ""
}

// piece is a stretch of a made MP3: a 440 Hz tone, or digital silence.
type piece struct {
	tone    bool
	seconds float64
}

// makeMP3 makes an MP3 of the pieces, one after another, with ffmpeg's lavfi.
func makeMP3(t *testing.T, ffmpeg string, pieces ...piece) []byte {
	t.Helper()
	out := filepath.Join(t.TempDir(), "made.mp3")
	args := make([]string, 0, 4*len(pieces)+12)
	args = append(args, "-hide_banner", "-loglevel", "error", "-nostdin", "-y")
	var inputs strings.Builder
	for i, p := range pieces {
		source := fmt.Sprintf("aevalsrc=0:d=%g:s=44100", p.seconds)
		if p.tone {
			source = fmt.Sprintf("sine=f=440:d=%g:r=44100", p.seconds)
		}
		args = append(args, "-f", "lavfi", "-i", source)
		fmt.Fprintf(&inputs, "[%d]", i)
	}
	args = append(args, "-filter_complex", fmt.Sprintf("%sconcat=n=%d:v=0:a=1", inputs.String(), len(pieces)),
		"-c:a", "libmp3lame", "-b:a", "64k", out)
	cmd := exec.CommandContext(t.Context(), ffmpeg, args...) //nolint:gosec // G204: the ffmpeg the test found, with arguments built here
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, string(output))
	data, err := os.ReadFile(out) //nolint:gosec // G304: path is under t.TempDir()
	require.NoError(t, err)
	return data
}

// breaksResult is the part of a detect_chapter_breaks result these tests read.
type breaksResult struct {
	Scanned []scannedOutput `json:"scanned"`
	Pauses  []pauseOutput   `json:"pauses"`
}

func (s *ChaptersWiringSuite) TestDetectChapterBreaks_RealFFmpegFindsThePause() {
	ffmpeg := ffmpegOrSkip(s.T())
	s.routes["/api/items/item-1"] = abstest.BookWithChapters("item-1", "Tones", "Test", "", 43, nil,
		[]any{abstest.AudioTrack(1, "tones.mp3", 0, 43, "/api/items/item-1/file/101")},
	)
	s.routes["/api/items/item-1/file/101"] = abstest.File{Name: "tones.mp3",
		Data: makeMP3(s.T(), ffmpeg, piece{true, 20}, piece{false, 3}, piece{true, 20})}
	s.StartServer()

	for name, args := range map[string]map[string]any{
		"the whole book": {"itemId": "item-1"},
		// The part starts 10 s into the file, so ffmpeg runs with -ss 10, and
		// counts its times from there: the pause is still at 20 s in the book.
		"around the pause": {"itemId": "item-1", "around": []any{20.0}, "radius": 10.0},
	} {
		s.Run(name, func() {
			result := s.callTool(s.tool("detect_chapter_breaks"), args)

			s.Require().False(result.IsError, resultText(result))
			var out breaksResult
			s.resultJSON(result, &out)
			s.Require().Len(out.Pauses, 1, resultText(result))
			p := out.Pauses[0]
			s.InDelta(20, p.Start, 0.3)
			s.InDelta(3, p.Length, 0.3)
			s.Equal(1, p.File)
			s.Equal("tones.mp3", p.FileName)
			s.Empty(p.Edge)
		})
	}
}

func (s *ChaptersWiringSuite) TestDetectChapterBreaks_RealFFmpegFindsAPauseSplitIntoHalvesShorterThanMinPause() {
	ffmpeg := ffmpegOrSkip(s.T())
	s.routes["/api/items/item-1"] = abstest.BookWithChapters("item-1", "Tones", "Test", "", 42, nil, []any{
		abstest.AudioTrack(1, "part1.mp3", 0, 21, "/api/items/item-1/file/101"),
		abstest.AudioTrack(2, "part2.mp3", 21, 21, "/api/items/item-1/file/102"),
	})
	s.routes["/api/items/item-1/file/101"] = abstest.File{Name: "part1.mp3", Data: makeMP3(s.T(), ffmpeg, piece{true, 20}, piece{false, 1})}
	s.routes["/api/items/item-1/file/102"] = abstest.File{Name: "part2.mp3", Data: makeMP3(s.T(), ffmpeg, piece{false, 1}, piece{true, 20})}
	s.StartServer()

	result := s.callTool(s.tool("detect_chapter_breaks"), map[string]any{"itemId": "item-1", "minPause": 1.5})

	s.Require().False(result.IsError, resultText(result))
	var out breaksResult
	s.resultJSON(result, &out)
	s.Require().Len(out.Pauses, 1, resultText(result))
	p := out.Pauses[0]
	s.InDelta(20, p.Start, 0.3)
	s.InDelta(2, p.Length, 0.3)
	s.Equal("between files", p.Edge)
}

func (s *ChaptersWiringSuite) TestDetectChapterBreaks_RealFFmpegJoinsAPauseBetweenFiles() {
	ffmpeg := ffmpegOrSkip(s.T())
	s.routes["/api/items/item-1"] = abstest.BookWithChapters("item-1", "Tones", "Test", "", 44, nil, []any{
		abstest.AudioTrack(1, "part1.mp3", 0, 22, "/api/items/item-1/file/101"),
		abstest.AudioTrack(2, "part2.mp3", 22, 22, "/api/items/item-1/file/102"),
	})
	s.routes["/api/items/item-1/file/101"] = abstest.File{Name: "part1.mp3", Data: makeMP3(s.T(), ffmpeg, piece{true, 20}, piece{false, 2})}
	s.routes["/api/items/item-1/file/102"] = abstest.File{Name: "part2.mp3", Data: makeMP3(s.T(), ffmpeg, piece{false, 2}, piece{true, 20})}
	s.StartServer()

	result := s.callTool(s.tool("detect_chapter_breaks"), map[string]any{"itemId": "item-1", "count": 2.0})

	s.Require().False(result.IsError, resultText(result))
	var out breaksResult
	s.resultJSON(result, &out)
	s.Require().Len(out.Pauses, 1, resultText(result))
	p := out.Pauses[0]
	s.InDelta(20, p.Start, 0.3)
	s.InDelta(24, p.End, 0.3)
	s.InDelta(4, p.Length, 0.3)
	s.Equal(1, p.File)
	s.Equal("between files", p.Edge)
}
