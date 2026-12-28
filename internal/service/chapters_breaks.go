package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sierikov/audiobookshelf-mcp/internal/abs"
)

const (
	// maxFFmpegRuns is the most ffmpeg processes one call runs at a time.
	maxFFmpegRuns = 6
	// edgeTolerance is how near a pause must come to a file's start or end
	// to sit at it, and how near two pauses on either side of a boundary
	// must come to meet.
	edgeTolerance = 100 * time.Millisecond
	// suggestBefore is how long before the end of a pause a suggested
	// chapter starts, so the chapter opens on a moment of silence.
	suggestBefore = 500 * time.Millisecond
	// clusterGap is how near a pause must start to a longer one to belong
	// with it: a chapter often opens with a heading spoken between two long
	// pauses, which make one break.
	clusterGap = 20 * time.Second
	// bookOpening is the start of a book where no candidate is given: the
	// book's start is chapter 1 anyway.
	bookOpening = 10 * time.Second
)

var (
	// ErrNoContentURL is the error for a track Audiobookshelf gave no
	// address to read its audio from.
	ErrNoContentURL = errors.New("no contentUrl in Audiobookshelf's answer to read its audio from")
	errScanPanicked = errors.New("internal error while scanning the audio")
)

// audioPart is one of a book's audio files, on the book's timeline.
type audioPart struct {
	index      int
	name       string
	start, end time.Duration
	contentURL string
}

// segment is the part of one audio file that one ffmpeg run reads: length
// of it, from offset into it. file is the file's position in the book.
type segment struct {
	file           int
	offset, length time.Duration
}

// foundPause is a pause a scan found, with the positions of the files it
// starts and ends in, and whether it was joined across a boundary.
type foundPause struct {
	start, end  time.Duration
	first, last int
	between     bool
}

// DetectBreaks finds the pauses in part of a book's audio: from r.From to
// r.To, or r.Radius around each of r.Around. It reads the audio from
// Audiobookshelf through an [audioProxy], with ffmpeg's silencedetect, and
// writes nothing.
//
// Without ffmpeg it is [ErrNoFFmpeg], before anything is read. The parts
// asked for are clipped to the book and merged, and more than [MaxScan] of
// them is a [*ScanLimitError], before any audio is read. A part is split at
// the book's file boundaries and each file's share is one ffmpeg run, at
// most [maxFFmpegRuns] at a time. A pause that ends one file and one that
// starts the next, meeting within [edgeTolerance], are one pause, between
// files. A failed run or read fails the call, and ending ctx kills every run
// and closes the proxy.
//
// A scan from From to To is time-boxed: once [ScanBudget] has passed since
// its first run started, it starts no more runs, and returns the part read
// up to the first that didn't run, with StoppedEarly, a note, and Next from
// where it stopped. A scan around times is not.
func (s *Chapters) DetectBreaks(ctx context.Context, r BreaksRequest) (ChapterBreaks, error) {
	ffmpeg, err := s.findFFmpeg()
	if err != nil {
		return ChapterBreaks{}, err
	}
	b, err := s.book(ctx, r.ItemID)
	if err != nil {
		return ChapterBreaks{}, err
	}
	duration := exactSeconds(b.Duration)
	if len(b.Tracks) == 0 || duration <= 0 {
		return ChapterBreaks{}, fmt.Errorf("item %s: %w", r.ItemID, ErrNoAudio)
	}
	windows, err := planWindows(r, duration)
	if err != nil {
		return ChapterBreaks{}, err
	}
	files, err := audioParts(b.Tracks)
	if err != nil {
		return ChapterBreaks{}, err
	}
	budget := s.scanBudget
	if len(r.Around) > 0 {
		budget = 0 // around keeps its 30-minute cap, with no time box
	}
	res, err := s.scan(ctx, ffmpeg, files, windows, budget, r)
	if err != nil {
		return ChapterBreaks{}, err
	}
	pauses := slices.DeleteFunc(joinAcrossFiles(res.found, files), func(p Pause) bool { return p.Length() < r.MinPause })
	slices.SortStableFunc(pauses, func(a, b Pause) int {
		return cmp.Or(cmp.Compare(b.Length(), a.Length()), cmp.Compare(a.Start, b.Start))
	})
	out := ChapterBreaks{
		ID: r.ItemID, Title: b.Metadata.Title, Duration: duration,
		Scanned: res.scanned, Next: nextPart(r, res.end, duration), StoppedEarly: res.stopped,
		MinPause: r.MinPause, NoiseDB: r.NoiseDB, Pauses: pauses, Candidates: clusterPauses(pauses),
	}
	var notes []string
	if r.Count > 0 && len(r.Around) == 0 {
		notes = append(notes, out.countFor(r.Count))
	}
	if res.stopped {
		notes = append(notes, fmt.Sprintf(noteStopped, budgetText(budget), clock(res.end)))
	}
	out.Note = strings.Join(slices.DeleteFunc(notes, func(n string) bool { return n == "" }), "; ")
	return out, nil
}

