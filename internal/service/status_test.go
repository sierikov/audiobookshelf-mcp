package service

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/sierikov/audiobookshelf-mcp/internal/abs"
	"github.com/sierikov/audiobookshelf-mcp/internal/gemini"
)

func TestAPIStatus(t *testing.T) {
	forbidden := &abs.StatusError{StatusCode: http.StatusForbidden, Body: "Forbidden"}
	tests := []struct {
		name string
		err  error
		want int
	}{
		{"an Audiobookshelf answer", forbidden, http.StatusForbidden},
		{"one wrapped once", fmt.Errorf("setting the cover of item li_1: %w", forbidden), http.StatusForbidden},
		{"one wrapped deeper", fmt.Errorf("a: %w", errors.Join(errors.New("b"), fmt.Errorf("c: %w", forbidden))), http.StatusForbidden},
		{"another status", &abs.StatusError{StatusCode: http.StatusUnauthorized}, http.StatusUnauthorized},
		{"a redirect is not a status error", &abs.RedirectError{StatusCode: http.StatusFound}, 0},
		{"Gemini's answer is not Audiobookshelf's", &gemini.StatusError{Code: http.StatusUnauthorized}, 0},
		{"an error without an answer", errors.New("request failed"), 0},
		{"no error", nil, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, APIStatus(tt.err))
		})
	}
}

func TestNotFoundError(t *testing.T) {
	answer := &abs.StatusError{StatusCode: http.StatusNotFound, Body: "Not Found"}
	tests := []struct {
		kind IDKind
		want string
	}{
		{KindItem, `Audiobookshelf has no item with id "li_9"`},
		{KindLibrary, `Audiobookshelf has no library with id "li_9"`},
		{KindSeries, `Audiobookshelf has no series with id "li_9"`},
		{KindAuthor, `Audiobookshelf has no author with id "li_9"`},
		{KindProgress, "no progress for this book"},
	}
	for _, tt := range tests {
		t.Run(string(tt.kind), func(t *testing.T) {
			err := notFound(answer, tt.kind, "li_9")

			require.EqualError(t, err, tt.want)
			assert.Equal(t, http.StatusNotFound, APIStatus(err), "the answer is still there")
		})
	}
	t.Run("another status stays as it is", func(t *testing.T) {
		forbidden := &abs.StatusError{StatusCode: http.StatusForbidden}

		assert.Same(t, forbidden, notFound(forbidden, KindItem, "li_9"))
	})
	t.Run("no error stays none", func(t *testing.T) {
		assert.NoError(t, notFound(nil, KindItem, "li_9"))
	})
}

