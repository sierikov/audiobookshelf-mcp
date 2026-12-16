package tools

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/sierikov/audiobookshelf-mcp/internal/service"
)

// ChapterTools returns the tools in the chapters toolset.
func ChapterTools(svc ChapterService) []ServerTool {
	return []ServerTool{
		getChapters(svc),
		searchAudible(svc),
		getAudibleChapters(svc),
		detectChapterBreaks(svc),
		setChapters(svc),
		renameChapters(svc),
	}
}

// maxChapterStart is the latest chapter start accepted, in seconds; anything
// beyond is a mistake, and would not fit a time.Duration.
const maxChapterStart = 1_000_000_000

func itemIDSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Description: "Library item ID of the audiobook"}
}

func regionSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: enumOf(service.AudibleRegions()), Description: "Audible store region (default us)"}
}

type chapterOutput struct {
	Start     float64 `json:"start"`
	End       float64 `json:"end"`
	StartTime string  `json:"startTime"`
	Title     string  `json:"title"`
}

func toChapterOutputs(cs []service.Chapter) []chapterOutput {
	out := make([]chapterOutput, 0, len(cs))
	for _, c := range cs {
		out = append(out, chapterOutput{
			Start:     c.Start.Seconds(),
			End:       c.End.Seconds(),
			StartTime: FormatClock(c.Start),
			Title:     c.Title,
		})
	}
	return out
}

type fileOutput struct {
	Index     int     `json:"index"`
	Filename  string  `json:"filename"`
	Start     float64 `json:"start"`
	Duration  float64 `json:"duration"`
	StartTime string  `json:"startTime"`
}

type bookChaptersOutput struct {
	ID              string          `json:"id"`
	Title           string          `json:"title"`
	Author          string          `json:"author"`
	ASIN            string          `json:"asin,omitempty"`
	Duration        string          `json:"duration"`
	DurationSeconds float64         `json:"durationSeconds"`
	Chapters        []chapterOutput `json:"chapters"`
	Files           []fileOutput    `json:"files"`
}

func getChapters(svc ChapterService) ServerTool {
	var out output[bookChaptersOutput]
	return ServerTool{
		Toolset: metaChapters,
		Tool: mcp.Tool{
			Name:        "get_chapters",
			Title:       "Get chapters",
			Description: "Get an audiobook's chapters, total duration and audio files. Times are in seconds. Files are listed for context only; they are rarely chapters.",
			Annotations: readAnnotations(),
			InputSchema: &jsonschema.Schema{
				Type:       "object",
				Properties: map[string]*jsonschema.Schema{"itemId": itemIDSchema()},
				Required:   []string{"itemId"},
			},
			OutputSchema: out.schema(),
		},
		Handler: func(ctx context.Context, req *mcp.CallToolRequest, args map[string]any) (*mcp.CallToolResult, error) {
			itemID, err := RequiredParam[string](args, "itemId")
			if err != nil {
				return errResult(err.Error())
			}

			b, err := svc.Get(ctx, itemID)
			if err != nil {
				return failure(ctx, "failed to get chapters: ", err)
			}

			files := make([]fileOutput, 0, len(b.Files))
			for _, f := range b.Files {
				files = append(files, fileOutput{
					Index:     f.Index,
					Filename:  f.Filename,
					Start:     f.Start.Seconds(),
					Duration:  f.Duration.Seconds(),
					StartTime: FormatClock(f.Start),
				})
			}
			return out.result(bookChaptersOutput{
				ID:              b.ID,
				Title:           b.Title,
				Author:          b.Author,
				ASIN:            b.ASIN,
				Duration:        FormatDuration(b.Duration),
				DurationSeconds: b.Duration.Seconds(),
				Chapters:        toChapterOutputs(b.Chapters),
				Files:           files,
			})
		},
	}
}

type bookRefOutput struct {
	ID              string  `json:"id"`
	Title           string  `json:"title"`
	Author          string  `json:"author"`
	Duration        string  `json:"duration"`
	DurationSeconds float64 `json:"durationSeconds"`
}