// countFor sets what count chapters for the whole book say about this scan,
// and returns its note. A scan of the whole book has the suggested starts; a
// scan of part of it, how many starts to expect there.
func (b *ChapterBreaks) countFor(count int) string {
	if len(b.Scanned) == 1 && b.Scanned[0] == (Span{From: 0, To: b.Duration}) {
		var note string
		b.Suggested, note = suggestStarts(b.Candidates, count)
		return note
	}
	var scanned time.Duration
	for _, s := range b.Scanned {
		scanned += s.Length()
	}
	expected := math.Round(float64(count)*scanned.Seconds()/b.Duration.Seconds()*10) / 10
	b.ExpectedInScan = &expected
	return fmt.Sprintf(noteExpected, strconv.FormatFloat(expected, 'f', -1, 64))
}

// budgetText renders the time box as the note says it, such as "25 seconds".
func budgetText(d time.Duration) string {
	return strconv.FormatFloat(d.Seconds(), 'f', -1, 64) + " seconds"
}

// clock renders a time on a book's timeline as h:mm:ss, truncated to whole
// seconds.
func clock(d time.Duration) string {
	s := int64(d / time.Second)
	return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
}

// planWindows returns the parts of a book that ends at bookEnd to scan for
// r: r.From to r.To (r.To zero meaning bookEnd), or r.Radius on each side of
// each of r.Around. They are clipped to the book, merged where they overlap
// or touch, and in order. Nothing left to scan is [ErrNothingToScan], and
// more than [MaxScan] in all a [*ScanLimitError].
func planWindows(r BreaksRequest, bookEnd time.Duration) ([]Span, error) {
	asked := []Span{{From: r.From, To: cmp.Or(r.To, bookEnd)}}
	if len(r.Around) > 0 {
		asked = make([]Span, 0, len(r.Around))
		for _, t := range r.Around {
			asked = append(asked, Span{From: t - r.Radius, To: t + r.Radius})
		}
	} else if r.To != 0 && r.To <= r.From {
		return nil, fmt.Errorf("%w: to (%s) must be after from (%s)", ErrNothingToScan, secs(r.To), secs(r.From))
	}
	windows := clipAndMerge(asked, bookEnd)
	if len(windows) == 0 {
		return nil, fmt.Errorf("%w: the book ends at %s, before the part asked for", ErrNothingToScan, secs(bookEnd))
	}
	var total time.Duration
	for _, w := range windows {
		total += w.Length()
	}
	if total > MaxScan {
		return nil, &ScanLimitError{Asked: total}
	}
	return windows, nil
}

// nextPart returns the part to scan after a scan for r that ended at end, in
// a book that ends at bookEnd: up to [MaxScan] from [NextOverlap] before end.
// It is nil when r scanned around times, or when the scan reached the end of
// the book.
func nextPart(r BreaksRequest, end, bookEnd time.Duration) *Span {
	if len(r.Around) > 0 || end >= bookEnd {
		return nil
	}
	from := max(end-NextOverlap, 0)
	return &Span{From: from, To: min(from+MaxScan, bookEnd)}
}

