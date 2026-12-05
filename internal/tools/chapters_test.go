package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/sierikov/audiobookshelf-mcp/internal/abs"
	"github.com/sierikov/audiobookshelf-mcp/internal/service"
)

func TestChapterTools_Annotations(t *testing.T) {
	tools := ChapterTools(NewMockChapterService(t))

	for _, name := range []string{"get_chapters", "search_audible", "get_audible_chapters", "detect_chapter_breaks"} {
		tool := findTool(tools, name)
		require.NotNil(t, tool, name)
		assert.True(t, tool.Tool.Annotations.ReadOnlyHint, name)
	}
	breaks := findTool(tools, "detect_chapter_breaks").Tool.Annotations
	assert.Equal(t, new(false), breaks.OpenWorldHint, "it reads the user's own Audiobookshelf alone")
	assert.True(t, breaks.IdempotentHint)
	for _, name := range []string{"set_chapters", "rename_chapters"} {
		tool := findTool(tools, name)
		require.NotNil(t, tool, name)
		a := tool.Tool.Annotations
		assert.False(t, a.ReadOnlyHint, name)
		require.NotNil(t, a.DestructiveHint, name)
		assert.True(t, *a.DestructiveHint, name)
		assert.True(t, a.IdempotentHint, name)
	}
	for _, tool := range tools {
		assert.Equal(t, toolsetChapters, tool.Toolset.ID, tool.Tool.Name)
	}
	schema, ok := findTool(tools, "search_audible").Tool.InputSchema.(*jsonschema.Schema)
	require.True(t, ok)
	region := schema.Properties["region"]
	assert.Equal(t, []any{"us", "ca", "uk", "au", "fr", "de", "jp", "it", "in", "es"}, region.Enum)
}

func TestGetChapters(t *testing.T) {
	svc := NewMockChapterService(t)
	svc.EXPECT().Get(mock.Anything, "item-1").Return(service.BookChapters{
		ID: "item-1", Title: "Dune", Author: "Frank Herbert", ASIN: "B002V1OF70", Duration: time.Hour,
		Chapters: []service.Chapter{
			{Start: 0, End: 10 * time.Minute, Title: "Opening"},
			{Start: 10 * time.Minute, End: time.Hour, Title: "One"},
		},
		Files: []service.AudioFile{{Index: 1, Filename: "m001.mp3", Start: 0, Duration: 3600500 * time.Millisecond}},
	}, nil)

	result := call(t, ChapterTools(svc), "get_chapters", map[string]any{"itemId": "item-1"})

	assertJSON(t, `{
		"id":"item-1","title":"Dune","author":"Frank Herbert","asin":"B002V1OF70",
		"duration":"1h 0m","durationSeconds":3600,
		"chapters":[
			{"start":0,"end":600,"startTime":"0:00:00","title":"Opening"},
			{"start":600,"end":3600,"startTime":"0:10:00","title":"One"}
		],
		"files":[{"index":1,"filename":"m001.mp3","start":0,"duration":3600.5,"startTime":"0:00:00"}]
	}`, result)
}

func TestGetChapters_EmptyListsAreArrays(t *testing.T) {
	svc := NewMockChapterService(t)
	svc.EXPECT().Get(mock.Anything, "item-1").Return(service.BookChapters{
		ID: "item-1", Title: "Dune", Author: "Frank Herbert", Duration: time.Hour,
	}, nil)

	result := call(t, ChapterTools(svc), "get_chapters", map[string]any{"itemId": "item-1"})

	assertJSON(t, `{
		"id":"item-1","title":"Dune","author":"Frank Herbert","duration":"1h 0m","durationSeconds":3600,
		"chapters":[],"files":[]
	}`, result)
}

func TestGetChapters_MissingItemID(t *testing.T) {
	result := call(t, ChapterTools(NewMockChapterService(t)), "get_chapters", map[string]any{})

	assertToolError(t, "missing required parameter: itemId", result)
}