type candidateOutput struct {
	ASIN               string   `json:"asin"`
	Title              string   `json:"title"`
	Subtitle           string   `json:"subtitle,omitempty"`
	Author             string   `json:"author"`
	Narrator           string   `json:"narrator,omitempty"`
	Language           string   `json:"language,omitempty"`
	Abridged           bool     `json:"abridged"`
	Runtime            string   `json:"runtime"`
	RuntimeDiffMinutes int      `json:"runtimeDiffMinutes"`
	MatchConfidence    *float64 `json:"matchConfidence,omitempty"`
}

// sourceAudible is the source of the untrusted results that come from Audible.
const sourceAudible = "audible"

// audibleSearchOutput starts with the untrusted marker: its candidates come
// from Audible.
type audibleSearchOutput struct {
	Untrusted  bool              `json:"untrusted"`
	Source     string            `json:"source"`
	Book       bookRefOutput     `json:"book"`
	Region     string            `json:"region"`
	Candidates []candidateOutput `json:"candidates"`
}

func toCandidates(ms []service.AudibleMatch) []candidateOutput {
	out := make([]candidateOutput, 0, len(ms))
	for _, m := range ms {
		out = append(out, candidateOutput{
			ASIN:               m.ASIN,
			Title:              m.Title,
			Subtitle:           m.Subtitle,
			Author:             m.Author,
			Narrator:           m.Narrator,
			Language:           m.Language,
			Abridged:           m.Abridged,
			Runtime:            FormatDuration(m.Runtime),
			RuntimeDiffMinutes: int(math.Round(m.RuntimeDiff.Minutes())),
			MatchConfidence:    m.MatchConfidence,
		})
	}
	return out
}

func searchAudible(svc ChapterService) ServerTool {
	var out output[audibleSearchOutput]
	return ServerTool{
		Toolset: metaChapters,
		Tool: mcp.Tool{
			Name:        "search_audible",
			Title:       "Search Audible",
			Description: "Search Audible for editions of an audiobook, closest runtime first. Pick the unabridged edition in the right language whose runtime matches the book. If none does, retry with another spelling of the author (Audible often uses initials) or another region.",
			Annotations: openWorldReadAnnotations(),
			InputSchema: &jsonschema.Schema{
				Type: "object",
				Properties: map[string]*jsonschema.Schema{
					"itemId": itemIDSchema(),
					"region": regionSchema(),
					"title":  {Type: "string", Description: "Title to search for (default: the book's title)"},
					"author": {Type: "string", Description: "Author to search for (default: the book's author)"},
				},
				Required: []string{"itemId"},
			},
			OutputSchema: out.schema(),
		},
		Handler: func(ctx context.Context, req *mcp.CallToolRequest, args map[string]any) (*mcp.CallToolResult, error) {
			itemID, err := RequiredParam[string](args, "itemId")
			if err != nil {
				return errResult(err.Error())
			}
			region, _ := OptionalParam[string](args, "region")
			title, _ := OptionalParam[string](args, "title")
			author, _ := OptionalParam[string](args, "author")

			res, err := svc.SearchAudible(ctx, itemID, region, title, author)
			if err != nil {
				return failure(ctx, "Audible search failed: ", err)
			}

			return out.result(audibleSearchOutput{
				Untrusted: true,
				Source:    sourceAudible,
				Book: bookRefOutput{
					ID:              res.Book.ID,
					Title:           res.Book.Title,
					Author:          res.Book.Author,
					Duration:        FormatDuration(res.Book.Duration),
					DurationSeconds: res.Book.Duration.Seconds(),
				},
				Region:     res.Region,
				Candidates: toCandidates(res.Matches),
			})
		},
	}
}

// audibleChaptersOutput starts with the untrusted marker: its chapters come
// from Audible.
type audibleChaptersOutput struct {
	Untrusted         bool            `json:"untrusted"`
	Source            string          `json:"source"`
	ASIN              string          `json:"asin"`
	Region            string          `json:"region"`
	Runtime           string          `json:"runtime"`
	RuntimeSeconds    float64         `json:"runtimeSeconds"`
	Accurate          bool            `json:"accurate"`
	BrandIntroSeconds float64         `json:"brandIntroSeconds"`
	BrandOutroSeconds float64         `json:"brandOutroSeconds"`
	Chapters          []chapterOutput `json:"chapters"`
}

