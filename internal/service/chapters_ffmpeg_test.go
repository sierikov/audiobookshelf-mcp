package service

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFindFFmpeg_LooksInOrder(t *testing.T) {
	notFound := func(string) (string, error) { return "", exec.ErrNotFound }
	onPath := func(string) (string, error) { return "/path/ffmpeg", nil }
	env := func(v string) func(string) string {
		return func(name string) string {
			if name == "AUDIOBOOKSHELF_MCP_FFMPEG" {
				return v
			}
			return ""
		}
	}
	only := func(paths ...string) func(string) bool {
		return func(p string) bool {
			for _, ok := range paths {
				if p == ok {
					return true
				}
			}
			return false
		}
	}
	tests := []struct {
		name     string
		getenv   func(string) string
		lookPath func(string) (string, error)
		exists   func(string) bool
		want     string
	}{
		{"the variable first", env("/custom/ffmpeg"), onPath, only("/custom/ffmpeg", "/opt/homebrew/bin/ffmpeg"), "/custom/ffmpeg"},
		{"a variable naming nothing is passed over", env("/missing/ffmpeg"), onPath, only(), "/path/ffmpeg"},
		{"then the PATH", env(""), onPath, only("/opt/homebrew/bin/ffmpeg"), "/path/ffmpeg"},
		{"then Homebrew on Apple silicon", env(""), notFound, only("/opt/homebrew/bin/ffmpeg", "/usr/bin/ffmpeg"), "/opt/homebrew/bin/ffmpeg"},
		{"then /usr/local/bin", env(""), notFound, only("/usr/local/bin/ffmpeg", "/usr/bin/ffmpeg"), "/usr/local/bin/ffmpeg"},
		{"then /usr/bin", env(""), notFound, only("/usr/bin/ffmpeg"), "/usr/bin/ffmpeg"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := findFFmpeg(tt.getenv, tt.lookPath, tt.exists)

			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestFindFFmpeg_MissingSaysHowToInstallIt(t *testing.T) {
	_, err := findFFmpeg(func(string) string { return "" },
		func(string) (string, error) { return "", exec.ErrNotFound },
		func(string) bool { return false })

	require.ErrorIs(t, err, ErrNoFFmpeg)
	assert.Equal(t, "detect_chapter_breaks needs ffmpeg, which wasn't found: install it "+
		"(macOS: brew install ffmpeg; Debian or Ubuntu: sudo apt install ffmpeg), "+
		"or set AUDIOBOOKSHELF_MCP_FFMPEG to its path, then restart the app.", err.Error())
}

func TestFFmpegArgs(t *testing.T) {
	args := ffmpegArgs("http://127.0.0.1:5000/0123456789abcdef0123456789abcdef/3", 90500*time.Millisecond, 4*time.Minute, -35)

	assert.Equal(t, []string{
		"-hide_banner", "-nostats", "-nostdin",
		"-rw_timeout", "30000000", // 30 s, for a stalled server
		"-ss", "90.500", "-t", "240.000",
		"-i", "http://127.0.0.1:5000/0123456789abcdef0123456789abcdef/3",
		"-vn", "-af", "silencedetect=noise=-35dB:d=0.300", "-f", "null", "-",
	}, args)
}

func TestFFmpegEnviron_DropsProxiesAndKeepsLoopbackDirect(t *testing.T) {
	got := ffmpegEnviron([]string{
		"HOME=/home/u", "http_proxy=http://proxy:3128", "HTTP_PROXY=http://proxy:3128",
		"https_proxy=http://proxy:3128", "HTTPS_PROXY=http://proxy:3128", "Http_Proxy=http://proxy:3128",
		"all_proxy=socks5://proxy:1080", "ALL_PROXY=socks5://proxy:1080", "NO_PROXY=corp.example",
		"no_proxy=corp.example", "PATH=/usr/bin", "MY_HTTP_PROXY_NOTE=kept", "EMPTY=",
	})

	assert.Equal(t, []string{"HOME=/home/u", "PATH=/usr/bin", "MY_HTTP_PROXY_NOTE=kept", "EMPTY=", "no_proxy=127.0.0.1,localhost"}, got)
}

// parseLog writes text to a silenceLog in two pieces, as a pipe may, and
// finishes it for a segment of length.
func parseLog(text string, length time.Duration) ([]silence, error) {
	var l silenceLog
	half := len(text) / 2
	_, _ = l.Write([]byte(text[:half]))
	_, _ = l.Write([]byte(text[half:]))
	return l.finish(length)
}

func TestSilenceLog_ReadsSilencedetect(t *testing.T) {
	stderr := "Input #0, mp3, from 'http://127.0.0.1:5000/abc/1':\n" +
		"  Duration: 00:04:07.18, start: 0.025057, bitrate: 128 kb/s\n" +
		"[Parsed_silencedetect_0 @ 0x7bfcc64900] silence_start: 19.999955\n" +
		"[Parsed_silencedetect_0 @ 0x7bfcc64900] silence_end: 23.000068 | silence_duration: 3.000113\r\n" +
		"some other line: with a colon\n" +
		"[Parsed_silencedetect_0 @ 0x7bfcc64900] silence_start: 100.5\n" +
		"[Parsed_silencedetect_0 @ 0x7bfcc64900] silence_end: 102 | silence_duration: 1.5\n" +
		"size=N/A time=00:04:07.15 bitrate=N/A speed= 512x"

	got, err := parseLog(stderr, 4*time.Minute)

	require.NoError(t, err)
	assert.Equal(t, []silence{
		{start: 19999955 * time.Microsecond, end: 23000068 * time.Microsecond},
		{start: 100500 * time.Millisecond, end: 102 * time.Second},
	}, got)
}

func TestSilenceLog_ClosesAnOpenSilenceAtTheSegmentEnd(t *testing.T) {
	got, err := parseLog("[silencedetect @ 0x1] silence_start: 14.999955\n", 17*time.Second)

	require.NoError(t, err)
	assert.Equal(t, []silence{{start: 14999955 * time.Microsecond, end: 17 * time.Second}}, got)
}

func TestSilenceLog_ClampsToTheSegment(t *testing.T) {
	got, err := parseLog("[silencedetect @ 0x1] silence_start: -0.02\n"+
		"[silencedetect @ 0x1] silence_end: 2 | silence_duration: 2.02\n"+
		"[silencedetect @ 0x1] silence_start: 9.5\n"+
		"[silencedetect @ 0x1] silence_end: 10.04 | silence_duration: 0.54\n", 10*time.Second)

	require.NoError(t, err)
	assert.Equal(t, []silence{{start: 0, end: 2 * time.Second}, {start: 9500 * time.Millisecond, end: 10 * time.Second}}, got)
}

func TestSilenceLog_ReadsOnlySilencedetectsOwnLines(t *testing.T) {
	got, err := parseLog("Input #0, mp3, from 'the audio':\n"+
		"  Metadata:\n"+
		"    comment         : silence_start: 12\n"+
		"    lyrics          : silence_end: 14 | silence_duration: 2\n"+
		"    title           : silence_start: soon\n"+
		"[Parsed_silencedetect_0 @ 0x7bfcc64900] silence_start: 30\n"+
		"[Parsed_silencedetect_0 @ 0x7bfcc64900] silence_end: 31.5 | silence_duration: 1.5\n", time.Minute)

	require.NoError(t, err, "a tag's text is not silencedetect's")
	assert.Equal(t, []silence{{start: 30 * time.Second, end: 31500 * time.Millisecond}}, got)
}

func TestSilenceLog_GarbageIsIgnoredButABadSilenceLineIsAnError(t *testing.T) {
	got, err := parseLog("garbage\n\n\x00\x01 more garbage\n[mp3 @ 0x1] Estimating duration from bitrate\n", time.Minute)
	require.NoError(t, err)
	assert.Empty(t, got)

	for _, line := range []string{
		"[silencedetect @ 0x1] silence_start: soon",
		"[silencedetect @ 0x1] silence_end: 3 | silence_duration: 3", // no start before it
		"[silencedetect @ 0x1] silence_start: 1\n[silencedetect @ 0x1] silence_end: later | silence_duration: 2",
	} {
		_, err := parseLog(line+"\nsize=N/A time=00:01:00.00\n", time.Minute)

		require.Error(t, err, line)
		assert.Contains(t, err.Error(), "could not read ffmpeg's output: [silencedetect @ 0x1] silence_", line)
	}
}

func TestSilenceLog_KeepsALongLineShort(t *testing.T) {
	var l silenceLog
	_, _ = l.Write([]byte(strings.Repeat("x", 100_000)))
	_, _ = l.Write([]byte(strings.Repeat("y", 100_000) + "\n"))

	assert.Len(t, l.last, maxLogLine)
	assert.Empty(t, l.line)
}

func TestCleanLine_RemovesURLsAndCuts(t *testing.T) {
	assert.Equal(t, "the audio: Server returned 404 Not Found",
		cleanLine("http://127.0.0.1:5000/0123456789abcdef0123456789abcdef/3: Server returned 404 Not Found"))
	assert.Equal(t, "Error opening input file the audio.",
		cleanLine("Error opening input file http://127.0.0.1:5000/abc/3."))
	assert.Equal(t, "Input #0, mp3, from 'the audio':", cleanLine("Input #0, mp3, from 'https://abs.example.com/x?token=t':"))

	long := cleanLine(strings.Repeat("é", 400))
	assert.Equal(t, strings.Repeat("é", 300)+"…", long)
}

func TestRunCommand_EndingTheContextKillsTheProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sleep")
	}
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep command")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()

	err = runCommand(ctx, sleep, []string{"30"}, &silenceLog{})

	require.Error(t, err)
	assert.Less(t, time.Since(start), 10*time.Second, "the process was killed, not waited for")
	var exitErr *exec.ExitError
	assert.True(t, errors.As(err, &exitErr) || errors.Is(err, context.DeadlineExceeded), "got %v", err)
}