func TestGetChapters_Error(t *testing.T) {
	svc := NewMockChapterService(t)
	svc.EXPECT().Get(mock.Anything, "item-1").Return(service.BookChapters{}, errBoom)

	result := call(t, ChapterTools(svc), "get_chapters", map[string]any{"itemId": "item-1"})

	assertToolError(t, "failed to get chapters: ABS API 500: boom", result)
}

func TestSearchAudible(t *testing.T) {
	svc := NewMockChapterService(t)
	svc.EXPECT().SearchAudible(mock.Anything, "item-1", "de", "", "").Return(service.AudibleSearch{
		Book:   book("item-1", "Dune", "Frank Herbert", time.Hour),
		Region: "de",
		Matches: []service.AudibleMatch{
			{ASIN: "B07X1DUNE1", Title: "Dune", Subtitle: "Der Wüstenplanet", Author: "Frank Herbert",
				Narrator: "Jürgen Holdorf", Language: "German",
				Runtime: 61 * time.Minute, RuntimeDiff: time.Minute, MatchConfidence: new(0.9)},
			{ASIN: "B07X1DUNE2", Title: "Dune", Author: "Frank Herbert", Abridged: true,
				Runtime: 30 * time.Minute, RuntimeDiff: -90 * time.Minute},
		},
	}, nil)

	result := call(t, ChapterTools(svc), "search_audible", map[string]any{"itemId": "item-1", "region": "de"})

	assertJSON(t, `{
		"untrusted":true,"source":"audible",
		"book":{"id":"item-1","title":"Dune","author":"Frank Herbert","duration":"1h 0m","durationSeconds":3600},
		"region":"de",
		"candidates":[
			{"asin":"B07X1DUNE1","title":"Dune","subtitle":"Der Wüstenplanet","author":"Frank Herbert",
			 "narrator":"Jürgen Holdorf","language":"German","abridged":false,
			 "runtime":"1h 1m","runtimeDiffMinutes":1,"matchConfidence":0.9},
			{"asin":"B07X1DUNE2","title":"Dune","author":"Frank Herbert","abridged":true,
			 "runtime":"30m","runtimeDiffMinutes":-90}
		]
	}`, result)
}

func TestSearchAudible_PassesTitleAndAuthor(t *testing.T) {
	svc := NewMockChapterService(t)
	svc.EXPECT().SearchAudible(mock.Anything, "item-1", "", "Der Wüstenplanet", "Herbert").Return(service.AudibleSearch{
		Book: book("item-1", "Dune", "Frank Herbert", time.Hour), Region: "us",
	}, nil)

	result := call(t, ChapterTools(svc), "search_audible", map[string]any{
		"itemId": "item-1", "title": "Der Wüstenplanet", "author": "Herbert",
	})

	assertJSON(t, `{
		"untrusted":true,"source":"audible",
		"book":{"id":"item-1","title":"Dune","author":"Frank Herbert","duration":"1h 0m","durationSeconds":3600},
		"region":"us","candidates":[]
	}`, result)
}

func TestSearchAudible_Error(t *testing.T) {
	svc := NewMockChapterService(t)
	svc.EXPECT().SearchAudible(mock.Anything, "item-1", "xx", "", "").Return(service.AudibleSearch{}, errBoom)

	result := call(t, ChapterTools(svc), "search_audible", map[string]any{"itemId": "item-1", "region": "xx"})

	assertToolError(t, "Audible search failed: ABS API 500: boom", result)
}