// clipAndMerge clips spans to 0 to end, drops the empty ones, and merges
// those that overlap or touch, in order.
func clipAndMerge(spans []Span, end time.Duration) []Span {
	clipped := make([]Span, 0, len(spans))
	for _, s := range spans {
		s = Span{From: max(s.From, 0), To: min(s.To, end)}
		if s.To > s.From {
			clipped = append(clipped, s)
		}
	}
	slices.SortFunc(clipped, func(a, b Span) int { return cmp.Compare(a.From, b.From) })
	merged := make([]Span, 0, len(clipped))
	for _, s := range clipped {
		if n := len(merged); n > 0 && s.From <= merged[n-1].To {
			merged[n-1].To = max(merged[n-1].To, s.To)
			continue
		}
		merged = append(merged, s)
	}
	return merged
}

// audioParts places a book's tracks on its timeline. A track without a
// contentUrl can't be read, and is an [ErrNoContentURL] error.
func audioParts(tracks []abs.AudioTrack) ([]audioPart, error) {
	out := make([]audioPart, 0, len(tracks))
	for _, t := range tracks {
		if t.ContentURL == "" {
			return nil, fmt.Errorf("file %d (%s): %w", t.Index, t.Title, ErrNoContentURL)
		}
		start := exactSeconds(t.StartOffset)
		out = append(out, audioPart{
			index: t.Index, name: t.Title,
			start: start, end: start + exactSeconds(t.Duration),
			contentURL: t.ContentURL,
		})
	}
	return out, nil
}

// splitAtFiles splits windows at the boundaries of files, into one segment
// per file and window. A segment shorter than shortest, the shortest
// silence ffmpeg reports, can't hold one and is left out.
func splitAtFiles(windows []Span, files []audioPart, shortest time.Duration) []segment {
	var segs []segment
	for _, w := range windows {
		for i, f := range files {
			from, to := max(w.From, f.start), min(w.To, f.end)
			if to > from && to-from >= shortest {
				segs = append(segs, segment{file: i, offset: from - f.start, length: to - from})
			}
		}
	}
	return segs
}

// scanResult is what a scan read: the pauses it found and the parts of the
// book it covers, which end at end. stopped says the time box cut it short.
type scanResult struct {
	found   []foundPause
	scanned []Span
	end     time.Duration
	stopped bool
}

// scan splits windows at the files' boundaries and runs ffmpeg on each part
// through a proxy of its own, in time order. With a budget, it starts no
// part once budget has passed since the first started, and then covers only
// the parts before the first one that didn't run: the first window, from its
// start, as far as they reach. A failure to read from Audiobookshelf is the
// error, before ffmpeg's own, which it causes.
func (s *Chapters) scan(ctx context.Context, ffmpeg string, files []audioPart, windows []Span, budget time.Duration, r BreaksRequest) (scanResult, error) {
	urls := make([]string, len(files))
	for i, f := range files {
		urls[i] = f.contentURL
	}
	proxy, err := startAudioProxy(ctx, s.api, urls)
	if err != nil {
		return scanResult{}, fmt.Errorf("starting the audio proxy: %w", err)
	}
	defer proxy.close()

	segs := splitAtFiles(windows, files, minSilence)
	found := make([][]foundPause, len(segs))
	progress := newScanProgress(segs, r.Progress)
	finished, stopped, err := runInOrder(ctx, len(segs), maxFFmpegRuns, budget, func(ctx context.Context, i int) error {
		seg, file := segs[i], files[segs[i].file]
		silences, err := s.detectSilences(ctx, ffmpeg, proxy.url(seg.file+1), seg, r)
		if err != nil {
			return fmt.Errorf("ffmpeg failed on file %d (%s): %w", file.index, file.name, err)
		}
		at := file.start + seg.offset
		for _, sl := range silences {
			found[i] = append(found[i], foundPause{start: at + sl.start, end: at + sl.end, first: seg.file, last: seg.file})
		}
		progress.add(seg.length)
		return nil
	})
	if ctx.Err() != nil {
		return scanResult{}, ctx.Err()
	}
	if upstream := proxy.failure(); upstream != nil {
		return scanResult{}, fmt.Errorf("reading the audio from Audiobookshelf: %w", upstream)
	}
	if err != nil {
		return scanResult{}, err
	}
	res := scanResult{scanned: windows, end: windows[len(windows)-1].To, stopped: stopped}
	done := contiguousPrefix(finished)
	if stopped {
		res.end = windows[0].From
		if done > 0 {
			last := segs[done-1]
			res.end = files[last.file].start + last.offset + last.length
		}
		res.scanned = nil
		if res.end > windows[0].From {
			res.scanned = []Span{{From: windows[0].From, To: res.end}}
		}
	}
	res.found = slices.Concat(found[:done]...)
	return res, nil
}