func getAudibleChapters(svc ChapterService) ServerTool {
	var out output[audibleChaptersOutput]
	return ServerTool{
		Toolset: metaChapters,
		Tool: mcp.Tool{
			Name:        "get_audible_chapters",
			Title:       "Get Audible chapters",
			Description: "Get Audible's chapter list for an edition by ASIN and region. Times are in seconds. Compare with the book before saving: if runtimeSeconds differs from the book's duration, or the chapters sit a constant few seconds off the book's own (often brandIntroSeconds), shift every start by that offset before set_chapters.",
			Annotations: openWorldReadAnnotations(),
			InputSchema: &jsonschema.Schema{
				Type: "object",
				Properties: map[string]*jsonschema.Schema{
					"asin":   {Type: "string", Description: "Audible ASIN of the edition"},
					"region": regionSchema(),
				},
				Required: []string{"asin"},
			},
			OutputSchema: out.schema(),
		},
		Handler: func(ctx context.Context, req *mcp.CallToolRequest, args map[string]any) (*mcp.CallToolResult, error) {
			asin, err := RequiredParam[string](args, "asin")
			if err != nil {
				return errResult(err.Error())
			}
			region, _ := OptionalParam[string](args, "region")

			ac, err := svc.AudibleChapters(ctx, asin, region)
			if err != nil {
				return failure(ctx, "failed to get Audible chapters: ", err)
			}

			return out.result(audibleChaptersOutput{
				Untrusted:         true,
				Source:            sourceAudible,
				ASIN:              ac.ASIN,
				Region:            ac.Region,
				Runtime:           FormatDuration(ac.Runtime),
				RuntimeSeconds:    ac.Runtime.Seconds(),
				Accurate:          ac.Accurate,
				BrandIntroSeconds: ac.BrandIntro.Seconds(),
				BrandOutroSeconds: ac.BrandOutro.Seconds(),
				Chapters:          toChapterOutputs(ac.Chapters),
			})
		},
	}
}

// The most pauses and candidates a detect_chapter_breaks result lists.
const (
	maxPausesShown     = 200
	maxCandidatesShown = 20
)

// detectChapterBreaksDescription tells the model what detect_chapter_breaks
// does and how to use what it finds.
const detectChapterBreaksDescription = "Find the pauses in an audiobook's audio, and the likely chapter starts they make. " +
	"A narrator nearly always pauses longer before a new chapter, and often reads the chapter heading between two long pauses. " +
	"It reads the audio from Audiobookshelf with ffmpeg, which must be installed where this server runs, and writes nothing. " +
	"Times are in seconds on the book's timeline. " +
	"pauses lists the longest 200 pauses, longest first; pausesTotal counts them all. " +
	"candidates are the likely chapter starts, strongest first: a long pause, with the pauses nearly as long within 20 s of it, " +
	"makes one candidate that starts on the heading, and its score is that longest pause. " +
	"A candidate with pauses 2 or more, two long pauses close together with the heading spoken between them, is strong evidence of a chapter break. " +
	"Candidates come for each part you scan; across parts, the strongest candidates are the chapter breaks. " +
	"The first 10 s of the book give no candidate: the book's start is chapter 1 anyway. " +
	"Compare the candidates with the book's real chapter count and titles, from a table of contents or get_audible_chapters, " +
	"and save chapters with set_chapters only after the user agrees. " +
	"Give count, the number of chapters the book should have: a scan of the whole book then has suggested chapter starts, " +
	"and a scan of a part has expectedInScan, about how many chapter starts that part holds. " +
	"One call scans at most 30 minutes of audio. " +
	"A call also stops after about 25 seconds, with stoppedEarly, and says where to continue in next, " +
	"so a slow connection simply takes more parts. " +
	"Scan a long book one part at a time, 30 minutes each, starting at 0. " +
	"After each part, show the user the candidates for that part. " +
	"Once the user agrees, write that part's chapters with set_chapters: it replaces the whole list, " +
	"so send every chapter outside the part unchanged, from get_chapters, and replace only the ones inside it. " +
	"Then continue with next, the part to scan after this one, which the result gives until the end of the book. " +
	"Instead of from and to, you can pass around with the times where you expect chapters to start, such as Audible's chapter starts; " +
	"count is not used then. " +
	"A pause or candidate with an edge sits at the start or end of an audio file, and may only be where the files were cut. " +
	"Lower noiseDb (say -45) for a quiet recording, or raise it (say -30) when background music fills the pauses."