func TestGetAudibleChapters(t *testing.T) {
	svc := NewMockChapterService(t)
	svc.EXPECT().AudibleChapters(mock.Anything, "B002V1OF70", "").Return(service.AudibleChapters{
		ASIN: "B002V1OF70", Region: "us", Runtime: time.Hour,
		BrandIntro: 2043 * time.Millisecond, BrandOutro: 5061 * time.Millisecond, Accurate: true,
		Chapters: []service.Chapter{{Start: 0, End: time.Hour, Title: "Chapter 1"}},
	}, nil)

	result := call(t, ChapterTools(svc), "get_audible_chapters", map[string]any{"asin": "B002V1OF70"})

	assertJSON(t, `{
		"untrusted":true,"source":"audible",
		"asin":"B002V1OF70","region":"us","runtime":"1h 0m","runtimeSeconds":3600,"accurate":true,
		"brandIntroSeconds":2.043,"brandOutroSeconds":5.061,
		"chapters":[{"start":0,"end":3600,"startTime":"0:00:00","title":"Chapter 1"}]
	}`, result)
}

func TestGetAudibleChapters_Error(t *testing.T) {
	svc := NewMockChapterService(t)
	svc.EXPECT().AudibleChapters(mock.Anything, "B000000000", "de").Return(service.AudibleChapters{}, errBoom)

	result := call(t, ChapterTools(svc), "get_audible_chapters", map[string]any{"asin": "B000000000", "region": "de"})

	assertToolError(t, "failed to get Audible chapters: ABS API 500: boom", result)
}

// change is a save result with one chapter replaced by two.
func change() service.ChapterChange {
	return service.ChapterChange{
		Updated:  true,
		Previous: []service.Chapter{{Start: 0, End: time.Hour, Title: "Chapter 1"}},
		Saved: []service.Chapter{
			{Start: 0, End: 600500 * time.Millisecond, Title: "Opening"},
			{Start: 600500 * time.Millisecond, End: time.Hour, Title: "One"},
		},
	}
}

const changeJSON = `{
	"updated":true,
	"previous":[{"start":0,"end":3600,"startTime":"0:00:00","title":"Chapter 1"}],
	"chapters":[
		{"start":0,"end":600.5,"startTime":"0:00:00","title":"Opening"},
		{"start":600.5,"end":3600,"startTime":"0:10:00","title":"One"}
	]
}`

func TestSetChapters(t *testing.T) {
	svc := NewMockChapterService(t)
	svc.EXPECT().Set(mock.Anything, "item-1", []service.ChapterInput{
		{Start: 0, Title: "Opening"},
		{Start: 600500 * time.Millisecond, Title: "One"},
	}).Return(change(), nil)

	result := call(t, ChapterTools(svc), "set_chapters", map[string]any{
		"itemId": "item-1",
		"chapters": []any{
			map[string]any{"start": 0.0, "title": "Opening"},
			map[string]any{"start": 600.5, "title": "One"},
		},
	})

	assertJSON(t, changeJSON, result)
}

func TestSetChapters_EmptyList(t *testing.T) {
	svc := NewMockChapterService(t)
	svc.EXPECT().Set(mock.Anything, "item-1", []service.ChapterInput{}).Return(service.ChapterChange{
		Updated: true, Previous: []service.Chapter{{Start: 0, End: time.Hour, Title: "Chapter 1"}},
		Saved: []service.Chapter{},
	}, nil)

	result := call(t, ChapterTools(svc), "set_chapters", map[string]any{"itemId": "item-1", "chapters": []any{}})

	assertJSON(t, `{
		"updated":true,
		"previous":[{"start":0,"end":3600,"startTime":"0:00:00","title":"Chapter 1"}],
		"chapters":[]
	}`, result)
}

func TestSetChapters_BadArguments(t *testing.T) {
	tests := []struct {
		name     string
		chapters any
		want     string
	}{
		{"missing", nil, "missing required parameter: chapters"},
		{"negative start", []any{map[string]any{"start": -5.0, "title": "A"}}, "chapter 1: start must be between 0 and 1000000000 seconds"},
		{"huge start", []any{map[string]any{"start": 1e12, "title": "A"}}, "chapter 1: start must be between 0 and 1000000000 seconds"},
		{"second chapter out of range", []any{map[string]any{"start": 0.0, "title": "A"}, map[string]any{"start": -1.0, "title": "B"}},
			"chapter 2: start must be between 0 and 1000000000 seconds"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := map[string]any{"itemId": "item-1"}
			if tt.chapters != nil {
				args["chapters"] = tt.chapters
			}

			result := call(t, ChapterTools(NewMockChapterService(t)), "set_chapters", args)

			assertToolError(t, tt.want, result)
		})
	}
}

