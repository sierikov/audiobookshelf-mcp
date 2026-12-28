package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// ffmpegEnv names the variable that gives ffmpeg's path.
const ffmpegEnv = "AUDIOBOOKSHELF_MCP_FFMPEG"

// ffmpegFallbacks are where ffmpeg is looked for when it is not on the PATH:
// apps such as Claude Desktop start servers with a short one.
var ffmpegFallbacks = []string{"/opt/homebrew/bin/ffmpeg", "/usr/local/bin/ffmpeg", "/usr/bin/ffmpeg"}

// findFFmpeg returns the path of ffmpeg: the one getenv's [ffmpegEnv] names,
// then the one lookPath finds on the PATH, then the first of
// [ffmpegFallbacks]. Each must be a file that isExecutable says can be run.
// Without one it is [ErrNoFFmpeg].
func findFFmpeg(getenv func(string) string, lookPath func(string) (string, error), isExecutable func(string) bool) (string, error) {
	if path := getenv(ffmpegEnv); path != "" && isExecutable(path) {
		return path, nil
	}
	if path, err := lookPath("ffmpeg"); err == nil {
		return path, nil
	}
	for _, path := range ffmpegFallbacks {
		if isExecutable(path) {
			return path, nil
		}
	}
	return "", ErrNoFFmpeg
}

// systemFFmpeg finds ffmpeg on this machine.
func systemFFmpeg() (string, error) {
	return findFFmpeg(os.Getenv, exec.LookPath, isExecutable)
}

// isExecutable reports whether path is a regular file that someone may run.
// Windows has no permission bits to say so: there [exec.LookPath] does,
// trying the extensions of PATHEXT.
func isExecutable(path string) bool {
	if runtime.GOOS == "windows" {
		_, err := exec.LookPath(path)
		return err == nil
	}
	info, err := os.Stat(filepath.Clean(path))
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

// minSilence is the shortest silence silencedetect reports. It is shorter
// than any minPause, so that the two halves of a pause that a file cut splits
// are both found and can be joined; the joined pauses are then held to
// minPause.
const minSilence = 300 * time.Millisecond

// readTimeout is how long ffmpeg waits on a stalled read before it gives up,
// in microseconds, as its -rw_timeout takes it.
const readTimeout = "30000000"

// ffmpegArgs returns the arguments that run silencedetect on length of the
// audio at input, starting offset into it, for silences of at least
// [minSilence]. input is the loopback proxy's address, which holds no token:
// the command line is visible to every process on the machine. A read that
// stalls for [readTimeout] fails the run.
func ffmpegArgs(input string, offset, length time.Duration, noiseDB float64) []string {
	filter := "silencedetect=noise=" + strconv.FormatFloat(noiseDB, 'f', -1, 64) + "dB:d=" + ffmpegSeconds(minSilence)
	return []string{
		"-hide_banner", "-nostats", "-nostdin",
		"-rw_timeout", readTimeout, "-ss", ffmpegSeconds(offset), "-t", ffmpegSeconds(length), "-i", input,
		"-vn", "-af", filter, "-f", "null", "-",
	}
}

// proxyVariables are the environment variables that send ffmpeg's HTTP
// through a proxy, and no_proxy, which ffmpegEnviron sets itself. ffmpeg
// uses a proxy even for the loopback address, which would hand the proxy the
// address with its secret, so ffmpeg runs without them.
var proxyVariables = []string{"http_proxy", "https_proxy", "all_proxy", "no_proxy"}

// ffmpegEnviron returns environ, as [os.Environ] gives it, without the proxy
// variables in any case, and with no_proxy set to the loopback addresses.
func ffmpegEnviron(environ []string) []string {
	out := make([]string, 0, len(environ)+1)
	for _, v := range environ {
		name, _, _ := strings.Cut(v, "=")
		if !slices.Contains(proxyVariables, strings.ToLower(name)) {
			out = append(out, v)
		}
	}
	return append(out, "no_proxy=127.0.0.1,localhost")
}

// ffmpegSeconds renders a duration as seconds for ffmpeg, to the millisecond.
func ffmpegSeconds(d time.Duration) string {
	return strconv.FormatFloat(d.Seconds(), 'f', 3, 64)
}

// ffmpegWaitDelay bounds the wait for ffmpeg's standard error to close once
// it has exited or been killed.
const ffmpegWaitDelay = 5 * time.Second

// runCommand runs the program at path with args, writing its standard error
// to stderr. Ending ctx kills it.
func runCommand(ctx context.Context, path string, args []string, stderr io.Writer) error {
	cmd := exec.CommandContext(ctx, path, args...) //nolint:gosec // G204: path is ffmpeg as findFFmpeg found it, and args come from ffmpegArgs
	cmd.Env = ffmpegEnviron(os.Environ())
	cmd.Stderr = stderr
	cmd.WaitDelay = ffmpegWaitDelay
	return cmd.Run()
}

// silence is a pause silencedetect found, from the start of what it read.
type silence struct {
	start, end time.Duration
}

const (
	// maxLogLine is how much of one line of ffmpeg's standard error is kept.
	maxLogLine = 4 << 10
	// maxErrorLine is how many characters of an ffmpeg line an error keeps.
	maxErrorLine = 300
)

// silenceLog reads ffmpeg's standard error as it is written, line by line,
// keeping the silences silencedetect reports and the last line, for errors.
// Its memory is bounded however much ffmpeg writes.
type silenceLog struct {
	line     []byte
	last     string
	open     *time.Duration
	silences []silence
	// bad is the first silencedetect line that could not be read.
	bad string
}

// Write implements [io.Writer]. ffmpeg ends lines with \n, and progress
// lines with \r.
func (l *silenceLog) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		i := bytes.IndexAny(p, "\r\n")
		if i < 0 {
			l.keep(p)
			break
		}
		l.keep(p[:i])
		l.endLine()
		p = p[i+1:]
	}
	return n, nil
}