type scannedOutput struct {
	From     float64 `json:"from"`
	To       float64 `json:"to"`
	FromTime string  `json:"fromTime"`
	ToTime   string  `json:"toTime"`
}

type pauseOutput struct {
	Start     float64 `json:"start"`
	End       float64 `json:"end"`
	Length    float64 `json:"length"`
	StartTime string  `json:"startTime"`
	File      int     `json:"file"`
	FileName  string  `json:"fileName"`
	Edge      string  `json:"edge,omitempty"`
}

type candidateStartOutput struct {
	Start     float64 `json:"start"`
	StartTime string  `json:"startTime"`
	Score     float64 `json:"score"`
	Pauses    int     `json:"pauses"`
	Edge      string  `json:"edge,omitempty"`
}

type suggestedOutput struct {
	Start     float64 `json:"start"`
	StartTime string  `json:"startTime"`
}

type chapterBreaksOutput struct {
	ItemID          string                 `json:"itemId"`
	Title           string                 `json:"title"`
	Duration        string                 `json:"duration"`
	DurationSeconds float64                `json:"durationSeconds"`
	Scanned         []scannedOutput        `json:"scanned"`
	ScannedSeconds  float64                `json:"scannedSeconds"`
	Next            *scannedOutput         `json:"next,omitzero"`
	StoppedEarly    bool                   `json:"stoppedEarly,omitempty"`
	MinPause        float64                `json:"minPause"`
	NoiseDB         float64                `json:"noiseDb"`
	Pauses          []pauseOutput          `json:"pauses"`
	PausesTotal     int                    `json:"pausesTotal"`
	Candidates      []candidateStartOutput `json:"candidates"`
	Suggested       []suggestedOutput      `json:"suggested,omitempty"`
	ExpectedInScan  *float64               `json:"expectedInScan,omitempty"`
	Note            string                 `json:"note,omitempty"`
}

// bookTimeSchema describes a time on a book's timeline, in seconds.
func bookTimeSchema(description string) *jsonschema.Schema {
	return &jsonschema.Schema{Type: "number", Description: description, Minimum: new(0.0), Maximum: new(float64(maxChapterStart))}
}