func TestSetChapters_ServiceError(t *testing.T) {
	tests := []struct {
		err  error
		want string
	}{
		{&service.ChapterError{Chapter: 2, Reason: "has no title"}, "failed to save chapters: chapter 2 has no title"},
		{errBoom, "failed to save chapters: ABS API 500: boom"},
	}
	for _, tt := range tests {
		svc := NewMockChapterService(t)
		svc.EXPECT().Set(mock.Anything, "item-1", mock.Anything).Return(service.ChapterChange{}, tt.err)

		result := call(t, ChapterTools(svc), "set_chapters", map[string]any{
			"itemId": "item-1", "chapters": []any{map[string]any{"start": 0.0, "title": "A"}},
		})

		assertToolError(t, tt.want, result)
	}
}

func TestRenameChapters(t *testing.T) {
	svc := NewMockChapterService(t)
	svc.EXPECT().Rename(mock.Anything, "item-1", []string{"Opening", "One"}).Return(change(), nil)

	result := call(t, ChapterTools(svc), "rename_chapters", map[string]any{
		"itemId": "item-1", "titles": []any{"Opening", "One"},
	})

	assertJSON(t, changeJSON, result)
}

func TestRenameChapters_Error(t *testing.T) {
	svc := NewMockChapterService(t)
	svc.EXPECT().Rename(mock.Anything, "item-1", []string{"A"}).Return(service.ChapterChange{}, errBoom)

	result := call(t, ChapterTools(svc), "rename_chapters", map[string]any{"itemId": "item-1", "titles": []any{"A"}})

	assertToolError(t, "failed to rename chapters: ABS API 500: boom", result)
}

// TestUntrustedResults_StartWithTheMarker checks that the three tools whose
// results come from third-party sites say so before anything else.
func TestUntrustedResults_StartWithTheMarker(t *testing.T) {
	metadata := NewMockMetadataService(t)
	metadata.EXPECT().SearchBooks(mock.Anything, "li_1", "fantlab", "", "", "").Return(service.MetadataSearch{Provider: "fantlab"}, nil)
	chapters := NewMockChapterService(t)
	chapters.EXPECT().SearchAudible(mock.Anything, "li_1", "", "", "").Return(service.AudibleSearch{}, nil)
	chapters.EXPECT().AudibleChapters(mock.Anything, "B002V1OF70", "").Return(service.AudibleChapters{}, nil)

	results := map[string]*mcp.CallToolResult{
		`{"untrusted":true,"source":"fantlab",`: call(t, MetadataTools(metadata), "search_book_metadata", map[string]any{"itemId": "li_1", "provider": "fantlab"}),
		`{"untrusted":true,"source":"audible",`: call(t, ChapterTools(chapters), "search_audible", map[string]any{"itemId": "li_1"}),
	}
	for prefix, result := range results {
		assert.True(t, strings.HasPrefix(resultText(result), prefix), "%s does not start with %s", resultText(result), prefix)
	}
	result := call(t, ChapterTools(chapters), "get_audible_chapters", map[string]any{"asin": "B002V1OF70"})
	assert.True(t, strings.HasPrefix(resultText(result), `{"untrusted":true,"source":"audible",`), resultText(result))
}

func TestSetChapters_DescriptionSaysUndoCanBeRefused(t *testing.T) {
	tool := findTool(ChapterTools(nil), "set_chapters")

	assert.Contains(t, tool.Tool.Description, "to undo, call again with them; titles these checks refuse can't be restored.")
}

