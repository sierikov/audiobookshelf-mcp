package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/sierikov/audiobookshelf-mcp/internal/abs"
	"github.com/sierikov/audiobookshelf-mcp/internal/abs/abstest"
)

func sec(s float64) time.Duration {
	return exactSeconds(s)
}

func span(from, to float64) Span {
	return Span{From: sec(from), To: sec(to)}
}

func TestPlanWindows(t *testing.T) {
	hour := float64(time.Hour / time.Second)
	tests := []struct {
		name    string
		r       BreaksRequest
		bookEnd float64
		want    []Span
	}{
		{"the whole book by default", BreaksRequest{}, 1500, []Span{span(0, 1500)}},
		{"from and to", BreaksRequest{From: sec(100), To: sec(200)}, 3600, []Span{span(100, 200)}},
		{"to clipped to the book", BreaksRequest{From: sec(100), To: sec(99999)}, 1500, []Span{span(100, 1500)}},
		{"around, merged and clipped", BreaksRequest{Around: []time.Duration{sec(3590), sec(10), sec(300)}, Radius: sec(180)}, 3600,
			[]Span{span(0, 480), span(3410, 3600)}},
		{"around windows that touch are merged", BreaksRequest{Around: []time.Duration{sec(100), sec(460)}, Radius: sec(180)}, 3600,
			[]Span{span(0, 640)}},
		{"around a time past the end is dropped", BreaksRequest{Around: []time.Duration{sec(500), sec(9000)}, Radius: sec(60)}, 3600,
			[]Span{span(440, 560)}},
		{"exactly 30 minutes", BreaksRequest{From: sec(hour), To: sec(1.5 * hour)}, 5 * hour, []Span{span(hour, 1.5*hour)}},
		{"more than 30 minutes asked, 30 in the book", BreaksRequest{To: sec(4 * hour)}, hour / 2, []Span{span(0, hour/2)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := planWindows(tt.r, sec(tt.bookEnd))

			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestPlanWindows_NothingToScan(t *testing.T) {
	tests := []struct {
		name string
		r    BreaksRequest
		want string
	}{
		{"to before from", BreaksRequest{From: sec(200), To: sec(100)}, "nothing to scan: to (100s) must be after from (200s)"},
		{"to equal to from", BreaksRequest{From: sec(200), To: sec(200)}, "nothing to scan: to (200s) must be after from (200s)"},
		{"from past the end", BreaksRequest{From: sec(4000)}, "nothing to scan: the book ends at 3600s, before the part asked for"},
		{"from and to past the end", BreaksRequest{From: sec(4000), To: sec(5000)},
			"nothing to scan: the book ends at 3600s, before the part asked for"},
		{"every around time past the end", BreaksRequest{Around: []time.Duration{sec(4000), sec(9000)}, Radius: sec(180)},
			"nothing to scan: the book ends at 3600s, before the part asked for"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := planWindows(tt.r, sec(3600))

			require.ErrorIs(t, err, ErrNothingToScan)
			assert.EqualError(t, err, tt.want)
		})
	}
}

func TestPlanWindows_ScanLimit(t *testing.T) {
	around := make([]time.Duration, 0, MaxAround)
	for i := range MaxAround {
		around = append(around, sec(float64(500+i*1000)))
	}
	tests := []struct {
		name  string
		r     BreaksRequest
		asked string
	}{
		{"a second over", BreaksRequest{To: sec(1801)}, "0:30:01"},
		{"a fraction over rounds up", BreaksRequest{From: sec(0.5), To: sec(1800.6)}, "0:30:01"},
		{"an hour", BreaksRequest{From: sec(3600), To: sec(7200)}, "1:00:00"},
		{"the whole of a long book", BreaksRequest{}, "100:00:00"},
		{"60 windows of 6 minutes", BreaksRequest{Around: around, Radius: DefaultBreakRadius}, "6:00:00"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := planWindows(tt.r, 100*time.Hour)

			_, isLimit := errors.AsType[*ScanLimitError](err)
			require.True(t, isLimit, "got %v", err)
			assert.EqualError(t, err, "scan at most 30 minutes of audio per call (this call asks for "+tt.asked+
				"): call again with from and to for the next part, or pass around with predicted chapter starts")
		})
	}
}

// threeFiles are three 4-minute files, back to back.
func threeFiles() []audioPart {
	return []audioPart{
		{index: 1, name: "a.mp3", start: 0, end: sec(240), contentURL: "/api/items/item-1/file/101"},
		{index: 2, name: "b.mp3", start: sec(240), end: sec(480), contentURL: "/api/items/item-1/file/102"},
		{index: 3, name: "c.mp3", start: sec(480), end: sec(720), contentURL: "/api/items/item-1/file/103"},
	}
}

func TestSplitAtFiles(t *testing.T) {
	got := splitAtFiles([]Span{span(100, 500), span(600, 700)}, threeFiles(), DefaultMinPause)

	assert.Equal(t, []segment{
		{file: 0, offset: sec(100), length: sec(140)},
		{file: 1, offset: 0, length: sec(240)},
		{file: 2, offset: 0, length: sec(20)},
		{file: 2, offset: sec(120), length: sec(100)},
	}, got)
}

func TestSplitAtFiles_LeavesOutWhatIsShorterThanASilence(t *testing.T) {
	assert.Equal(t, []segment{{file: 1, offset: 0, length: sec(60)}},
		splitAtFiles([]Span{span(239.8, 300)}, threeFiles(), minSilence), "0.2 s of file 1 is left out")
	assert.Equal(t, []segment{{file: 0, offset: sec(239), length: sec(1)}, {file: 1, offset: 0, length: sec(60)}},
		splitAtFiles([]Span{span(239, 300)}, threeFiles(), minSilence), "1 s of file 1 can hold half a pause")
}

func TestJoinAcrossFiles(t *testing.T) {
	found := []foundPause{
		{start: sec(478), end: sec(479.95), first: 1, last: 1}, // ends file 2…
		{start: sec(100), end: sec(103), first: 0, last: 0},    // inside file 1
		{start: sec(240.05), end: sec(242), first: 1, last: 1}, // starts file 2…
		{start: sec(238), end: sec(239.95), first: 0, last: 0}, // …joined with the end of file 1
		{start: sec(480.08), end: sec(482), first: 2, last: 2}, // …but file 3's starts 0.13 s later
		{start: sec(700), end: sec(720), first: 2, last: 2},    // ends the book
		{start: sec(600), end: sec(602), first: 2, last: 2},    // inside file 3
		{start: sec(480.5), end: sec(481), first: 2, last: 2},  // never mind overlaps
		{start: sec(0.02), end: sec(1.6), first: 0, last: 0},   // starts the book
		{start: sec(355), end: sec(358.5), first: 1, last: 1},  // inside file 2
	}

	got := joinAcrossFiles(found, threeFiles())

	assert.Equal(t, []Pause{
		{Start: sec(0.02), End: sec(1.6), File: 1, FileName: "a.mp3", Edge: EdgeFileStart},
		{Start: sec(100), End: sec(103), File: 1, FileName: "a.mp3"},
		{Start: sec(238), End: sec(242), File: 1, FileName: "a.mp3", Edge: EdgeBetweenFiles},
		{Start: sec(355), End: sec(358.5), File: 2, FileName: "b.mp3"},
		{Start: sec(478), End: sec(479.95), File: 2, FileName: "b.mp3", Edge: EdgeFileEnd},
		{Start: sec(480.08), End: sec(482), File: 3, FileName: "c.mp3", Edge: EdgeFileStart},
		{Start: sec(480.5), End: sec(481), File: 3, FileName: "c.mp3"},
		{Start: sec(600), End: sec(602), File: 3, FileName: "c.mp3"},
		{Start: sec(700), End: sec(720), File: 3, FileName: "c.mp3", Edge: EdgeFileEnd},
	}, got)
}

func TestJoinAcrossFiles_AcrossASilentFile(t *testing.T) {
	found := []foundPause{
		{start: sec(230), end: sec(240), first: 0, last: 0},
		{start: sec(240), end: sec(480), first: 1, last: 1},
		{start: sec(480), end: sec(485), first: 2, last: 2},
	}

	got := joinAcrossFiles(found, threeFiles())

	assert.Equal(t, []Pause{{Start: sec(230), End: sec(485), File: 1, FileName: "a.mp3", Edge: EdgeBetweenFiles}}, got)
}

func TestClusterPauses_ShortPausesBeforeABreakDontMoveItsStart(t *testing.T) {
	got := clusterPauses([]Pause{
		{Start: sec(83), End: sec(84.7)},   // 1.7 s, 17 s before the break
		{Start: sec(100), End: sec(104)},   // the break
		{Start: sec(88.3), End: sec(90)},   // 1.7 s, 10 s before it
		{Start: sec(200), End: sec(201.7)}, // far off: a candidate of its own
	})

	assert.Equal(t, []Candidate{
		{Start: sec(103.5), Score: sec(4), Pauses: 1},
		{Start: sec(201.2), Score: sec(1.7), Pauses: 1},
	}, got, "the short pauses near the break are used up, not candidates")
}

func TestClusterPauses_APairStartsOnTheHeadingAfterItsFirstPause(t *testing.T) {
	// 4.0 s, a heading read in 9 s, then 5.5 s.
	got := clusterPauses([]Pause{
		{Start: sec(1013), End: sec(1018.5)},
		{Start: sec(1000), End: sec(1004)},
	})

	assert.Equal(t, []Candidate{{Start: sec(1003.5), Score: sec(5.5), Pauses: 2}}, got)
}

func TestClusterPauses_RankByScore(t *testing.T) {
	got := clusterPauses([]Pause{
		{Start: sec(500), End: sec(502)},   // with the next: score 3
		{Start: sec(510), End: sec(513)},   //
		{Start: sec(1200), End: sec(1204)}, // alone: score 4
		{Start: sec(3000), End: sec(3000.4)},
	})

	assert.Equal(t, []Candidate{
		{Start: sec(1203.5), Score: sec(4), Pauses: 1},
		{Start: sec(501.5), Score: sec(3), Pauses: 2},
		{Start: sec(3000), Score: sec(0.4), Pauses: 1}, // shorter than 0.5 s: its own start
	}, got)
}

func TestClusterPauses_OneHopWithin20sOnEitherSide(t *testing.T) {
	got := clusterPauses([]Pause{
		{Start: sec(80), End: sec(83)},       // starts 20 s before the longest: with it
		{Start: sec(100), End: sec(104)},     // the longest
		{Start: sec(124), End: sec(126.4)},   // starts 20 s after its end, 0.6 times as long: with it
		{Start: sec(140), End: sec(143.5)},   // 36 s after: near the one before, but one hop only
		{Start: sec(59.9), End: sec(62.9)},   // 40.1 s before: its own
		{Start: sec(300.0), End: sec(301.5)}, // 1.5 s: a candidate of its own
	})

	assert.Equal(t, []Candidate{
		{Start: sec(82.5), Score: sec(4), Pauses: 3},
		{Start: sec(143), Score: sec(3.5), Pauses: 1},
		{Start: sec(62.4), Score: sec(3), Pauses: 1},
		{Start: sec(301), Score: sec(1.5), Pauses: 1},
	}, got)
}

func TestClusterPauses_CarryTheEdgeOfTheirLongestPause(t *testing.T) {
	got := clusterPauses([]Pause{
		{Start: sec(500), End: sec(502), Edge: EdgeFileEnd},
		{Start: sec(510), End: sec(513), Edge: EdgeFileStart},
		{Start: sec(900), End: sec(904)},
	})

	assert.Equal(t, []Candidate{
		{Start: sec(903.5), Score: sec(4), Pauses: 1},
		{Start: sec(501.5), Score: sec(3), Pauses: 2, Edge: EdgeFileStart},
	}, got)
}

func TestClusterPauses_NoneInTheFirstTenSeconds(t *testing.T) {
	got := clusterPauses([]Pause{
		{Start: sec(0), End: sec(6)},      // the book's opening silence
		{Start: sec(6.5), End: sec(10.4)}, // would start at 9.9 s
		{Start: sec(30), End: sec(32)},
		{Start: sec(8), End: sec(10.6)}, // a candidate at 10.1 s, but used up by the first
	})

	assert.Equal(t, []Candidate{{Start: sec(31.5), Score: sec(2), Pauses: 1}}, got)
}

func TestSuggestStarts(t *testing.T) {
	strongestFirst := []Candidate{
		{Start: sec(1203.5), Score: sec(4), Pauses: 1},
		{Start: sec(501.5), Score: sec(3), Pauses: 2},
		{Start: sec(2002.5), Score: sec(2), Pauses: 1},
	}
	tests := []struct {
		count int
		want  []time.Duration
		note  string
	}{
		{1, []time.Duration{0}, ""},
		{2, []time.Duration{0, sec(1203.5)}, ""},
		{3, []time.Duration{0, sec(501.5), sec(1203.5)}, ""},
		{4, []time.Duration{0, sec(501.5), sec(1203.5), sec(2002.5)}, ""},
		{6, []time.Duration{0, sec(501.5), sec(1203.5), sec(2002.5)}, noteFewPauses},
	}
	for _, tt := range tests {
		t.Run(strconv.Itoa(tt.count), func(t *testing.T) {
			got, note := suggestStarts(strongestFirst, tt.count)

			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.note, note)
		})
	}
	assert.Equal(t, "found fewer pauses than chapters: try a lower minPause or a higher noiseDb", noteFewPauses)
}

func TestDetectBreaks_FindsAPauseThatAFileCutSplitsInTwoHalves(t *testing.T) {
	client, _ := twoFileBook(t)
	ffmpeg := &fakeFFmpeg{log: func(file int, _ []string) string {
		if file == 1 {
			// 1 s inside, then 1 s still open at the end of file 1.
			return silenceLines(100, 101) + "[Parsed_silencedetect_0 @ 0x1] silence_start: 239\n"
		}
		return silenceLines(0, 1) // 1 s at the start of file 2
	}}
	svc := breaksService(client, ffmpeg.run)

	got, err := svc.DetectBreaks(t.Context(), BreaksRequest{ItemID: "item-1", MinPause: DefaultMinPause, NoiseDB: DefaultNoiseDB})

	require.NoError(t, err)
	assert.Equal(t, []Pause{{Start: sec(239), End: sec(241), File: 1, FileName: "a.mp3", Edge: EdgeBetweenFiles}}, got.Pauses,
		"the halves make 2 s, over minPause; the 1 s pause inside a file is under it")
}

func TestDetectBreaks_CountSuggestsForAWholeBookOnly(t *testing.T) {
	client, _ := twoFileBook(t)
	ffmpeg := &fakeFFmpeg{log: func(int, []string) string { return silenceLines(50, 53) }}
	svc := breaksService(client, ffmpeg.run)
	request := func(r BreaksRequest) ChapterBreaks {
		t.Helper()
		r.ItemID, r.MinPause = "item-1", DefaultMinPause
		got, err := svc.DetectBreaks(t.Context(), r)
		require.NoError(t, err)
		return got
	}

	whole := request(BreaksRequest{Count: 3})
	part := request(BreaksRequest{To: sec(300), Count: 18})
	around := request(BreaksRequest{Around: []time.Duration{sec(50)}, Radius: sec(60), Count: 18})
	noCount := request(BreaksRequest{To: sec(300)})

	assert.Equal(t, []time.Duration{0, sec(52.5), sec(292.5)}, whole.Suggested)
	assert.Nil(t, whole.ExpectedInScan)
	assert.Empty(t, whole.Note)

	assert.Nil(t, part.Suggested)
	assert.Equal(t, new(11.3), part.ExpectedInScan, "18 chapters × 300 s / 480 s")
	assert.Equal(t, "count is for the whole book: about 11.3 chapter starts are expected in this part; pick them from candidates", part.Note)
	assert.Equal(t, []Candidate{{Start: sec(52.5), Score: sec(3), Pauses: 1}, {Start: sec(292.5), Score: sec(3), Pauses: 1}}, part.Candidates)

	assert.Nil(t, around.Suggested, "count does nothing around times")
	assert.Nil(t, around.ExpectedInScan)
	assert.Empty(t, around.Note)
	assert.Len(t, around.Candidates, 1)

	assert.Nil(t, noCount.Suggested)
	assert.Nil(t, noCount.ExpectedInScan)
	assert.Empty(t, noCount.Note)
	assert.Len(t, noCount.Candidates, 2)
}

func TestNextPart(t *testing.T) {
	book := sec(34797.78)
	tests := []struct {
		name string
		r    BreaksRequest
		end  float64
		want *Span
	}{
		{"the first part", BreaksRequest{To: sec(1800)}, 1800, &Span{From: sec(1770), To: sec(3570)}},
		{"a later part", BreaksRequest{From: sec(1770), To: sec(3570)}, 3570, &Span{From: sec(3540), To: sec(5340)}},
		{"a short part", BreaksRequest{From: sec(100), To: sec(200)}, 200, &Span{From: sec(170), To: sec(1970)}},
		{"a part stopped early", BreaksRequest{To: sec(1800)}, 723.5, &Span{From: sec(693.5), To: sec(2493.5)}},
		{"stopped before anything ran", BreaksRequest{From: sec(10), To: sec(1800)}, 10, &Span{From: 0, To: sec(1800)}},
		{"the last part stops at the book's end", BreaksRequest{From: sec(32000), To: sec(33800)}, 33800, &Span{From: sec(33770), To: book}},
		{"the end of the book", BreaksRequest{From: sec(33570)}, book.Seconds(), nil},
		{"around", BreaksRequest{Around: []time.Duration{sec(600)}, Radius: sec(60)}, 660, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, nextPart(tt.r, sec(tt.end), book))
		})
	}
}