func detectChapterBreaks(svc ChapterService) ServerTool {
	var out output[chapterBreaksOutput]
	return ServerTool{
		Toolset: metaChapters,
		Tool: mcp.Tool{
			Name:        "detect_chapter_breaks",
			Title:       "Find chapter breaks in the audio",
			Description: detectChapterBreaksDescription,
			Annotations: readAnnotations(),
			InputSchema: &jsonschema.Schema{
				Type: "object",
				Properties: map[string]*jsonschema.Schema{
					"itemId": itemIDSchema(),
					"from":   bookTimeSchema("Start of the part to scan, in seconds (default 0)"),
					"to": {Type: "number", Description: "End of the part to scan, in seconds (default: the end of the book)",
						ExclusiveMinimum: new(0.0), Maximum: new(float64(maxChapterStart))},
					"around": {
						Type:        "array",
						Description: "Book times in seconds to scan around instead of a range, up to 60; each scans 2 × radius, and all of them together at most 30 minutes, so 5 times at the default radius of 180 or 60 at 15. Give around or from and to, not both.",
						Items:       bookTimeSchema("A time on the book's timeline, in seconds"),
						MinItems:    new(1),
						MaxItems:    new(service.MaxAround),
					},
					"radius": {Type: "number", Description: "Seconds scanned on each side of each around time, 10 to 600 (default 180)",
						Minimum: new(10.0), Maximum: new(600.0)},
					"minPause": {Type: "number", Description: "Shortest pause to report, in seconds, 0.3 to 10 (default 1.5)",
						Minimum: new(0.3), Maximum: new(10.0)},
					"noiseDb": {Type: "number", Description: "Level in dB at or below which the audio counts as silence, -70 to -10 (default -35)",
						Minimum: new(-70.0), Maximum: new(-10.0)},
					"count": {Type: "integer", Description: "The number of chapters the book should have, 1 to 500: a scan of the whole book then suggests that many chapter starts, and a scan of a part says how many to expect in it",
						Minimum: new(1.0), Maximum: new(500.0)},
				},
				Required: []string{"itemId"},
			},
			OutputSchema: out.schema(),
		},
		Handler: func(ctx context.Context, req *mcp.CallToolRequest, args map[string]any) (*mcp.CallToolResult, error) {
			r, err := breaksRequest(args)
			if err != nil {
				return errResult(err.Error())
			}

			r.Progress = progressReporter(ctx, req)
			res, err := svc.DetectBreaks(ctx, r)
			if _, limit := errors.AsType[*service.ScanLimitError](err); limit || errors.Is(err, service.ErrNoFFmpeg) {
				return errResult(err.Error())
			}
			if err != nil {
				return failure(ctx, "failed to detect chapter breaks: ", err)
			}
			return out.result(toChapterBreaksOutput(res))
		},
	}
}

// progressReporter returns a function that tells the client how much audio a
// scan has read, as notifications/progress in seconds, or nil when the call
// carries no progress token. Some clients wait longer for a call that
// reports progress. A notification that can't be sent is dropped.
func progressReporter(ctx context.Context, req *mcp.CallToolRequest) func(scanned, total time.Duration) {
	if req == nil || req.Params == nil || req.Session == nil {
		return nil
	}
	token := req.Params.GetProgressToken()
	if token == nil {
		return nil
	}
	return func(scanned, total time.Duration) {
		_ = req.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
			ProgressToken: token,
			Progress:      roundSeconds(scanned),
			Total:         roundSeconds(total),
			Message:       "scanned " + FormatClock(scanned) + " of " + FormatClock(total),
		})
	}
}

// breaksRequest reads the arguments of detect_chapter_breaks, with their
// defaults. around and from or to together are an error.
func breaksRequest(args map[string]any) (service.BreaksRequest, error) {
	itemID, err := RequiredParam[string](args, "itemId")
	if err != nil {
		return service.BreaksRequest{}, err
	}
	around, hasAround := OptionalParam[[]any](args, "around")
	_, hasFrom := args["from"]
	_, hasTo := args["to"]
	if hasAround && (hasFrom || hasTo) {
		return service.BreaksRequest{}, errors.New("give around or from and to, not both")
	}
	r := service.BreaksRequest{
		ItemID:   itemID,
		From:     secondsParam(args, "from", 0),
		To:       secondsParam(args, "to", 0),
		Radius:   secondsParam(args, "radius", service.DefaultBreakRadius),
		MinPause: secondsParam(args, "minPause", service.DefaultMinPause),
		NoiseDB:  floatParam(args, "noiseDb", service.DefaultNoiseDB),
		Count:    OptionalIntParam(args, "count", 0),
	}
	for _, t := range around {
		v, _ := t.(float64)
		r.Around = append(r.Around, toDuration(v))
	}
	return r, nil
}

// floatParam returns the named number, or def when it is absent.
func floatParam(args map[string]any, name string, def float64) float64 {
	if v, ok := OptionalParam[float64](args, name); ok {
		return v
	}
	return def
}

// secondsParam returns the named number of seconds as a duration, or def
// when it is absent.
func secondsParam(args map[string]any, name string, def time.Duration) time.Duration {
	if v, ok := OptionalParam[float64](args, name); ok {
		return toDuration(v)
	}
	return def
}

// toDuration converts seconds to a duration, to the nanosecond.
func toDuration(seconds float64) time.Duration {
	return time.Duration(math.Round(seconds * float64(time.Second)))
}