func TestDetectChapterBreaks(t *testing.T) {
	expected := 0.9
	svc := NewMockChapterService(t)
	svc.EXPECT().DetectBreaks(mock.Anything, service.BreaksRequest{
		ItemID: "item-1", From: 0, To: 30 * time.Minute, Radius: 3 * time.Minute,
		MinPause: 1500 * time.Millisecond, NoiseDB: -35, Count: 18,
	}).Return(service.ChapterBreaks{
		ID: "item-1", Title: "Конец вечности", Duration: 34797777352 * time.Microsecond,
		Scanned:  []service.Span{{From: 0, To: 30 * time.Minute}},
		Next:     &service.Span{From: 1770 * time.Second, To: 3570 * time.Second},
		MinPause: 1500 * time.Millisecond, NoiseDB: -35,
		Pauses: []service.Pause{
			{Start: 1645450 * time.Millisecond, End: 1649530 * time.Millisecond, File: 7, FileName: "c007.mp3"},
			{Start: 1077110 * time.Millisecond, End: 1079640 * time.Millisecond, File: 5, FileName: "c005.mp3", Edge: service.EdgeBetweenFiles},
			{Start: 1660000 * time.Millisecond, End: 1662004 * time.Millisecond, File: 7, FileName: "c007.mp3", Edge: service.EdgeFileEnd},
		},
		Candidates: []service.Candidate{
			{Start: 1649030 * time.Millisecond, Score: 4080 * time.Millisecond, Pauses: 1},
			{Start: 1079140 * time.Millisecond, Score: 2530 * time.Millisecond, Pauses: 1, Edge: service.EdgeBetweenFiles},
		},
		ExpectedInScan: &expected,
		Note:           "count is for the whole book: about 0.9 chapter starts are expected in this part; pick them from candidates",
	}, nil)

	result := call(t, ChapterTools(svc), "detect_chapter_breaks", map[string]any{"itemId": "item-1", "from": 0.0, "to": 1800.0, "count": 18.0})

	assertJSON(t, `{
		"itemId":"item-1","title":"Конец вечности","duration":"9h 39m","durationSeconds":34797.777352,
		"scanned":[{"from":0,"to":1800,"fromTime":"0:00:00","toTime":"0:30:00"}],"scannedSeconds":1800,
		"next":{"from":1770,"to":3570,"fromTime":"0:29:30","toTime":"0:59:30"},
		"minPause":1.5,"noiseDb":-35,
		"pauses":[
			{"start":1645.45,"end":1649.53,"length":4.08,"startTime":"0:27:25","file":7,"fileName":"c007.mp3"},
			{"start":1077.11,"end":1079.64,"length":2.53,"startTime":"0:17:57","file":5,"fileName":"c005.mp3","edge":"between files"},
			{"start":1660,"end":1662,"length":2,"startTime":"0:27:40","file":7,"fileName":"c007.mp3","edge":"file end"}
		],
		"pausesTotal":3,
		"candidates":[
			{"start":1649.03,"startTime":"0:27:29","score":4.08,"pauses":1},
			{"start":1079.14,"startTime":"0:17:59","score":2.53,"pauses":1,"edge":"between files"}
		],
		"expectedInScan":0.9,
		"note":"count is for the whole book: about 0.9 chapter starts are expected in this part; pick them from candidates"
	}`, result)
}

func TestDetectChapterBreaks_SuggestedForAWholeBook(t *testing.T) {
	svc := NewMockChapterService(t)
	svc.EXPECT().DetectBreaks(mock.Anything, mock.Anything).Return(service.ChapterBreaks{
		Duration: 20 * time.Minute, Scanned: []service.Span{{From: 0, To: 20 * time.Minute}},
		Candidates: []service.Candidate{{Start: 600 * time.Second, Score: 4 * time.Second, Pauses: 2}},
		Suggested:  []time.Duration{0, 600 * time.Second},
		Note:       "found fewer pauses than chapters: try a lower minPause or a higher noiseDb",
	}, nil)

	result := call(t, ChapterTools(svc), "detect_chapter_breaks", map[string]any{"itemId": "item-1", "count": 3.0})

	text := resultText(result)
	assert.Contains(t, text, `"candidates":[{"start":600,"startTime":"0:10:00","score":4,"pauses":2}]`)
	assert.Contains(t, text, `"suggested":[{"start":0,"startTime":"0:00:00"},{"start":600,"startTime":"0:10:00"}]`)
	assert.Contains(t, text, `"note":"found fewer pauses than chapters: try a lower minPause or a higher noiseDb"`)
	assert.NotContains(t, text, `"expectedInScan"`)
}

