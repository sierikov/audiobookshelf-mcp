package service

import (
	"bytes"
	"image"
	"io"
	"log"
	"log/slog"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/sierikov/audiobookshelf-mcp/internal/abs"
)

// logBuffer is a bytes.Buffer that the goroutines of previews may write while
// the test reads it.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// captureLogs sends slog's default logger to a buffer for the test, and puts
// back what it changed: slog.SetDefault also points the standard log package
// at the new handler, so its writer and flags are restored too.
func captureLogs(t *testing.T) *logBuffer {
	t.Helper()
	var logs logBuffer
	previous, writer, flags := slog.Default(), log.Writer(), log.Flags()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() {
		slog.SetDefault(previous)
		log.SetOutput(writer)
		log.SetFlags(flags)
	})
	return &logs
}

// decoderPanic is a panic value of a type of its own, whose text is secret.
type decoderPanic struct{ secret string }

func (p decoderPanic) Error() string { return p.secret }

// panicMagic starts the images of a format whose decoder always panics, which
// stands for a decoder that a malformed image brings down.
const panicMagic = "PANICIMG"

func init() {
	image.RegisterFormat("panicking", panicMagic,
		func(io.Reader) (image.Image, error) { panic(decoderPanic{secret: "decoder-secret-text"}) },
		func(io.Reader) (image.Config, error) { return image.Config{Width: 8, Height: 8}, nil })
}

// assertPanicLogged checks that logs hold the panic of a preview as it is
// logged: that it happened, the type of the value and the stack, and none of
// the value's text.
func assertPanicLogged(t *testing.T, logs *logBuffer) {
	t.Helper()
	logged := logs.String()
	assert.Contains(t, logged, "image preview panicked")
	assert.Contains(t, logged, "service.decoderPanic", "the type of the panic value is logged")
	assert.Contains(t, logged, "goroutine", "the stack is logged")
	assert.NotContains(t, logged, "decoder-secret-text", "the panic value's text is not logged")
}

func TestFind_APreviewThatPanicsIsThatCandidatesProblem(t *testing.T) {
	logs := captureLogs(t)
	urls := coverURLs(3)
	svc := NewCovers(coversAPI(t, "google", urls), fetchesEvery(t, urls, nil), "https://abs.example")
	svc.preview = func(img abs.Image) (abs.Image, error) {
		if bytes.Contains(img.Data, []byte(urls[1])) {
			panic(decoderPanic{secret: "decoder-secret-text"})
		}
		return preview(img)
	}

	got, err := svc.Find(t.Context(), "li_1", "google", "", "")

	require.NoError(t, err, "the search survives, and so does the process")
	require.Len(t, got.Candidates, 3)
	for _, i := range []int{0, 2} {
		assert.Equal(t, urls[i], got.Candidates[i].URL)
		assert.NotNil(t, got.Candidates[i].Image, "the other candidates arrive")
		assert.Empty(t, got.Candidates[i].Problem)
	}
	assert.Equal(t, urls[1], got.Candidates[1].URL)
	assert.Nil(t, got.Candidates[1].Image)
	assert.Equal(t, "not an image", got.Candidates[1].Problem)
	assert.Equal(t, &solarisCover, got.Current)
	assertPanicLogged(t, logs)
}

// The same through the real preview, with a decoder that panics: the recover
// covers the decoding itself, not only a replaced function.
func TestFind_ADecoderThatPanicsIsThatCandidatesProblem(t *testing.T) {
	logs := captureLogs(t)
	urls := coverURLs(2)
	fetch := NewMockImageFetcher(t)
	fetch.EXPECT().Fetch(mock.Anything, urls[0]).Return(abs.Image{Data: []byte(panicMagic + " a malformed image"), MIMEType: "image/jpeg"}, nil)
	fetch.EXPECT().Fetch(mock.Anything, urls[1]).Return(imageOf(urls[1]), nil)

	got, err := NewCovers(coversAPI(t, "google", urls), fetch, "https://abs.example").Find(t.Context(), "li_1", "google", "", "")

	require.NoError(t, err)
	require.Len(t, got.Candidates, 2)
	assert.Nil(t, got.Candidates[0].Image)
	assert.Equal(t, "not an image", got.Candidates[0].Problem)
	assert.NotNil(t, got.Candidates[1].Image)
	assert.Empty(t, got.Candidates[1].Problem)
	assertPanicLogged(t, logs)
}