// hundredths rounds a duration to hundredths of a second, as
// detect_chapter_breaks gives its times, so that the seconds and the h:mm:ss
// of a time agree.
func hundredths(d time.Duration) time.Duration {
	return d.Round(10 * time.Millisecond)
}

// roundSeconds returns a duration in seconds, rounded to hundredths.
func roundSeconds(d time.Duration) float64 {
	return math.Round(d.Seconds()*100) / 100
}

// toScannedOutput returns a span of the book as from and to, in seconds and
// as h:mm:ss.
func toScannedOutput(s service.Span) scannedOutput {
	return scannedOutput{
		From: roundSeconds(s.From), To: roundSeconds(s.To), FromTime: FormatClock(hundredths(s.From)), ToTime: FormatClock(hundredths(s.To)),
	}
}

func toChapterBreaksOutput(b service.ChapterBreaks) chapterBreaksOutput {
	scanned := make([]scannedOutput, 0, len(b.Scanned))
	var total time.Duration
	for _, s := range b.Scanned {
		total += s.Length()
		scanned = append(scanned, toScannedOutput(s))
	}
	var next *scannedOutput
	if b.Next != nil {
		next = new(toScannedOutput(*b.Next))
	}
	pauses := make([]pauseOutput, 0, min(len(b.Pauses), maxPausesShown))
	for _, p := range b.Pauses[:min(len(b.Pauses), maxPausesShown)] {
		pauses = append(pauses, pauseOutput{
			Start: roundSeconds(p.Start), End: roundSeconds(p.End), Length: roundSeconds(p.Length()), StartTime: FormatClock(hundredths(p.Start)),
			File: p.File, FileName: p.FileName, Edge: string(p.Edge),
		})
	}
	candidates := make([]candidateStartOutput, 0, min(len(b.Candidates), maxCandidatesShown))
	for _, c := range b.Candidates[:min(len(b.Candidates), maxCandidatesShown)] {
		candidates = append(candidates, candidateStartOutput{
			Start: roundSeconds(c.Start), StartTime: FormatClock(hundredths(c.Start)), Score: roundSeconds(c.Score), Pauses: c.Pauses,
			Edge: string(c.Edge),
		})
	}
	suggested := make([]suggestedOutput, 0, len(b.Suggested)) // empty unless suggested, and left out
	for _, start := range b.Suggested {
		suggested = append(suggested, suggestedOutput{Start: roundSeconds(start), StartTime: FormatClock(hundredths(start))})
	}
	return chapterBreaksOutput{
		ItemID:          b.ID,
		Title:           b.Title,
		Duration:        FormatDuration(b.Duration),
		DurationSeconds: b.Duration.Seconds(),
		Scanned:         scanned,
		ScannedSeconds:  roundSeconds(total),
		Next:            next,
		StoppedEarly:    b.StoppedEarly,
		MinPause:        b.MinPause.Seconds(),
		NoiseDB:         b.NoiseDB,
		Pauses:          pauses,
		PausesTotal:     len(b.Pauses),
		Candidates:      candidates,
		Suggested:       suggested,
		ExpectedInScan:  b.ExpectedInScan,
		Note:            b.Note,
	}
}

type changeOutput struct {
	Updated  bool            `json:"updated"`
	Previous []chapterOutput `json:"previous"`
	Chapters []chapterOutput `json:"chapters"`
}

func toChangeOutput(c service.ChapterChange) changeOutput {
	return changeOutput{
		Updated:  c.Updated,
		Previous: toChapterOutputs(c.Previous),
		Chapters: toChapterOutputs(c.Saved),
	}
}