func TestContiguousPrefix_APartAfterAGapIsDiscarded(t *testing.T) {
	assert.Equal(t, 2, contiguousPrefix([]bool{true, true, false, true, true}))
	assert.Equal(t, 0, contiguousPrefix([]bool{false, true}))
	assert.Equal(t, 3, contiguousPrefix([]bool{true, true, true}))
	assert.Equal(t, 0, contiguousPrefix(nil))
}

func TestRunInOrder_StartsInOrderAndStopsAfterTheBudget(t *testing.T) {
	var (
		mu      sync.Mutex
		started []int
	)
	finished, stopped, err := runInOrder(t.Context(), 40, 6, 100*time.Millisecond, func(context.Context, int) error {
		return nil
	})
	require.NoError(t, err)
	assert.False(t, stopped, "fast calls all start inside the budget")
	assert.Equal(t, 40, contiguousPrefix(finished))

	finished, stopped, err = runInOrder(t.Context(), 40, 6, 100*time.Millisecond, func(_ context.Context, i int) error {
		mu.Lock()
		started = append(started, i)
		mu.Unlock()
		time.Sleep(60 * time.Millisecond)
		return nil
	})

	require.NoError(t, err)
	assert.True(t, stopped)
	done := contiguousPrefix(finished)
	assert.GreaterOrEqual(t, done, 6, "the first six run at once")
	assert.Less(t, done, 40)
	assert.Len(t, started, done, "every call started finished, with no gap")
	slices.Sort(started)
	for i, n := range started {
		assert.Equal(t, i, n, "the calls started are the first ones")
	}
}