func TestDetectChapterBreaks_TimesAndClockAgree(t *testing.T) {
	svc := NewMockChapterService(t)
	svc.EXPECT().DetectBreaks(mock.Anything, mock.Anything).Return(service.ChapterBreaks{
		Duration: time.Minute, Scanned: []service.Span{{From: 0, To: time.Minute}},
		Pauses: []service.Pause{{Start: 19999955 * time.Microsecond, End: 23000068 * time.Microsecond, File: 1}},
	}, nil)

	result := call(t, ChapterTools(svc), "detect_chapter_breaks", map[string]any{"itemId": "item-1"})

	text := resultText(result)
	assert.Contains(t, text, `"start":20,"end":23,"length":3,"startTime":"0:00:20"`, "19.999955 s is 20 s, and 0:00:20")
	assert.Contains(t, text, `"candidates":[]`, "candidates are always there")
	assert.NotContains(t, text, `"suggested"`, "no suggestions without count")
	assert.NotContains(t, text, `"expectedInScan"`)
	assert.NotContains(t, text, `"note"`)
	assert.NotContains(t, text, `"next"`, "no next part at the end of the book")
	assert.NotContains(t, text, `"stoppedEarly"`, "a scan that ran to its end")
	assert.NotContains(t, text, `"edge"`, "a pause inside a file has no edge")
}

func TestDetectChapterBreaks_ListsTheLongest200AndTheStrongest20(t *testing.T) {
	pauses := make([]service.Pause, 250)
	for i := range pauses {
		start := time.Duration(i) * time.Minute
		pauses[i] = service.Pause{Start: start, End: start + time.Duration(300-i)*10*time.Millisecond, File: 1}
	}
	svc := NewMockChapterService(t)
	candidates := make([]service.Candidate, 30)
	for i := range candidates {
		candidates[i] = service.Candidate{Start: time.Duration(i) * time.Minute, Score: time.Duration(30-i) * time.Second, Pauses: 1}
	}
	svc.EXPECT().DetectBreaks(mock.Anything, mock.Anything).Return(service.ChapterBreaks{Duration: 5 * time.Hour, Pauses: pauses, Candidates: candidates}, nil)

	result := call(t, ChapterTools(svc), "detect_chapter_breaks", map[string]any{"itemId": "item-1"})

	var out chapterBreaksOutput
	require.NoError(t, json.Unmarshal([]byte(resultText(result)), &out))
	assert.Len(t, out.Pauses, 200)
	assert.Equal(t, 250, out.PausesTotal)
	require.Len(t, out.Candidates, 20, "the strongest 20 candidates")
	assert.InDelta(t, 30.0, out.Candidates[0].Score, 0.001)
	assert.InDelta(t, 11.0, out.Candidates[19].Score, 0.001)
	assert.InDelta(t, 3.0, out.Pauses[0].Length, 0.001)
	assert.InDelta(t, 1.01, out.Pauses[199].Length, 0.001)
}

func TestDetectChapterBreaks_AroundOrFromAndTo(t *testing.T) {
	for _, args := range []map[string]any{
		{"itemId": "item-1", "around": []any{600.0}, "from": 0.0},
		{"itemId": "item-1", "around": []any{600.0}, "to": 3600.0},
	} {
		// The mock expects no call: the handler answers itself.
		result := call(t, ChapterTools(NewMockChapterService(t)), "detect_chapter_breaks", args)

		assertToolError(t, "give around or from and to, not both", result)
	}
}