// keep adds b to the line being read, up to maxLogLine bytes.
func (l *silenceLog) keep(b []byte) {
	if room := maxLogLine - len(l.line); room > 0 {
		l.line = append(l.line, b[:min(len(b), room)]...)
	}
}

// endLine reads the line that just ended.
func (l *silenceLog) endLine() {
	text := strings.TrimSpace(string(l.line))
	l.line = l.line[:0]
	if text == "" {
		return
	}
	l.last = text
	if l.bad != "" || !silencedetectLine.MatchString(text) {
		return // only silencedetect's own lines: a tag's text may hold anything
	}
	if _, value, ok := strings.Cut(text, "silence_start:"); ok {
		start, err := parseSeconds(value)
		if err != nil {
			l.bad = text
			return
		}
		l.open = &start
		return
	}
	if _, value, ok := strings.Cut(text, "silence_end:"); ok {
		value, _, _ = strings.Cut(value, "|")
		end, err := parseSeconds(value)
		if err != nil || l.open == nil {
			l.bad = text
			return
		}
		l.silences = append(l.silences, silence{start: *l.open, end: end})
		l.open = nil
	}
}

// silencedetectLine matches the start of a line silencedetect logs:
// "[silencedetect @ 0x…]", or "[Parsed_silencedetect_0 @ 0x…]" as ffmpeg
// names it in a filter graph.
var silencedetectLine = regexp.MustCompile(`^\[(?:Parsed_)?silencedetect(?:_\d+)? @ `)

// parseSeconds reads a number of seconds as ffmpeg prints it.
func parseSeconds(s string) (time.Duration, error) {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0, err
	}
	return exactSeconds(v), nil
}

// flush reads the last line when ffmpeg did not end it.
func (l *silenceLog) flush() {
	if len(l.line) > 0 {
		l.endLine()
	}
}

// finish ends the log of a run that read length of audio and returns its
// silences, each within 0 to length. A silence still open closes at length.
// A silencedetect line that could not be read is an error.
func (l *silenceLog) finish(length time.Duration) ([]silence, error) {
	l.flush()
	if l.bad != "" {
		return nil, fmt.Errorf("could not read ffmpeg's output: %s", cleanLine(l.bad))
	}
	if l.open != nil {
		l.silences = append(l.silences, silence{start: *l.open, end: length})
		l.open = nil
	}
	out := make([]silence, 0, len(l.silences))
	for _, s := range l.silences {
		s.start, s.end = min(max(s.start, 0), length), min(max(s.end, 0), length)
		if s.end > s.start {
			out = append(out, s)
		}
	}
	return out, nil
}

// addressPattern matches a URL, which ffmpeg names in many of its errors,
// without the punctuation that may follow it.
var addressPattern = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://\S*[^\s.,:;!?'")\]]`)

// cleanLine returns a line of ffmpeg's output fit for an error: any URL in
// it becomes "the audio", and it is cut to maxErrorLine characters.
func cleanLine(line string) string {
	line = addressPattern.ReplaceAllString(line, "the audio")
	if utf8.RuneCountInString(line) > maxErrorLine {
		line = string([]rune(line)[:maxErrorLine]) + "…"
	}
	return line
}