func TestRunInOrder_NoBudgetNoStop(t *testing.T) {
	finished, stopped, err := runInOrder(t.Context(), 8, 2, 0, func(context.Context, int) error {
		time.Sleep(10 * time.Millisecond)
		return nil
	})

	require.NoError(t, err)
	assert.False(t, stopped)
	assert.Equal(t, 8, contiguousPrefix(finished))
}

// manyFileBook serves a book of n one-minute files, each with a 3 s pause
// 30 s into it, through a stand-in ffmpeg that takes delay per file.
func manyFileBook(t *testing.T, n int, delay time.Duration) (*Chapters, *fakeFFmpeg) {
	t.Helper()
	tracks := make([]any, 0, n)
	routes := map[string]any{}
	for i := range n {
		path := fmt.Sprintf("/api/items/item-1/file/%d", 100+i)
		tracks = append(tracks, abstest.AudioTrack(i+1, fmt.Sprintf("%02d.mp3", i+1), float64(i*60), 60, path))
		routes[path] = abstest.File{Name: "x.mp3", Data: []byte("x")}
	}
	routes["/api/items/item-1"] = abstest.BookWithChapters("item-1", "Many", "Test", "", float64(n*60), nil, tracks)
	srv := abstest.NewServer(t, routes)
	ffmpeg := &fakeFFmpeg{log: func(int, []string) string {
		time.Sleep(delay)
		return silenceLines(30, 33)
	}}
	return breaksService(abs.NewClient(srv.URL, abstest.Token), ffmpeg.run), ffmpeg
}