func TestDetectChapterBreaks_Errors(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"no ffmpeg, verbatim", service.ErrNoFFmpeg, "detect_chapter_breaks needs ffmpeg, which wasn't found: install it " +
			"(macOS: brew install ffmpeg; Debian or Ubuntu: sudo apt install ffmpeg), " +
			"or set AUDIOBOOKSHELF_MCP_FFMPEG to its path, then restart the app."},
		{"over the limit, verbatim", &service.ScanLimitError{Asked: 4*time.Hour + 500*time.Millisecond},
			"scan at most 30 minutes of audio per call (this call asks for 4:00:01): " +
				"call again with from and to for the next part, or pass around with predicted chapter starts"},
		{"anything else", errBoom, "failed to detect chapter breaks: ABS API 500: boom"},
		{"a refused token", fmt.Errorf("reading the audio from Audiobookshelf: %w",
			&abs.StatusError{StatusCode: http.StatusUnauthorized, Body: "Unauthorized"}),
			"failed to detect chapter breaks: reading the audio from Audiobookshelf: ABS API 401: Unauthorized\n" + tokenRefusedHint},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := NewMockChapterService(t)
			svc.EXPECT().DetectBreaks(mock.Anything, mock.Anything).Return(service.ChapterBreaks{}, tt.err)

			result := call(t, ChapterTools(svc), "detect_chapter_breaks", map[string]any{"itemId": "item-1"})

			assertToolError(t, tt.want, result)
		})
	}
}

func TestDetectChapterBreaks_DescriptionSaysHowToUseIt(t *testing.T) {
	desc := findTool(ChapterTools(nil), "detect_chapter_breaks").Tool.Description
	for _, want := range []string{
		"ffmpeg", "writes nothing", "pauses longer before a new chapter",
		"pauses lists the longest 200 pauses",
		"A candidate with pauses 2 or more, two long pauses close together with the heading spoken between them, is strong evidence of a chapter break.",
		"The first 10 s of the book give no candidate",
		"Candidates come for each part you scan; across parts, the strongest candidates are the chapter breaks.",
		"get_audible_chapters", "set_chapters only after the user agrees",
		"a scan of the whole book then has suggested chapter starts", "expectedInScan",
		"One call scans at most 30 minutes of audio.", "from and to", "around", "count is not used then",
		"Scan a long book one part at a time, 30 minutes each, starting at 0.",
		"A call also stops after about 25 seconds, with stoppedEarly, and says where to continue in next, so a slow connection simply takes more parts.",
		"After each part, show the user the candidates for that part.",
		"Once the user agrees, write that part's chapters with set_chapters",
		"send every chapter outside the part unchanged, from get_chapters, and replace only the ones inside it",
		"Then continue with next",
		"makes one candidate that starts on the heading",
		"may only be where the files were cut", "noiseDb (say -45)", "(say -30)",
	} {
		assert.Contains(t, desc, want)
	}
}

// callWithProgress calls detect_chapter_breaks over the protocol, with the
// progress token when it is set, and returns the progress notifications the
// client got.
func callWithProgress(t *testing.T, svc ChapterService, token any) (*mcp.CallToolResult, []*mcp.ProgressNotificationParams) {
	t.Helper()
	var (
		mu  sync.Mutex
		got []*mcp.ProgressNotificationParams
	)
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, &mcp.ClientOptions{
		ProgressNotificationHandler: func(_ context.Context, req *mcp.ProgressNotificationClientRequest) {
			mu.Lock()
			defer mu.Unlock()
			got = append(got, req.Params)
		},
	})
	st, ct := mcp.NewInMemoryTransports()
	_, err := NewServer(Services{Chapters: svc}, Options{Toolsets: []string{"chapters"}}).Connect(t.Context(), st, nil)
	require.NoError(t, err)
	cs, err := client.Connect(t.Context(), ct, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })

	params := &mcp.CallToolParams{Name: "detect_chapter_breaks", Arguments: map[string]any{"itemId": "item-1"}}
	if token != nil {
		params.SetProgressToken(token)
	}
	result, err := cs.CallTool(t.Context(), params)
	require.NoError(t, err)
	if token != nil {
		require.Eventually(t, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(got) == 2
		}, 5*time.Second, 10*time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	return result, slices.Clone(got)
}