func setChapters(svc ChapterService) ServerTool {
	var out output[changeOutput]
	return ServerTool{
		Toolset: metaChapters,
		Tool: mcp.Tool{
			Name:        "set_chapters",
			Title:       "Set chapters",
			Description: "Replace ALL chapters of an audiobook. Titles are plain text, at most 200 characters; markup (< or >), control and invisible characters are refused, except in a title equal to the one the chapter at that position already has. Show the user the complete list and get their confirmation before calling. Returns the previous chapters; to undo, call again with them; titles these checks refuse can't be restored.",
			Annotations: destructiveWriteAnnotations(),
			InputSchema: &jsonschema.Schema{
				Type: "object",
				Properties: map[string]*jsonschema.Schema{
					"itemId": itemIDSchema(),
					"chapters": {
						Type:        "array",
						Description: "The complete new chapter list, in order. Each chapter ends where the next starts; the last ends with the book. An empty list removes all chapters.",
						Items: &jsonschema.Schema{
							Type: "object",
							Properties: map[string]*jsonschema.Schema{
								"start": {Type: "number", Description: "Start in seconds from the beginning of the book; the first chapter starts at 0"},
								"title": {Type: "string", Description: "Chapter title, plain text, at most 200 characters"},
							},
							Required: []string{"start", "title"},
						},
					},
				},
				Required: []string{"itemId", "chapters"},
			},
			OutputSchema: out.schema(),
		},
		Handler: func(ctx context.Context, req *mcp.CallToolRequest, args map[string]any) (*mcp.CallToolResult, error) {
			itemID, err := RequiredParam[string](args, "itemId")
			if err != nil {
				return errResult(err.Error())
			}
			raw, err := RequiredParam[[]any](args, "chapters")
			if err != nil {
				return errResult(err.Error())
			}
			chapters, err := parseChapterInputs(raw)
			if err != nil {
				return errResult(err.Error())
			}

			change, err := svc.Set(ctx, itemID, chapters)
			if err != nil {
				return failure(ctx, "failed to save chapters: ", err)
			}
			return out.result(toChangeOutput(change))
		},
	}
}

func renameChapters(svc ChapterService) ServerTool {
	var out output[changeOutput]
	return ServerTool{
		Toolset: metaChapters,
		Tool: mcp.Tool{
			Name:        "rename_chapters",
			Title:       "Rename chapters",
			Description: "Rename an audiobook's chapters, keeping every timestamp. Pass one title per existing chapter, in order. New titles are plain text, at most 200 characters; markup (< or >), control and invisible characters are refused, while a title left as it is passes unchanged. Show the user the new titles and get their confirmation before calling.",
			Annotations: destructiveWriteAnnotations(),
			InputSchema: &jsonschema.Schema{
				Type: "object",
				Properties: map[string]*jsonschema.Schema{
					"itemId": itemIDSchema(),
					"titles": {
						Type:        "array",
						Description: "New titles, one per existing chapter, in order; plain text, at most 200 characters",
						Items:       &jsonschema.Schema{Type: "string"},
					},
				},
				Required: []string{"itemId", "titles"},
			},
			OutputSchema: out.schema(),
		},
		Handler: func(ctx context.Context, req *mcp.CallToolRequest, args map[string]any) (*mcp.CallToolResult, error) {
			itemID, err := RequiredParam[string](args, "itemId")
			if err != nil {
				return errResult(err.Error())
			}
			titles, err := requiredStrings(args, "titles")
			if err != nil {
				return errResult(err.Error())
			}

			change, err := svc.Rename(ctx, itemID, titles)
			if err != nil {
				return failure(ctx, "failed to rename chapters: ", err)
			}
			return out.result(toChangeOutput(change))
		},
	}
}

// parseChapterInputs reads the set_chapters list: objects with a start in
// seconds and a title. The schema has checked their shape; the range of start
// is checked here. Chapters are numbered from 1 in errors.
func parseChapterInputs(raw []any) ([]service.ChapterInput, error) {
	out := make([]service.ChapterInput, 0, len(raw))
	for i, item := range raw {
		obj, _ := item.(map[string]any)
		start, _ := obj["start"].(float64)
		if !(start >= 0 && start <= maxChapterStart) {
			return nil, fmt.Errorf("chapter %d: start must be between 0 and %d seconds", i+1, maxChapterStart)
		}
		title, _ := obj["title"].(string)
		out = append(out, service.ChapterInput{Start: time.Duration(math.Round(start * float64(time.Second))), Title: title})
	}
	return out, nil
}