func TestDetectBreaks_StopsAfterTheBudgetWithTheContiguousPrefix(t *testing.T) {
	svc, _ := manyFileBook(t, 25, 60*time.Millisecond)
	svc.scanBudget = 100 * time.Millisecond

	got, err := svc.DetectBreaks(t.Context(), BreaksRequest{ItemID: "item-1", To: sec(1500), MinPause: DefaultMinPause, Count: 18})

	require.NoError(t, err)
	require.True(t, got.StoppedEarly)
	require.Len(t, got.Scanned, 1)
	end := got.Scanned[0].To
	assert.Equal(t, time.Duration(0), got.Scanned[0].From)
	assert.Zero(t, end%time.Minute, "the prefix ends at a file's end")
	assert.Less(t, end, sec(1500))
	assert.GreaterOrEqual(t, end, sec(360), "the first six files at least")
	assert.Len(t, got.Pauses, int(end/time.Minute), "one pause per file in the prefix, none after it")
	for _, p := range got.Pauses {
		assert.Less(t, p.End, end)
	}
	assert.Equal(t, &Span{From: end - 30*time.Second, To: min(end-30*time.Second+30*time.Minute, sec(1500))}, got.Next,
		"from 30 s before where it stopped, capped at the book's end")
	assert.Nil(t, got.Suggested, "a stopped call never suggests")
	expected := math.Round(18*end.Seconds()/1500*10) / 10
	assert.Equal(t, &expected, got.ExpectedInScan, "from the part actually scanned")
	assert.Equal(t, fmt.Sprintf("count is for the whole book: about %s chapter starts are expected in this part; pick them from candidates; "+
		"stopped after 0.1 seconds at %s to stay inside the app's time limit: continue with next",
		strconv.FormatFloat(expected, 'f', -1, 64), clock(end)), got.Note)
}