// contiguousPrefix returns how many parts, from the first, finished without
// a gap. A part that finished after one that didn't is not counted.
func contiguousPrefix(finished []bool) int {
	for i, f := range finished {
		if !f {
			return i
		}
	}
	return len(finished)
}

// scanProgress adds up the audio scanned and reports it, one call at a time.
type scanProgress struct {
	report         func(scanned, total time.Duration)
	mu             sync.Mutex
	scanned, total time.Duration
}

// newScanProgress returns the progress of a scan of segs, reported to
// report, which may be nil.
func newScanProgress(segs []segment, report func(scanned, total time.Duration)) *scanProgress {
	p := &scanProgress{report: report}
	for _, seg := range segs {
		p.total += seg.length
	}
	return p
}

// add counts a scanned part of length d and reports the new total.
func (p *scanProgress) add(d time.Duration) {
	if p.report == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.scanned += d
	p.report(p.scanned, p.total)
}

// detectSilences runs silencedetect on one segment of the audio at input and
// returns the silences, from the segment's start: ffmpeg counts time from
// its -ss. A run that fails is an error with ffmpeg's last line, made fit by
// [cleanLine].
func (s *Chapters) detectSilences(ctx context.Context, ffmpeg, input string, seg segment, r BreaksRequest) ([]silence, error) {
	var stderr silenceLog
	err := s.runFFmpeg(ctx, ffmpeg, ffmpegArgs(input, seg.offset, seg.length, r.NoiseDB), &stderr)
	stderr.flush()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New(cleanLine(cmp.Or(stderr.last, err.Error())))
	}
	return stderr.finish(seg.length)
}

// runInOrder calls do with 0 to n-1, starting them in order, at most limit
// at a time, and reports which finished without error. With a budget, it
// starts none once budget has passed since the first started, lets those
// running finish, and reports that it stopped early. Once one call fails, or
// ctx ends, the calls running see their context end, no more start, and the
// error is returned. A call that panics fails with errScanPanicked.
func runInOrder(ctx context.Context, n, limit int, budget time.Duration, do func(context.Context, int) error) (finished []bool, stopped bool, err error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	finished = make([]bool, n)
	slots := make(chan struct{}, limit)
	var (
		wg      sync.WaitGroup
		started time.Time
		timer   *time.Timer
		expired <-chan time.Time // nil, never ready, until the first call starts
	)
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
dispatch:
	for i := range n {
		select {
		case <-ctx.Done():
			break dispatch
		case <-expired:
			stopped = true
			break dispatch
		case slots <- struct{}{}:
		}
		if ctx.Err() != nil || (budget > 0 && i > 0 && time.Since(started) >= budget) {
			<-slots
			stopped = ctx.Err() == nil
			break dispatch
		}
		if i == 0 && budget > 0 {
			started, timer = time.Now(), time.NewTimer(budget)
			expired = timer.C
		}
		wg.Go(func() {
			defer func() { <-slots }()
			if err := callSafely(ctx, i, do); err != nil {
				cancel(err)
				return
			}
			finished[i] = true
		})
	}
	wg.Wait()
	return finished, stopped, context.Cause(ctx)
}

// callSafely calls do(ctx, i), turning a panic into errScanPanicked: the
// calls run in goroutines of their own, where nothing else recovers, and a
// panic would end the process. The panic is logged with slog.Default(), as a
// tool's panic is, without its value.
func callSafely(ctx context.Context, i int, do func(context.Context, int) error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("chapter break scan panicked", "panic_type", fmt.Sprintf("%T", r), "stack", string(debug.Stack()))
			err = errScanPanicked
		}
	}()
	return do(ctx, i)
}