func TestShow_APreviewThatPanicsIsThatCandidatesProblem(t *testing.T) {
	logs := captureLogs(t)
	urls := coverURLs(2)
	api := NewMockCoversAPI(t)
	api.EXPECT().Item(mock.Anything, "li_1").Return(solaris(), nil)
	api.EXPECT().ItemCover(mock.Anything, "li_1", CurrentCoverWidth).Return(solarisCover, nil)
	svc := NewCovers(api, fetchesEvery(t, urls, nil), "https://abs.example")
	svc.preview = func(img abs.Image) (abs.Image, error) {
		if bytes.Contains(img.Data, []byte(urls[0])) {
			panic(decoderPanic{secret: "decoder-secret-text"})
		}
		return preview(img)
	}

	got, err := svc.Show(t.Context(), "li_1", urls)

	require.NoError(t, err)
	require.Len(t, got.Candidates, 2)
	assert.Equal(t, "not an image", got.Candidates[0].Problem)
	assert.NotNil(t, got.Candidates[1].Image)
	assertPanicLogged(t, logs)
}

func TestGenerate_APreviewThatPanicsIsThatCoversProblem(t *testing.T) {
	logs := captureLogs(t)
	model, _ := modelAnswering(t, makes)
	art := NewCoverArt(hollyAPI(t, 1), model)
	art.preview = func(img abs.Image) (abs.Image, error) {
		if bytes.Equal(img.Data, madeImage(2).Data) {
			panic(decoderPanic{secret: "decoder-secret-text"})
		}
		return preview(img)
	}

	got, err := art.Generate(t.Context(), GenerateRequest{Covers: coversIn("li_1", 1, 2, 3), TitleText: true})

	require.NoError(t, err, "the call survives, and so does the process")
	require.Len(t, got.Covers, 3)
	for _, i := range []int{0, 2} {
		assert.Empty(t, got.Covers[i].Problem)
		assert.Regexp(t, `^gen_[0-9a-f]{16}$`, got.Covers[i].ImageID, "the other covers arrive")
		assert.NotNil(t, got.Covers[i].Preview)
	}
	assert.Equal(t, "not an image", got.Covers[1].Problem)
	assert.Empty(t, got.Covers[1].ImageID, "a cover that was not seen is not kept to be set")
	assert.Nil(t, got.Covers[1].Preview)
	assert.Equal(t, 3, got.Spent.Images, "it was made, and paid for")
	assertPanicLogged(t, logs)
}

func TestGenerate_ADecoderThatPanicsIsThatCoversProblem(t *testing.T) {
	logs := captureLogs(t)
	model, _ := modelAnswering(t, makes)
	var calls int
	var mu sync.Mutex
	art := NewCoverArt(hollyAPI(t, 1), model)
	decode := art.preview
	art.preview = func(img abs.Image) (abs.Image, error) {
		mu.Lock()
		calls++
		first := calls == 1
		mu.Unlock()
		if first {
			img = abs.Image{Data: []byte(panicMagic + " a malformed image"), MIMEType: "image/png"}
		}
		return decode(img)
	}

	got, err := art.Generate(t.Context(), GenerateRequest{Covers: coversIn("li_1", 1, 2), TitleText: true})

	require.NoError(t, err)
	problems := 0
	for _, c := range got.Covers {
		if c.Problem != "" {
			problems++
			assert.Equal(t, "not an image", c.Problem)
		} else {
			assert.NotNil(t, c.Preview)
		}
	}
	assert.Equal(t, 1, problems, "one cover is the problem, the other arrives")
	assertPanicLogged(t, logs)
}

func TestClean_APreviewOfTheCurrentCoverThatPanicsStopsBeforeAnySpend(t *testing.T) {
	logs := captureLogs(t)
	api := NewMockCoverArtAPI(t)
	api.EXPECT().Item(mock.Anything, "li_1").Return(promptItem(), nil).Once()
	api.EXPECT().ItemCover(mock.Anything, "li_1", 2048).Return(hollyCover, nil).Once()
	art := NewCoverArt(api, NewMockImageModel(t)) // a call to the model would fail the test
	art.preview = func(abs.Image) (abs.Image, error) { panic(decoderPanic{secret: "decoder-secret-text"}) }

	_, err := art.Clean(t.Context(), CleanRequest{ItemID: "li_1", Instructions: "remove the label"})

	require.EqualError(t, err, "item li_1: the current cover can't be shown: not an image")
	assertPanicLogged(t, logs)
}