func TestDetectBreaks_AWholeBookStoppedEarlySuggestsNothing(t *testing.T) {
	svc, _ := manyFileBook(t, 25, 60*time.Millisecond)
	svc.scanBudget = 100 * time.Millisecond

	got, err := svc.DetectBreaks(t.Context(), BreaksRequest{ItemID: "item-1", MinPause: DefaultMinPause, Count: 3})

	require.NoError(t, err)
	assert.True(t, got.StoppedEarly)
	assert.Nil(t, got.Suggested)
	assert.NotNil(t, got.ExpectedInScan)
}

func TestDetectBreaks_AFastScanIsNotStopped(t *testing.T) {
	svc, ffmpeg := manyFileBook(t, 25, 0)

	got, err := svc.DetectBreaks(t.Context(), BreaksRequest{ItemID: "item-1", MinPause: DefaultMinPause, Count: 3})

	require.NoError(t, err)
	assert.False(t, got.StoppedEarly)
	assert.Equal(t, []Span{span(0, 1500)}, got.Scanned)
	assert.Nil(t, got.Next)
	assert.Len(t, got.Suggested, 3)
	assert.Empty(t, got.Note)
	assert.Len(t, ffmpeg.runs, 25)
}

func TestDetectBreaks_AroundIsNotTimeBoxed(t *testing.T) {
	svc, ffmpeg := manyFileBook(t, 25, 60*time.Millisecond)
	svc.scanBudget = 100 * time.Millisecond
	around := make([]time.Duration, 0, 25)
	for i := range 25 {
		around = append(around, sec(float64(i*60+30)))
	}

	got, err := svc.DetectBreaks(t.Context(), BreaksRequest{ItemID: "item-1", Around: around, Radius: sec(20), MinPause: DefaultMinPause})

	require.NoError(t, err)
	assert.False(t, got.StoppedEarly)
	assert.Len(t, ffmpeg.runs, 25)
	assert.Len(t, got.Pauses, 25)
}

func TestDetectBreaks_NextPartOnlyBeforeTheEnd(t *testing.T) {
	client, _ := twoFileBook(t)
	svc := breaksService(client, (&fakeFFmpeg{}).run)

	part, err := svc.DetectBreaks(t.Context(), BreaksRequest{ItemID: "item-1", To: sec(300), MinPause: DefaultMinPause})
	require.NoError(t, err)
	last, err := svc.DetectBreaks(t.Context(), BreaksRequest{ItemID: "item-1", From: sec(270), MinPause: DefaultMinPause})
	require.NoError(t, err)
	around, err := svc.DetectBreaks(t.Context(), BreaksRequest{ItemID: "item-1", Around: []time.Duration{sec(100)}, Radius: sec(60), MinPause: DefaultMinPause})
	require.NoError(t, err)

	assert.Equal(t, &Span{From: sec(270), To: sec(480)}, part.Next)
	assert.Nil(t, last.Next, "the scan reached the end of the book")
	assert.Nil(t, around.Next, "no next part around times")
}

func TestDetectBreaks_ReportsProgressAfterEachPart(t *testing.T) {
	client, _ := twoFileBook(t)
	svc := breaksService(client, (&fakeFFmpeg{}).run)
	var reports [][2]time.Duration

	_, err := svc.DetectBreaks(t.Context(), BreaksRequest{
		ItemID: "item-1", From: sec(100), MinPause: DefaultMinPause,
		Progress: func(scanned, total time.Duration) { reports = append(reports, [2]time.Duration{scanned, total}) },
	})

	require.NoError(t, err)
	require.Len(t, reports, 2, "one report per file part")
	assert.Equal(t, sec(380), reports[0][1], "the total is what there is to scan")
	assert.Contains(t, []time.Duration{sec(140), sec(240)}, reports[0][0])
	assert.Equal(t, [2]time.Duration{sec(380), sec(380)}, reports[1])
}

// fakeFFmpeg stands in for ffmpeg. Each run reads its input through the
// proxy, as ffmpeg does, then writes what log returns for the file number
// in its input's address to standard error, and returns err.
type fakeFFmpeg struct {
	log func(file int, args []string) string
	err error

	mu     sync.Mutex
	runs   [][]string
	bodies map[int]string

	active, most atomic.Int32
}

func (f *fakeFFmpeg) run(ctx context.Context, _ string, args []string, stderr io.Writer) error {
	now := f.active.Add(1)
	defer f.active.Add(-1)
	for {
		most := f.most.Load()
		if now <= most || f.most.CompareAndSwap(most, now) {
			break
		}
	}
	input := args[slices.Index(args, "-i")+1]
	n, _ := strconv.Atoi(input[strings.LastIndex(input, "/")+1:])
	body, err := fetch(ctx, input)
	f.mu.Lock()
	f.runs = append(f.runs, args)
	if f.bodies == nil {
		f.bodies = map[int]string{}
	}
	f.bodies[n] = body
	f.mu.Unlock()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "%s: %v\n", input, err)
		return errors.New("exit status 1")
	}
	if f.log != nil {
		_, _ = io.WriteString(stderr, f.log(n, args))
	}
	return f.err
}