// joinAcrossFiles joins the pauses that meet at a file boundary, ending one
// file and starting the next within edgeTolerance, and returns every pause
// in time order, with its edge.
func joinAcrossFiles(found []foundPause, files []audioPart) []Pause {
	slices.SortFunc(found, func(a, b foundPause) int { return cmp.Compare(a.start, b.start) })
	joined := make([]foundPause, 0, len(found))
	for _, f := range found {
		if n := len(joined); n > 0 && meetAtBoundary(joined[n-1], f, files) {
			joined[n-1].end, joined[n-1].last, joined[n-1].between = f.end, f.last, true
			continue
		}
		joined = append(joined, f)
	}
	out := make([]Pause, 0, len(joined))
	for _, f := range joined {
		file := files[f.first]
		out = append(out, Pause{Start: f.start, End: f.end, File: file.index, FileName: file.name, Edge: edgeOf(f, files)})
	}
	return out
}

// meetAtBoundary reports whether a ends its last file and b starts the next,
// meeting each other there.
func meetAtBoundary(a, b foundPause, files []audioPart) bool {
	return b.first == a.last+1 && near(a.end, files[a.last].end) && near(b.start, files[b.first].start) && near(a.end, b.start)
}

// edgeOf returns the edge of a pause: between files when it was joined
// across a boundary, else whether it starts its file or ends it.
func edgeOf(f foundPause, files []audioPart) PauseEdge {
	switch {
	case f.between:
		return EdgeBetweenFiles
	case near(f.start, files[f.first].start):
		return EdgeFileStart
	case near(f.end, files[f.last].end):
		return EdgeFileEnd
	}
	return EdgeNone
}

// near reports whether a and b are within edgeTolerance of each other.
func near(a, b time.Duration) bool {
	return (a - b).Abs() <= edgeTolerance
}

// clusterPauses groups pauses into candidate chapter starts, strongest
// first. It works greedily, longest pause first: the longest pause P not yet
// used makes a candidate, scored by its length. Every unused pause that
// starts from clusterGap before P's start to clusterGap after P's end is
// used up with it, and those at least 0.6 times as long as P belong to the
// candidate. The candidate starts suggestBefore the end of its earliest
// pause, but never before that pause's start, so the chapter opens on its
// heading, and has P's edge. A candidate that would start within the first
// bookOpening of the book is left out.
func clusterPauses(pauses []Pause) []Candidate {
	order := slices.Clone(pauses)
	slices.SortStableFunc(order, func(a, b Pause) int {
		return cmp.Or(cmp.Compare(b.Length(), a.Length()), cmp.Compare(a.Start, b.Start))
	})
	used := make([]bool, len(order))
	var out []Candidate
	for i, p := range order {
		if used[i] {
			continue
		}
		used[i] = true
		first, members := p, 1
		for j, q := range order {
			if used[j] || q.Start < p.Start-clusterGap || q.Start > p.End+clusterGap {
				continue
			}
			used[j] = true
			if 10*q.Length() >= 6*p.Length() {
				members++
				if q.Start < first.Start {
					first = q
				}
			}
		}
		start := max(first.End-suggestBefore, first.Start)
		if start >= bookOpening {
			out = append(out, Candidate{Start: start, Score: p.Length(), Pauses: members, Edge: p.Edge})
		}
	}
	return out
}

// suggestStarts returns count chapter starts for a whole book: 0, then the
// starts of the count-1 strongest candidates, given strongest first, in time
// order. With fewer candidates it suggests what there is, and the note says
// so.
func suggestStarts(strongestFirst []Candidate, count int) (starts []time.Duration, note string) {
	picked := slices.Clone(strongestFirst[:min(count-1, len(strongestFirst))])
	slices.SortFunc(picked, func(a, b Candidate) int { return cmp.Compare(a.Start, b.Start) })
	starts = make([]time.Duration, 0, len(picked)+1)
	starts = append(starts, 0)
	for _, c := range picked {
		starts = append(starts, c.Start)
	}
	if len(strongestFirst) < count-1 {
		note = noteFewPauses
	}
	return starts, note
}
