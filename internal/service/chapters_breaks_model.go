package service

import (
	"errors"
	"fmt"
	"time"
)

// BreaksRequest asks [Chapters.DetectBreaks] for the pauses in part of a
// book. Times are on the book's timeline.
type BreaksRequest struct {
	ItemID string
	// From and To bound the part to scan; a zero To means the end of the
	// book. They are not used when Around is set.
	From, To time.Duration
	// Around, when set, scans Radius on each side of each of these times
	// instead of From to To.
	Around []time.Duration
	Radius time.Duration
	// MinPause is the shortest pause reported, and NoiseDB the level in dB
	// at or below which the audio counts as silence.
	MinPause time.Duration
	NoiseDB  float64
	// Count is the number of chapters the book should have; with it, the
	// result suggests that many chapter starts. Zero suggests none.
	Count int
	// Progress, when set, is told after each part of a file is scanned how
	// much audio has been scanned so far, and how much there is to scan. It
	// is called once at a time.
	Progress func(scanned, total time.Duration)
}

// Span is a stretch of a book's timeline.
type Span struct {
	From, To time.Duration
}

// Length returns how long the span is.
func (s Span) Length() time.Duration {
	return s.To - s.From
}

// PauseEdge says whether a pause sits at the edge of an audio file, where it
// may only be where the files were cut.
type PauseEdge string

// The edges a pause can have. EdgeNone is a pause inside a file.
const (
	EdgeNone         PauseEdge = ""
	EdgeFileStart    PauseEdge = "file start"
	EdgeFileEnd      PauseEdge = "file end"
	EdgeBetweenFiles PauseEdge = "between files"
)

// Pause is a stretch of silence on a book's timeline. File and FileName are
// the index and file name of the audio file it starts in, as [AudioFile] has
// them.
type Pause struct {
	Start    time.Duration
	End      time.Duration
	File     int
	FileName string
	Edge     PauseEdge
}

// Length returns how long the pause is.
func (p Pause) Length() time.Duration {
	return p.End - p.Start
}

// Candidate is a likely chapter start: a long pause, and the pauses nearly
// as long within [clusterGap] of it, such as the two around a spoken chapter
// heading. Start is where the chapter would start, on the heading; Score is
// the longest pause; Pauses is how many pauses it has; Edge is the longest
// pause's.
type Candidate struct {
	Start  time.Duration
	Score  time.Duration
	Pauses int
	Edge   PauseEdge
}

// ChapterBreaks is what [Chapters.DetectBreaks] found: the parts of the book
// it scanned, merged and in order, every pause in them, longest first, and
// the candidates they make, strongest first.
//
// With a Count, a scan of the whole book has Suggested, the suggested
// chapter starts in order; a scan of part of it, from From to To, has
// ExpectedInScan, how many chapter starts the part should hold. Note says
// more about either. Next is the part to scan after this one, when the
// request gave From and To and the scan ended before the book did.
// StoppedEarly says the time box cut the scan short: Scanned then ends where
// it stopped, and Next carries on from there.
type ChapterBreaks struct {
	ID             string
	Title          string
	Duration       time.Duration
	Scanned        []Span
	Next           *Span
	StoppedEarly   bool
	MinPause       time.Duration
	NoiseDB        float64
	Pauses         []Pause
	Candidates     []Candidate
	Suggested      []time.Duration
	ExpectedInScan *float64
	Note           string
}

// Defaults and limits of [Chapters.DetectBreaks].
const (
	DefaultBreakRadius = 180 * time.Second
	DefaultMinPause    = 1500 * time.Millisecond
	DefaultNoiseDB     = -35.0
	// MaxScan is the most audio one call scans, after its parts are merged
	// and clipped to the book. An hour took 18 to 57 seconds to read from a
	// remote server, too close to the minute a client may wait.
	MaxScan = 30 * time.Minute
	// MaxAround is the most times a call can scan around.
	MaxAround = 60
	// NextOverlap is how far the next part starts before the end of the
	// part just scanned, so the pauses around a chapter heading at the seam
	// are found together.
	NextOverlap = 30 * time.Second
	// ScanBudget is the time box of a scan from From to To: once this long
	// has passed since its first ffmpeg run started, it starts no more, and
	// returns what it read, so a call ends inside the minute an app may wait.
	ScanBudget = 25 * time.Second
)

// The notes on suggested and expected chapter starts.
const (
	noteFewPauses = "found fewer pauses than chapters: try a lower minPause or a higher noiseDb"
	// noteExpected takes the number of chapter starts expected in the part.
	noteExpected = "count is for the whole book: about %s chapter starts are expected in this part; pick them from candidates"
	// noteStopped takes the time box, as "25 seconds", and where the scan
	// stopped.
	noteStopped = "stopped after %s at %s to stay inside the app's time limit: continue with next"
)

// Errors returned by [Chapters.DetectBreaks]. Match them with [errors.Is].
var (
	// ErrNoFFmpeg is the whole text to show when ffmpeg can't be found.
	//nolint:staticcheck // ST1005: the user reads it as it is, a sentence with its full stop.
	ErrNoFFmpeg = errors.New("detect_chapter_breaks needs ffmpeg, which wasn't found: install it " +
		"(macOS: brew install ffmpeg; Debian or Ubuntu: sudo apt install ffmpeg), " +
		"or set AUDIOBOOKSHELF_MCP_FFMPEG to its path, then restart the app.")
	ErrNothingToScan = errors.New("nothing to scan")
)

// ScanLimitError is the error for a call that asks to scan more than
// [MaxScan] of audio. Its text is the whole message to show.
type ScanLimitError struct {
	Asked time.Duration
}

func (e *ScanLimitError) Error() string {
	return fmt.Sprintf("scan at most 30 minutes of audio per call (this call asks for %s): "+
		"call again with from and to for the next part, or pass around with predicted chapter starts", clockUp(e.Asked))
}

// clockUp renders a duration as h:mm:ss, rounded up to whole seconds, so a
// length just over a limit never reads as the limit itself.
func clockUp(d time.Duration) string {
	s := int64((d + time.Second - 1) / time.Second)
	return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
}