// fetch reads url as ffmpeg starts to, from the first byte.
func fetch(ctx context.Context, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return "", err
	}
	req.Header.Set("Range", "bytes=0-")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return "", fmt.Errorf("Server returned %d", resp.StatusCode)
	}
	return string(body), err
}

// breaksService returns a Chapters service that finds ffmpeg at once and
// runs run in its place.
func breaksService(api ChaptersAPI, run func(context.Context, string, []string, io.Writer) error) *Chapters {
	s := NewChapters(api)
	s.findFFmpeg = func() (string, error) { return "/fake/ffmpeg", nil }
	s.runFFmpeg = run
	return s
}

// silenceLines is silencedetect's output for one silence.
func silenceLines(start, end float64) string {
	return fmt.Sprintf("[Parsed_silencedetect_0 @ 0x1] silence_start: %g\n"+
		"[Parsed_silencedetect_0 @ 0x1] silence_end: %g | silence_duration: %g\n", start, end, end-start)
}

// twoFileBook serves a book of two 4-minute files from a fake Audiobookshelf.
func twoFileBook(t *testing.T) (*abs.Client, *abstest.Server) {
	t.Helper()
	srv := abstest.NewServer(t, map[string]any{
		"/api/items/item-1": abstest.BookWithChapters("item-1", "Tones", "Test", "", 480, nil, []any{
			abstest.AudioTrack(1, "a.mp3", 0, 240, "/api/items/item-1/file/101"),
			abstest.AudioTrack(2, "b.mp3", 240, 240, "/api/items/item-1/file/102"),
		}),
		"/api/items/item-1/file/101": abstest.File{Name: "a.mp3", Data: []byte("audio of a")},
		"/api/items/item-1/file/102": abstest.File{Name: "b.mp3", Data: []byte("audio of b")},
	})
	return abs.NewClient(srv.URL, abstest.Token), srv
}

func TestDetectBreaks_ReadsThroughTheProxyAndPlacesPausesOnTheBook(t *testing.T) {
	client, _ := twoFileBook(t)
	ffmpeg := &fakeFFmpeg{log: func(file int, _ []string) string {
		if file == 1 {
			// From -ss 0: a pause inside, and one still open at the end.
			return "Input #0, mp3\n" + silenceLines(100, 103) + "[Parsed_silencedetect_0 @ 0x1] silence_start: 238\nsize=N/A\n"
		}
		return silenceLines(0, 2) + "size=N/A\n"
	}}
	svc := breaksService(client, ffmpeg.run)

	got, err := svc.DetectBreaks(t.Context(), BreaksRequest{
		ItemID: "item-1", MinPause: DefaultMinPause, NoiseDB: DefaultNoiseDB, Count: 3,
	})

	require.NoError(t, err)
	assert.Equal(t, ChapterBreaks{
		ID: "item-1", Title: "Tones", Duration: sec(480),
		Scanned: []Span{span(0, 480)}, MinPause: DefaultMinPause, NoiseDB: DefaultNoiseDB,
		Pauses: []Pause{
			{Start: sec(238), End: sec(242), File: 1, FileName: "a.mp3", Edge: EdgeBetweenFiles},
			{Start: sec(100), End: sec(103), File: 1, FileName: "a.mp3"},
		},
		Candidates: []Candidate{{Start: sec(241.5), Score: sec(4), Pauses: 1, Edge: EdgeBetweenFiles}, {Start: sec(102.5), Score: sec(3), Pauses: 1}},
		Suggested:  []time.Duration{0, sec(102.5), sec(241.5)},
	}, got)
	assert.Equal(t, map[int]string{1: "audio of a", 2: "audio of b"}, ffmpeg.bodies, "each run read its own file")
}

func TestDetectBreaks_FFmpegCountsFromItsSeekPoint(t *testing.T) {
	client, _ := twoFileBook(t)
	ffmpeg := &fakeFFmpeg{log: func(int, []string) string { return silenceLines(5, 7) }}
	svc := breaksService(client, ffmpeg.run)

	got, err := svc.DetectBreaks(t.Context(), BreaksRequest{
		ItemID: "item-1", From: sec(100), To: sec(300), MinPause: DefaultMinPause, NoiseDB: -40,
	})

	require.NoError(t, err)
	starts := make([]time.Duration, 0, len(got.Pauses))
	for _, p := range got.Pauses {
		starts = append(starts, p.Start)
	}
	// File 1 from 100 s into it, and file 2 from its start at 240 s.
	assert.ElementsMatch(t, []time.Duration{sec(105), sec(245)}, starts)
	assert.Equal(t, &Span{From: sec(270), To: sec(480)}, got.Next, "the next part starts 30 s before this one ended")
	assert.Nil(t, got.Suggested)
	assert.Empty(t, got.Note)
	ranges := make([]string, 0, len(ffmpeg.runs))
	for _, args := range ffmpeg.runs {
		ranges = append(ranges, args[slices.Index(args, "-ss")+1]+"+"+args[slices.Index(args, "-t")+1]+" "+args[slices.Index(args, "-af")+1])
	}
	assert.ElementsMatch(t, []string{
		"100.000+140.000 silencedetect=noise=-40dB:d=0.300",
		"0.000+60.000 silencedetect=noise=-40dB:d=0.300",
	}, ranges)
}