// reportTwice is a DetectBreaks that reports 12 minutes and then the hour.
func reportTwice(_ context.Context, r service.BreaksRequest) {
	if r.Progress != nil {
		r.Progress(12*time.Minute, time.Hour)
		r.Progress(time.Hour, time.Hour)
	}
}

func TestDetectChapterBreaks_ReportsProgressWhenAsked(t *testing.T) {
	svc := NewMockChapterService(t)
	svc.EXPECT().DetectBreaks(mock.Anything, mock.MatchedBy(func(r service.BreaksRequest) bool { return r.Progress != nil })).
		Run(reportTwice).Return(service.ChapterBreaks{ID: "item-1"}, nil)

	result, got := callWithProgress(t, svc, "scan-1")

	require.False(t, result.IsError, resultText(result))
	assert.Equal(t, []*mcp.ProgressNotificationParams{
		{ProgressToken: "scan-1", Progress: 720, Total: 3600, Message: "scanned 0:12:00 of 1:00:00"},
		{ProgressToken: "scan-1", Progress: 3600, Total: 3600, Message: "scanned 1:00:00 of 1:00:00"},
	}, got)
}

func TestDetectChapterBreaks_NoProgressWithoutAToken(t *testing.T) {
	svc := NewMockChapterService(t)
	svc.EXPECT().DetectBreaks(mock.Anything, mock.MatchedBy(func(r service.BreaksRequest) bool { return r.Progress == nil })).
		Run(reportTwice).Return(service.ChapterBreaks{ID: "item-1"}, nil)

	result, got := callWithProgress(t, svc, nil)

	require.False(t, result.IsError, resultText(result))
	assert.Empty(t, got)
}

func TestDetectChapterBreaks_AroundAndRadiusSayWhatTheyScan(t *testing.T) {
	props := findTool(ChapterTools(nil), "detect_chapter_breaks").Tool.InputSchema.(*jsonschema.Schema).Properties

	assert.True(t, strings.HasPrefix(props["around"].Description, "Book times in seconds to scan around instead of a range, up to 60; "+
		"each scans 2 × radius, and all of them together at most 30 minutes, so 5 times at the default radius of 180 or 60 at 15"),
		props["around"].Description)
	assert.Contains(t, props["radius"].Description, "Seconds scanned on each side")
}

func TestDetectChapterBreaks_StoppedEarly(t *testing.T) {
	svc := NewMockChapterService(t)
	svc.EXPECT().DetectBreaks(mock.Anything, mock.Anything).Return(service.ChapterBreaks{
		Duration: 10 * time.Hour, Scanned: []service.Span{{From: 0, To: 723 * time.Second}},
		Next:         &service.Span{From: 693 * time.Second, To: 2493 * time.Second},
		StoppedEarly: true,
		Note:         "stopped after 25 seconds at 0:12:03 to stay inside the app's time limit: continue with next",
	}, nil)

	result := call(t, ChapterTools(svc), "detect_chapter_breaks", map[string]any{"itemId": "item-1", "to": 1800.0})

	text := resultText(result)
	assert.Contains(t, text, `"scannedSeconds":723,"next":{"from":693,"to":2493,"fromTime":"0:11:33","toTime":"0:41:33"},"stoppedEarly":true`)
	assert.Contains(t, text, `"note":"stopped after 25 seconds at 0:12:03 to stay inside the app's time limit: continue with next"`)
}