// TestReadsByID_SayWhatWasNotFound: every read that takes an id turns
// Audiobookshelf's 404 into a [*NotFoundError] that names the id and its kind.
func TestReadsByID_SayWhatWasNotFound(t *testing.T) {
	answer := &abs.StatusError{StatusCode: http.StatusNotFound, Body: "Not Found"}
	tests := []struct {
		name string
		read func(t *testing.T) error
		kind IDKind
	}{
		{"get an item", func(t *testing.T) error {
			t.Helper()
			api := NewMockItemsAPI(t)
			api.EXPECT().Item(mock.Anything, "x_9").Return(abs.LibraryItem{}, answer)
			_, err := NewItems(api).Get(t.Context(), "x_9")
			return err
		}, KindItem},
		{"search a library", func(t *testing.T) error {
			t.Helper()
			api := NewMockLibrariesAPI(t)
			api.EXPECT().SearchLibrary(mock.Anything, "x_9", "dune", 10).Return(abs.SearchResults{}, answer)
			_, err := NewLibraries(api).Search(t.Context(), "x_9", "dune", 10)
			return err
		}, KindLibrary},
		{"list a library's items", func(t *testing.T) error {
			t.Helper()
			api := NewMockLibrariesAPI(t)
			api.EXPECT().LibraryItems(mock.Anything, "x_9", abs.Page{Limit: 5}, "").Return(abs.ItemsPage{}, answer)
			_, err := NewLibraries(api).Items(t.Context(), "x_9", Page{Limit: 5}, "")
			return err
		}, KindLibrary},
		{"list a library's series", func(t *testing.T) error {
			t.Helper()
			api := NewMockBrowseAPI(t)
			api.EXPECT().LibrarySeries(mock.Anything, "x_9", abs.Page{Limit: 5}).Return(abs.SeriesPage{}, answer)
			_, err := NewBrowse(api).ListSeries(t.Context(), "x_9", Page{Limit: 5})
			return err
		}, KindLibrary},
		{"list a library's collections", func(t *testing.T) error {
			t.Helper()
			api := NewMockBrowseAPI(t)
			api.EXPECT().LibraryCollections(mock.Anything, "x_9", abs.Page{Limit: 5}).Return(abs.CollectionsPage{}, answer)
			_, err := NewBrowse(api).Collections(t.Context(), "x_9", Page{Limit: 5})
			return err
		}, KindLibrary},
		{"get a series", func(t *testing.T) error {
			t.Helper()
			api := NewMockBrowseAPI(t)
			api.EXPECT().Series(mock.Anything, "x_9").Return(abs.Series{}, answer)
			_, err := NewBrowse(api).Series(t.Context(), "x_9")
			return err
		}, KindSeries},
		{"get an author", func(t *testing.T) error {
			t.Helper()
			api := NewMockBrowseAPI(t)
			api.EXPECT().Author(mock.Anything, "x_9").Return(abs.Author{}, answer)
			_, err := NewBrowse(api).Author(t.Context(), "x_9")
			return err
		}, KindAuthor},
		{"get progress", func(t *testing.T) error {
			t.Helper()
			api := NewMockPlaybackAPI(t)
			api.EXPECT().Progress(mock.Anything, "x_9", "").Return(abs.MediaProgress{}, answer)
			_, err := NewPlayback(api).Progress(t.Context(), "x_9", "")
			return err
		}, KindProgress},
		{"get chapters", func(t *testing.T) error {
			t.Helper()
			api := NewMockChaptersAPI(t)
			api.EXPECT().Item(mock.Anything, "x_9").Return(abs.LibraryItem{}, answer)
			_, err := NewChapters(api).Get(t.Context(), "x_9")
			return err
		}, KindItem},
		{"survey a library", func(t *testing.T) error {
			t.Helper()
			api := NewMockMetadataAPI(t)
			api.EXPECT().LibraryItems(mock.Anything, "x_9", abs.Page{}, "").Return(abs.ItemsPage{}, answer)
			_, err := NewMetadata(api).Overview(t.Context(), "x_9")
			return err
		}, KindLibrary},
		{"search book metadata", func(t *testing.T) error {
			t.Helper()
			api := NewMockMetadataAPI(t)
			api.EXPECT().Item(mock.Anything, "x_9").Return(abs.LibraryItem{}, answer)
			_, err := NewMetadata(api).SearchBooks(t.Context(), "x_9", "google", "", "", "")
			return err
		}, KindItem},
		{"search covers", func(t *testing.T) error {
			t.Helper()
			api := NewMockCoversAPI(t)
			api.EXPECT().Item(mock.Anything, "x_9").Return(abs.LibraryItem{}, answer)
			_, err := NewCovers(api, NewMockImageFetcher(t), "https://abs.example").Find(t.Context(), "x_9", "google", "", "")
			return err
		}, KindItem},
		{"set a cover", func(t *testing.T) error {
			t.Helper()
			api := NewMockCoversAPI(t)
			api.EXPECT().Item(mock.Anything, "x_9").Return(abs.LibraryItem{}, answer)
			_, err := NewCovers(api, NewMockImageFetcher(t), "https://abs.example").Set(t.Context(), "x_9", "https://img.example/1.jpg")
			return err
		}, KindItem},
		{"get a cover prompt", func(t *testing.T) error {
			t.Helper()
			api := NewMockCoversAPI(t)
			api.EXPECT().Item(mock.Anything, "x_9").Return(abs.LibraryItem{}, answer)
			_, err := NewCovers(api, NewMockImageFetcher(t), "https://abs.example").Prompt(t.Context(), PromptRequest{ItemID: "x_9", Style: "noir"})
			return err
		}, KindItem},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.read(t)

			nf, ok := errors.AsType[*NotFoundError](err)
			require.True(t, ok, "got %v", err)
			assert.Equal(t, tt.kind, nf.Kind)
			assert.Equal(t, "x_9", nf.ID)
		})
	}
}