func TestDetectBreaks_KeepsTheTokenOffTheCommandLine(t *testing.T) {
	client, _ := twoFileBook(t)
	ffmpeg := &fakeFFmpeg{}
	svc := breaksService(client, ffmpeg.run)

	_, err := svc.DetectBreaks(t.Context(), BreaksRequest{ItemID: "item-1", MinPause: DefaultMinPause, NoiseDB: DefaultNoiseDB})

	require.NoError(t, err)
	require.Len(t, ffmpeg.runs, 2)
	input := regexp.MustCompile(`^http://127\.0\.0\.1:\d+/[0-9a-f]{32}/[12]$`)
	for _, args := range ffmpeg.runs {
		assert.NotContains(t, strings.Join(args, " "), abstest.Token)
		assert.NotContains(t, strings.Join(args, " "), "/api/items/")
		assert.Regexp(t, input, args[slices.Index(args, "-i")+1])
	}
	// The proxy is gone once the call is over.
	_, err = fetch(t.Context(), ffmpeg.runs[0][slices.Index(ffmpeg.runs[0], "-i")+1])
	require.Error(t, err)
}

func TestDetectBreaks_RunsAtMostSixFFmpegsAtATime(t *testing.T) {
	tracks := make([]any, 0, 14)
	routes := map[string]any{}
	for i := range 14 {
		path := fmt.Sprintf("/api/items/item-1/file/%d", 100+i)
		tracks = append(tracks, abstest.AudioTrack(i+1, fmt.Sprintf("%02d.mp3", i+1), float64(i*60), 60, path))
		routes[path] = abstest.File{Name: "x.mp3", Data: []byte("x")}
	}
	routes["/api/items/item-1"] = abstest.BookWithChapters("item-1", "Many", "Test", "", 840, nil, tracks)
	srv := abstest.NewServer(t, routes)
	ffmpeg := &fakeFFmpeg{log: func(int, []string) string {
		time.Sleep(20 * time.Millisecond)
		return ""
	}}
	svc := breaksService(abs.NewClient(srv.URL, abstest.Token), ffmpeg.run)

	_, err := svc.DetectBreaks(t.Context(), BreaksRequest{ItemID: "item-1", MinPause: DefaultMinPause, NoiseDB: DefaultNoiseDB})

	require.NoError(t, err)
	assert.Len(t, ffmpeg.runs, 14)
	assert.LessOrEqual(t, ffmpeg.most.Load(), int32(6))
	assert.Greater(t, ffmpeg.most.Load(), int32(1), "the runs overlap")
}

func TestDetectBreaks_WithoutFFmpegReadsNothing(t *testing.T) {
	svc := NewChapters(NewMockChaptersAPI(t)) // any call to the API fails the test
	svc.findFFmpeg = func() (string, error) { return "", ErrNoFFmpeg }

	_, err := svc.DetectBreaks(t.Context(), BreaksRequest{ItemID: "item-1"})

	require.ErrorIs(t, err, ErrNoFFmpeg)
	assert.Equal(t, "detect_chapter_breaks needs ffmpeg, which wasn't found: install it "+
		"(macOS: brew install ffmpeg; Debian or Ubuntu: sudo apt install ffmpeg), "+
		"or set AUDIOBOOKSHELF_MCP_FFMPEG to its path, then restart the app.", err.Error())
}

// noRuns is an ffmpeg stand-in that fails the test if it runs.
func noRuns(t *testing.T) func(context.Context, string, []string, io.Writer) error {
	t.Helper()
	return func(context.Context, string, []string, io.Writer) error {
		t.Error("ffmpeg ran")
		return nil
	}
}

func TestDetectBreaks_OverTheLimitReadsNoAudio(t *testing.T) {
	api := NewMockChaptersAPI(t) // OpenAudio is not expected
	api.EXPECT().Item(mock.Anything, "item-1").Return(bookWithChapters("item-1", "Long", "A", "", 36000, nil,
		[]abs.AudioTrack{{Index: 1, Title: "long.m4b", Duration: 36000, ContentURL: "/api/items/item-1/file/1"}}), nil)
	svc := breaksService(api, noRuns(t))

	_, err := svc.DetectBreaks(t.Context(), BreaksRequest{ItemID: "item-1", From: sec(3600), MinPause: DefaultMinPause})

	assert.EqualError(t, err, "scan at most 30 minutes of audio per call (this call asks for 9:00:00): "+
		"call again with from and to for the next part, or pass around with predicted chapter starts")
}

func TestDetectBreaks_ATrackWithoutAnAddressReadsNoAudio(t *testing.T) {
	api := NewMockChaptersAPI(t)
	api.EXPECT().Item(mock.Anything, "item-1").Return(bookWithChapters("item-1", "Old", "A", "", 480, nil, []abs.AudioTrack{
		{Index: 1, Title: "a.mp3", Duration: 240, ContentURL: "/api/items/item-1/file/1"},
		{Index: 2, Title: "b.mp3", StartOffset: 240, Duration: 240},
	}), nil)
	svc := breaksService(api, noRuns(t))

	_, err := svc.DetectBreaks(t.Context(), BreaksRequest{ItemID: "item-1", MinPause: DefaultMinPause})

	require.ErrorIs(t, err, ErrNoContentURL)
	assert.EqualError(t, err, "file 2 (b.mp3): no contentUrl in Audiobookshelf's answer to read its audio from")
}

func TestDetectBreaks_NeedsAudio(t *testing.T) {
	api := NewMockChaptersAPI(t)
	api.EXPECT().Item(mock.Anything, "item-1").Return(bookWithChapters("item-1", "Ebook", "A", "", 0, nil, nil), nil)
	api.EXPECT().Item(mock.Anything, "pod-1").Return(podcastItem("pod-1", "Pod", "A", 3), nil)
	svc := breaksService(api, noRuns(t))

	_, err := svc.DetectBreaks(t.Context(), BreaksRequest{ItemID: "item-1", MinPause: DefaultMinPause})
	require.ErrorIs(t, err, ErrNoAudio)
	_, err = svc.DetectBreaks(t.Context(), BreaksRequest{ItemID: "pod-1", MinPause: DefaultMinPause})
	require.ErrorIs(t, err, ErrBooksOnly)
}

func TestDetectBreaks_FFmpegFailureGivesItsLastLineWithoutTheURL(t *testing.T) {
	client, _ := twoFileBook(t)
	ffmpeg := &fakeFFmpeg{
		log: func(int, []string) string {
			return "[in#0 @ 0x1] Error opening input: Invalid data found when processing input\n" +
				"Error opening input file http://127.0.0.1:1234/0123456789abcdef0123456789abcdef/1.\n"
		},
		err: errors.New("exit status 183"),
	}
	svc := breaksService(client, ffmpeg.run)

	_, err := svc.DetectBreaks(t.Context(), BreaksRequest{ItemID: "item-1", To: sec(100), MinPause: DefaultMinPause})

	assert.EqualError(t, err, "ffmpeg failed on file 1 (a.mp3): Error opening input file the audio.")
}

func TestDetectBreaks_FFmpegOutputThatCantBeReadFailsTheCall(t *testing.T) {
	client, _ := twoFileBook(t)
	ffmpeg := &fakeFFmpeg{log: func(int, []string) string { return "[silencedetect @ 0x1] silence_start: nan-ish\nsize=N/A\n" }}
	svc := breaksService(client, ffmpeg.run)

	_, err := svc.DetectBreaks(t.Context(), BreaksRequest{ItemID: "item-1", To: sec(100), MinPause: DefaultMinPause})

	assert.EqualError(t, err, "ffmpeg failed on file 1 (a.mp3): could not read ffmpeg's output: [silencedetect @ 0x1] silence_start: nan-ish")
}

func TestDetectBreaks_AFailedReadFromAudiobookshelfIsTheError(t *testing.T) {
	api := NewMockChaptersAPI(t)
	api.EXPECT().Item(mock.Anything, "item-1").Return(bookWithChapters("item-1", "Tones", "A", "", 240, nil,
		[]abs.AudioTrack{{Index: 1, Title: "a.mp3", Duration: 240, ContentURL: "/api/items/item-1/file/1"}}), nil)
	api.EXPECT().OpenAudio(mock.Anything, http.MethodGet, "/api/items/item-1/file/1", "bytes=0-").
		Return(nil, &abs.StatusError{StatusCode: http.StatusUnauthorized, Body: "Unauthorized"})
	svc := breaksService(api, (&fakeFFmpeg{}).run)

	_, err := svc.DetectBreaks(t.Context(), BreaksRequest{ItemID: "item-1", MinPause: DefaultMinPause})

	require.EqualError(t, err, "reading the audio from Audiobookshelf: ABS API 401: Unauthorized")
	assert.Equal(t, http.StatusUnauthorized, APIStatus(err))
}

func TestDetectBreaks_EndingTheContextStopsEverything(t *testing.T) {
	client, _ := twoFileBook(t)
	ctx, cancel := context.WithCancel(t.Context())
	var inputs sync.Map
	svc := breaksService(client, func(ctx context.Context, _ string, args []string, _ io.Writer) error {
		inputs.Store(args[slices.Index(args, "-i")+1], true)
		cancel()
		<-ctx.Done() // killed
		return errors.New("signal: killed")
	})

	_, err := svc.DetectBreaks(ctx, BreaksRequest{ItemID: "item-1", MinPause: DefaultMinPause})

	require.ErrorIs(t, err, context.Canceled)
	inputs.Range(func(input, _ any) bool {
		_, err := fetch(t.Context(), input.(string))
		assert.Error(t, err, "the proxy is closed")
		return true
	})
}

func TestDetectBreaks_APanickingRunFailsTheCallOnly(t *testing.T) {
	logs := captureLogs(t)
	client, _ := twoFileBook(t)
	svc := breaksService(client, func(context.Context, string, []string, io.Writer) error {
		panic(decoderPanic{secret: "run-secret-text"})
	})

	_, err := svc.DetectBreaks(t.Context(), BreaksRequest{ItemID: "item-1", MinPause: DefaultMinPause})

	require.ErrorIs(t, err, errScanPanicked)
	logged := logs.String()
	assert.Contains(t, logged, "chapter break scan panicked")
	assert.Contains(t, logged, "service.decoderPanic")
	assert.NotContains(t, logged, "run-secret-text", "the panic value's text is not logged")
}

func TestNoteStopped_SaysTheBudgetAndWhere(t *testing.T) {
	assert.Equal(t, 25*time.Second, ScanBudget)
	assert.Equal(t, 25*time.Second, NewChapters(nil).scanBudget)
	assert.Equal(t, "stopped after 25 seconds at 0:12:03 to stay inside the app's time limit: continue with next",
		fmt.Sprintf(noteStopped, budgetText(ScanBudget), clock(723500*time.Millisecond)))
}
