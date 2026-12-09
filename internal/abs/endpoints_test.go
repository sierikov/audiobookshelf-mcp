package abs_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sierikov/audiobookshelf-mcp/internal/abs"
	"github.com/sierikov/audiobookshelf-mcp/internal/abs/abstest"
)

func newClient(t *testing.T, routes map[string]any) (*abs.Client, *abstest.Server) {
	t.Helper()
	srv := abstest.NewServer(t, routes)
	return abs.NewClient(srv.URL, abstest.Token), srv
}

func query(srv *abstest.Server) url.Values {
	return srv.LastRequest().URL.Query()
}

func TestLibraries(t *testing.T) {
	c, _ := newClient(t, map[string]any{"/api/libraries": map[string]any{
		"libraries": []any{abstest.Library("lib-1", "Audiobooks", "book")},
	}})

	libs, err := c.Libraries(context.Background())

	require.NoError(t, err)
	assert.Equal(t, []abs.Library{{ID: "lib-1", Name: "Audiobooks", MediaType: "book"}}, libs)
}

func TestSearchLibrary(t *testing.T) {
	c, srv := newClient(t, map[string]any{"/api/libraries/lib-1/search": map[string]any{
		"book":    []any{abstest.SearchBookHit("item-1", "Dune", "Frank Herbert", 60)},
		"authors": []any{map[string]any{"id": "a-1", "name": "Frank Herbert"}},
	}})

	res, err := c.SearchLibrary(context.Background(), "lib-1", "dune", 10)

	require.NoError(t, err)
	assert.Equal(t, url.Values{"q": {"dune"}, "limit": {"10"}}, query(srv))
	require.Len(t, res.Book, 1)
	assert.Equal(t, "item-1", res.Book[0].LibraryItem.ID)
	assert.Equal(t, []abs.SearchAuthorHit{{ID: "a-1", Name: "Frank Herbert"}}, res.Authors)
}

func TestLibraryItems(t *testing.T) {
	c, srv := newClient(t, map[string]any{"/api/libraries/lib-1/items": map[string]any{
		"results": []any{abstest.BookItem("item-1", "Dune", "Frank Herbert", 60)},
		"total":   7,
		"page":    2,
	}})

	page, err := c.LibraryItems(context.Background(), "lib-1", abs.Page{Limit: 5, Page: 2}, "media.metadata.title")

	require.NoError(t, err)
	assert.Equal(t, url.Values{"limit": {"5"}, "page": {"2"}, "sort": {"media.metadata.title"}}, query(srv))
	assert.Equal(t, 7, page.Total)
	assert.Equal(t, 2, page.Page)
	require.Len(t, page.Results, 1)
	assert.Equal(t, "item-1", page.Results[0].ID)
}

func TestLibraryItems_OmitsEmptySort(t *testing.T) {
	c, srv := newClient(t, map[string]any{"/api/libraries/lib-1/items": map[string]any{"results": []any{}}})

	_, err := c.LibraryItems(context.Background(), "lib-1", abs.Page{Limit: 20}, "")

	require.NoError(t, err)
	assert.Equal(t, url.Values{"limit": {"20"}, "page": {"0"}}, query(srv))
}

func TestItem(t *testing.T) {
	c, srv := newClient(t, map[string]any{"/api/items/item-1": abstest.BookItem("item-1", "Dune", "Frank Herbert", 60)})

	item, err := c.Item(context.Background(), "item-1")

	require.NoError(t, err)
	assert.Equal(t, url.Values{"expanded": {"1"}}, query(srv))
	assert.Equal(t, "item-1", item.ID)
	book, err := item.AsBook()
	require.NoError(t, err)
	assert.Equal(t, "Dune", book.Metadata.Title)
}

func TestItemsInProgress(t *testing.T) {
	c, srv := newClient(t, map[string]any{"/api/me/items-in-progress": map[string]any{
		"libraryItems": []any{abstest.PodcastItem("pod-1", "Hardcore History", "Dan Carlin", 68)},
	}})

	items, err := c.ItemsInProgress(context.Background(), 25)

	require.NoError(t, err)
	assert.Equal(t, url.Values{"limit": {"25"}}, query(srv))
	require.Len(t, items, 1)
	assert.Equal(t, abs.MediaTypePodcast, items[0].MediaType)
}

func TestProgress(t *testing.T) {
	c, _ := newClient(t, map[string]any{
		"/api/me/progress/item-1":      abstest.Progress("p-1", "item-1", 100, 0.5, 50, false),
		"/api/me/progress/item-1/ep-1": abstest.Progress("p-2", "item-1", 100, 1, 100, true),
	})

	prog, err := c.Progress(context.Background(), "item-1", "")
	require.NoError(t, err)
	assert.Equal(t, "p-1", prog.ID)
	assert.InDelta(t, 0.5, prog.Progress, 0)
	assert.Equal(t, int64(1668586015691), prog.LastUpdate)

	prog, err = c.Progress(context.Background(), "item-1", "ep-1")
	require.NoError(t, err)
	assert.Equal(t, "p-2", prog.ID)
	assert.True(t, prog.IsFinished)
}

func TestListeningStats(t *testing.T) {
	c, _ := newClient(t, map[string]any{"/api/me/listening-stats": map[string]any{
		"totalTime": 3660.0,
		"today":     1800.0,
		"dayOfWeek": map[string]any{"Sunday": 3600.0},
	}})

	stats, err := c.ListeningStats(context.Background())

	require.NoError(t, err)
	assert.InDelta(t, 3660.0, stats.TotalTime, 0)
	assert.InDelta(t, 1800.0, stats.Today, 0)
	assert.Equal(t, map[string]float64{"Sunday": 3600}, stats.DayOfWeek)
}

func TestListeningSessions(t *testing.T) {
	c, srv := newClient(t, map[string]any{"/api/me/listening-sessions": map[string]any{
		"sessions": []any{abstest.Session("s-1", "item-1", "Dune", "Frank Herbert", 60, 1707350400000)},
		"total":    3,
	}})

	page, err := c.ListeningSessions(context.Background(), 25)

	require.NoError(t, err)
	assert.Equal(t, url.Values{"itemsPerPage": {"25"}}, query(srv))
	assert.Equal(t, 3, page.Total)
	require.Len(t, page.Sessions, 1)
	assert.Equal(t, "Dune", page.Sessions[0].DisplayTitle)
}

func TestLibrarySeries(t *testing.T) {
	c, srv := newClient(t, map[string]any{"/api/libraries/lib-1/series": map[string]any{
		"results": []any{map[string]any{"id": "s-1", "name": "Dune", "books": []any{abstest.BookItem("b1", "Dune", "Frank Herbert", 60)}}},
		"total":   1,
	}})

	page, err := c.LibrarySeries(context.Background(), "lib-1", abs.Page{Limit: 20, Page: 1})

	require.NoError(t, err)
	assert.Equal(t, url.Values{"limit": {"20"}, "page": {"1"}}, query(srv))
	assert.Equal(t, 1, page.Total)
	require.Len(t, page.Results, 1)
	assert.Equal(t, "Dune", page.Results[0].Name)
	assert.Len(t, page.Results[0].Books, 1)
}

func TestSeries(t *testing.T) {
	c, _ := newClient(t, map[string]any{"/api/series/s-1": map[string]any{
		"id": "s-1", "name": "Dune", "description": "Spice",
		"books": []any{abstest.BookItem("b1", "Dune", "Frank Herbert", 60)},
	}})

	series, err := c.Series(context.Background(), "s-1")

	require.NoError(t, err)
	assert.Equal(t, "Spice", series.Description)
	assert.Len(t, series.Books, 1)
}

func TestAuthor(t *testing.T) {
	// The shape of GET /api/authors/:id?include=items,series: the minified
	// items, and the same items grouped by series, each with its one series.
	c, srv := newClient(t, map[string]any{"/api/authors/a-1": map[string]any{
		"id": "a-1", "name": "Terry Pratchett",
		"libraryItems": []any{
			abstest.BookItem("b1", "Nation", "Terry Pratchett", 18000),
			abstest.BookItem("b2", "Guards! Guards!", "Terry Pratchett", 21600),
		},
		"series": []any{map[string]any{
			"id": "s-1", "name": "Discworld",
			"items": []any{abstest.BookItemFull("b2", map[string]any{
				"title":  "Guards! Guards!",
				"series": map[string]any{"id": "s-1", "name": "Discworld", "sequence": "8"},
			}, 21600)},
		}},
	}})

	author, err := c.Author(context.Background(), "a-1")

	require.NoError(t, err)
	assert.Equal(t, url.Values{"include": {"items,series"}}, query(srv), "the books are asked for with include, which is the API's parameter")
	assert.Equal(t, "Terry Pratchett", author.Name)
	require.Len(t, author.LibraryItems, 2)
	assert.Equal(t, "b1", author.LibraryItems[0].ID)
	require.Len(t, author.Series, 1)
	assert.Equal(t, "Discworld", author.Series[0].Name)
	require.Len(t, author.Series[0].Items, 1)
	grouped, err := author.Series[0].Items[0].AsBook()
	require.NoError(t, err)
	assert.Equal(t, abs.FlexSeries{{ID: "s-1", Name: "Discworld", Sequence: "8"}}, grouped.Metadata.Series)
}

func TestAuthor_ListOfItemsIsTheDifferenceBetweenNoBooksAndNotSent(t *testing.T) {
	tests := []struct {
		name      string
		response  map[string]any
		wantItems bool
	}{
		{"an empty list is an author without books", map[string]any{"id": "a-1", "name": "Nobody", "libraryItems": []any{}}, true},
		{"no list says the server did not send the books", map[string]any{"id": "a-1", "name": "Nobody"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := newClient(t, map[string]any{"/api/authors/a-1": tt.response})

			author, err := c.Author(context.Background(), "a-1")

			require.NoError(t, err)
			assert.Equal(t, tt.wantItems, author.LibraryItems != nil)
			assert.Empty(t, author.LibraryItems)
		})
	}
}

func TestLibraryCollections(t *testing.T) {
	c, srv := newClient(t, map[string]any{"/api/libraries/lib-1/collections": map[string]any{
		"results": []any{map[string]any{"id": "c-1", "name": "Favorites", "description": "Best", "books": []any{}}},
		"total":   1,
	}})

	page, err := c.LibraryCollections(context.Background(), "lib-1", abs.Page{Limit: 20})

	require.NoError(t, err)
	assert.Equal(t, url.Values{"limit": {"20"}, "page": {"0"}}, query(srv))
	assert.Equal(t, 1, page.Total)
	require.Len(t, page.Results, 1)
	assert.Equal(t, "Best", page.Results[0].Description)
}

func TestLibraryItem_AsBookAndAsPodcast(t *testing.T) {
	c, _ := newClient(t, map[string]any{"/api/items/pod-1": abstest.PodcastItem("pod-1", "Hardcore History", "Dan Carlin", 68)})
	item, err := c.Item(context.Background(), "pod-1")
	require.NoError(t, err)

	_, err = item.AsBook()
	require.EqualError(t, err, "item pod-1 is not a book (mediaType=podcast)")

	pod, err := item.AsPodcast()
	require.NoError(t, err)
	assert.Equal(t, 68, pod.NumEpisodes)
}

func TestItem_DecodesChaptersTracksAndASIN(t *testing.T) {
	c, _ := newClient(t, map[string]any{"/api/items/item-1": abstest.BookWithChapters(
		"item-1", "Dune", "Frank Herbert", "B002V1OF70", 3600,
		[]any{abstest.Chapter(0, 0, 600, "Opening")},
		[]any{abstest.Track(1, "m001.mp3", 0, 3600)},
	)})

	item, err := c.Item(t.Context(), "item-1")

	require.NoError(t, err)
	book, err := item.AsBook()
	require.NoError(t, err)
	assert.Equal(t, "B002V1OF70", book.Metadata.ASIN)
	assert.Equal(t, []abs.Chapter{{ID: 0, Start: 0, End: 600, Title: "Opening"}}, book.Chapters)
	assert.Equal(t, []abs.AudioTrack{{Index: 1, Title: "m001.mp3", StartOffset: 0, Duration: 3600}}, book.Tracks)
}

func TestItem_DecodesTheTrackContentURL(t *testing.T) {
	c, _ := newClient(t, map[string]any{"/api/items/item-1": abstest.BookWithChapters(
		"item-1", "Dune", "Frank Herbert", "", 3600, nil,
		[]any{abstest.AudioTrack(1, "m001.mp3", 0, 3600, "/api/items/item-1/file/123")},
	)})

	item, err := c.Item(t.Context(), "item-1")

	require.NoError(t, err)
	book, err := item.AsBook()
	require.NoError(t, err)
	require.Len(t, book.Tracks, 1)
	assert.Equal(t, "/api/items/item-1/file/123", book.Tracks[0].ContentURL)
}

func TestOpenAudio_SendsTheTokenAndRangeAndReturnsThePart(t *testing.T) {
	c, srv := newClient(t, map[string]any{
		"/api/items/item-1/file/123": abstest.File{Name: "m001.mp3", Data: []byte("0123456789")},
	})

	resp, err := c.OpenAudio(t.Context(), http.MethodGet, "/api/items/item-1/file/123", "bytes=2-5")

	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, http.StatusPartialContent, resp.StatusCode)
	assert.Equal(t, "2345", string(body))
	assert.Equal(t, "bytes 2-5/10", resp.Header.Get("Content-Range"))
	assert.Equal(t, "audio/mpeg", resp.Header.Get("Content-Type"))
	req := srv.LastRequest()
	assert.Equal(t, "Bearer "+abstest.Token, req.Header.Get("Authorization"))
	assert.Equal(t, "bytes=2-5", req.Header.Get("Range"))
	assert.Empty(t, req.URL.RawQuery, "the token is never in the URL")
}

func TestOpenAudio_HeadAndWholeFile(t *testing.T) {
	c, srv := newClient(t, map[string]any{
		"/api/items/item-1/file/123": abstest.File{Name: "m001.mp3", Data: []byte("0123456789")},
	})

	resp, err := c.OpenAudio(t.Context(), http.MethodHead, "/api/items/item-1/file/123", "")

	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "10", resp.Header.Get("Content-Length"))
	assert.Equal(t, "bytes", resp.Header.Get("Accept-Ranges"))
	assert.Equal(t, http.MethodHead, srv.LastRequest().Method)
	assert.Empty(t, srv.LastRequest().Header.Get("Range"))
}

func TestOpenAudio_AnErrorStatusIsAStatusError(t *testing.T) {
	c, _ := newClient(t, nil)

	resp, err := c.OpenAudio(t.Context(), http.MethodGet, "/api/items/item-1/file/404", "bytes=0-") //nolint:bodyclose // OpenAudio closes the body of an error status

	assert.Nil(t, resp)
	assert.Equal(t, http.StatusNotFound, statusOf(err))
}

// statusOf returns the status of a *abs.StatusError, or 0.
func statusOf(err error) int {
	if se, ok := errors.AsType[*abs.StatusError](err); ok {
		return se.StatusCode
	}
	return 0
}

func TestOpenAudio_RefusesAPathOutsideTheItems(t *testing.T) {
	c, srv := newClient(t, nil)

	for _, contentURL := range []string{"", "@evil.example/x", "//evil.example/x", "/api/me", "https://evil.example/api/items/1"} {
		resp, err := c.OpenAudio(t.Context(), http.MethodGet, contentURL, "") //nolint:bodyclose // refused before any request, so there is no body

		assert.Nil(t, resp, contentURL)
		require.EqualError(t, err, "the track has no audio file path under /api/items/", contentURL)
	}
	assert.Nil(t, srv.LastRequest(), "no request is made")
}

func TestSearchBooks(t *testing.T) {
	c, srv := newClient(t, map[string]any{"/api/search/books": []any{
		map[string]any{
			"title": "Dune", "subtitle": "Book 1", "author": "Frank Herbert", "narrator": "Simon Vance",
			"asin": "B002V1OF70", "language": "English", "duration": 1260, "abridged": false,
			"matchConfidence": 0.9, "region": "de",
		},
		map[string]any{
			"title": "Dune", "subtitle": nil, "author": "Frank Herbert", "narrator": nil,
			"asin": "B0000DUNE2", "language": nil, "duration": 600, "abridged": true,
		},
	}})

	matches, err := c.SearchBooks(t.Context(), "audible.de", "Dune", "Frank Herbert", "item-1")

	require.NoError(t, err)
	assert.Equal(t, url.Values{
		"provider": {"audible.de"}, "title": {"Dune"}, "author": {"Frank Herbert"}, "id": {"item-1"},
	}, query(srv))
	require.Len(t, matches, 2)
	assert.Equal(t, abs.BookMatch{
		Title: "Dune", Subtitle: "Book 1", Author: "Frank Herbert", Narrator: "Simon Vance",
		ASIN: "B002V1OF70", Language: "English", Duration: 1260, MatchConfidence: new(0.9),
	}, matches[0])
	assert.Equal(t, abs.BookMatch{
		Title: "Dune", Author: "Frank Herbert", ASIN: "B0000DUNE2", Duration: 600, Abridged: true,
	}, matches[1])
}

func TestSearchBooks_OmitsEmptyAuthorAndID(t *testing.T) {
	c, srv := newClient(t, map[string]any{"/api/search/books": []any{}})

	_, err := c.SearchBooks(t.Context(), "audible", "Dune", "", "")

	require.NoError(t, err)
	assert.Equal(t, url.Values{"provider": {"audible"}, "title": {"Dune"}}, query(srv))
}

func TestAudibleChapters(t *testing.T) {
	c, srv := newClient(t, map[string]any{"/api/search/chapters": map[string]any{
		"asin": "B002V1OF70", "region": "us",
		"brandIntroDurationMs": 2043, "brandOutroDurationMs": 5061,
		"isAccurate": true, "runtimeLengthMs": 3600000, "runtimeLengthSec": 3600,
		"chapters": []any{
			map[string]any{"lengthMs": 600000, "startOffsetMs": 0, "startOffsetSec": 0, "title": "Opening Credits"},
			map[string]any{"lengthMs": 3000000, "startOffsetMs": 600000, "startOffsetSec": 600, "title": "Chapter 1"},
		},
	}})

	got, err := c.AudibleChapters(t.Context(), "B002V1OF70", "us")

	require.NoError(t, err)
	assert.Equal(t, url.Values{"asin": {"B002V1OF70"}, "region": {"us"}}, query(srv))
	assert.Equal(t, abs.AudibleChapters{
		ASIN: "B002V1OF70", Region: "us",
		BrandIntroDurationMs: 2043, BrandOutroDurationMs: 5061, RuntimeLengthMs: 3600000,
		IsAccurate: true,
		Chapters: []abs.AudibleChapter{
			{StartOffsetMs: 0, LengthMs: 600000, Title: "Opening Credits"},
			{StartOffsetMs: 600000, LengthMs: 3000000, Title: "Chapter 1"},
		},
	}, got)
}

func TestAudibleChapters_ErrorBodyIsError(t *testing.T) {
	c, _ := newClient(t, map[string]any{"/api/search/chapters": map[string]any{
		"error": "Chapters not found", "stringKey": "MessageChaptersNotFound",
	}})

	_, err := c.AudibleChapters(t.Context(), "B000000000", "us")

	require.EqualError(t, err, "ABS API: Chapters not found")
}

func TestSaveChapters(t *testing.T) {
	c, srv := newClient(t, map[string]any{"/api/items/item-1/chapters": map[string]any{"success": true, "updated": true}})

	updated, err := c.SaveChapters(t.Context(), "item-1", []abs.Chapter{{ID: 0, Start: 0, End: 600, Title: "Opening"}})

	require.NoError(t, err)
	assert.True(t, updated)
	assert.Equal(t, http.MethodPost, srv.LastRequest().Method)
	assert.Equal(t, "application/json", srv.LastRequest().Header.Get("Content-Type"))
	assert.JSONEq(t, `{"chapters":[{"id":0,"start":0,"end":600,"title":"Opening"}]}`, string(srv.LastBody()))
}

func TestSaveChapters_NilSendsEmptyArray(t *testing.T) {
	c, srv := newClient(t, map[string]any{"/api/items/item-1/chapters": map[string]any{"success": true, "updated": false}})

	updated, err := c.SaveChapters(t.Context(), "item-1", nil)

	require.NoError(t, err)
	assert.False(t, updated)
	assert.JSONEq(t, `{"chapters":[]}`, string(srv.LastBody()))
}

func TestSaveChapters_Non200IsError(t *testing.T) {
	c, _ := newClient(t, map[string]any{})

	_, err := c.SaveChapters(t.Context(), "item-1", []abs.Chapter{{Start: 0, End: 1, Title: "A"}})

	require.ErrorContains(t, err, "ABS API 404")
}

func TestSearchBooks_DecodesProviderShapes(t *testing.T) {
	c, _ := newClient(t, map[string]any{"/api/search/books": []any{
		map[string]any{
			"title": "Солярис", "author": "Станислав Лем",
			"publishedYear": 1961, "genres": []any{"Фантастика"},
			"description": "<p>Солярис…</p>",
		},
		map[string]any{
			"title": "Dune", "author": "Frank Herbert",
			"publishedYear": "2009", "tags": "Genre Fiction, Literary Fiction", "publisher": "Penguin",
		},
	}})

	matches, err := c.SearchBooks(t.Context(), "fantlab", "x", "", "")

	require.NoError(t, err)
	require.Len(t, matches, 2)
	assert.Equal(t, abs.FlexString("1961"), matches[0].PublishedYear)
	assert.Equal(t, []string{"Фантастика"}, matches[0].Genres)
	assert.Equal(t, "<p>Солярис…</p>", matches[0].Description)
	assert.Nil(t, matches[0].Tags)
	assert.Equal(t, abs.FlexString("2009"), matches[1].PublishedYear)
	assert.Equal(t, abs.FlexStrings{"Genre Fiction", "Literary Fiction"}, matches[1].Tags)
	assert.Equal(t, "Penguin", matches[1].Publisher)
}

func TestItem_DecodesTags(t *testing.T) {
	c, _ := newClient(t, map[string]any{
		"/api/items/li_1": abstest.BookWithMetadata("li_1", "It", []string{"Horror"}, []string{"horror", "thriller"}, "English", "<p>d</p>"),
		"/api/items/li_2": map[string]any{
			"id": "li_2", "mediaType": "book",
			"media": map[string]any{
				"metadata": map[string]any{"title": "Null", "genres": nil},
				"tags":     nil,
			},
		},
	})

	item, err := c.Item(t.Context(), "li_1")
	require.NoError(t, err)
	book, err := item.AsBook()
	require.NoError(t, err)
	assert.Equal(t, []string{"horror", "thriller"}, book.Tags)
	assert.Equal(t, []string{"Horror"}, book.Metadata.Genres)
	assert.Equal(t, "English", book.Metadata.Language)
	assert.Equal(t, "<p>d</p>", book.Metadata.Description)

	item, err = c.Item(t.Context(), "li_2")
	require.NoError(t, err)
	book, err = item.AsBook()
	require.NoError(t, err)
	assert.Nil(t, book.Tags)
	assert.Nil(t, book.Metadata.Genres)
}

func TestItemsByID(t *testing.T) {
	c, srv := newClient(t, map[string]any{"/api/items/batch/get": map[string]any{
		"libraryItems": []any{abstest.BookWithMetadata("li_1", "It", nil, nil, "", "")},
	}})

	items, err := c.ItemsByID(t.Context(), []string{"li_1", "li_2"})

	require.NoError(t, err)
	assert.Equal(t, http.MethodPost, srv.LastRequest().Method)
	assert.JSONEq(t, `{"libraryItemIds":["li_1","li_2"]}`, string(srv.LastBody()))
	require.Len(t, items, 1)
	assert.Equal(t, "li_1", items[0].ID)
}

func TestUpdateItems(t *testing.T) {
	c, srv := newClient(t, map[string]any{"/api/items/batch/update": map[string]any{"success": true, "updates": 2}})

	n, err := c.UpdateItems(t.Context(), []abs.ItemUpdate{
		{ID: "li_1", MediaPayload: abs.MediaPayload{Tags: &[]string{}}},
		{ID: "li_2", MediaPayload: abs.MediaPayload{Metadata: &abs.MetadataPayload{Genres: &[]string{"Science Fiction"}}}},
		{ID: "li_3", MediaPayload: abs.MediaPayload{Metadata: &abs.MetadataPayload{Language: new(""), Description: new("<p>x</p>")}}},
	})

	require.NoError(t, err)
	assert.Equal(t, 2, n)
	assert.Equal(t, http.MethodPost, srv.LastRequest().Method)
	assert.Equal(t, "application/json", srv.LastRequest().Header.Get("Content-Type"))
	assert.JSONEq(t, `[
		{"id":"li_1","mediaPayload":{"tags":[]}},
		{"id":"li_2","mediaPayload":{"metadata":{"genres":["Science Fiction"]}}},
		{"id":"li_3","mediaPayload":{"metadata":{"language":"","description":"<p>x</p>"}}}
	]`, string(srv.LastBody()))
}

func TestUpdateItems_Subtitle(t *testing.T) {
	c, srv := newClient(t, map[string]any{"/api/items/batch/update": map[string]any{"success": true, "updates": 3}})

	n, err := c.UpdateItems(t.Context(), []abs.ItemUpdate{
		{ID: "li_1", MediaPayload: abs.MediaPayload{Metadata: &abs.MetadataPayload{Subtitle: new("Роман")}}},
		{ID: "li_2", MediaPayload: abs.MediaPayload{Metadata: &abs.MetadataPayload{Subtitle: new("")}}},
		{ID: "li_3", MediaPayload: abs.MediaPayload{Metadata: &abs.MetadataPayload{Language: new("Russian")}}},
	})

	require.NoError(t, err)
	assert.Equal(t, 3, n)
	// A subtitle that is set is sent; one removed is sent as "", as an empty
	// language or description is; one left out has no key at all.
	assert.JSONEq(t, `[
		{"id":"li_1","mediaPayload":{"metadata":{"subtitle":"Роман"}}},
		{"id":"li_2","mediaPayload":{"metadata":{"subtitle":""}}},
		{"id":"li_3","mediaPayload":{"metadata":{"language":"Russian"}}}
	]`, string(srv.LastBody()))
	assert.NotContains(t, string(srv.LastBody()), "null")
}

func TestUpdateItems_TitlePublisherAndYear(t *testing.T) {
	c, srv := newClient(t, map[string]any{"/api/items/batch/update": map[string]any{"success": true, "updates": 2}})

	n, err := c.UpdateItems(t.Context(), []abs.ItemUpdate{
		{ID: "li_1", MediaPayload: abs.MediaPayload{Metadata: &abs.MetadataPayload{Title: new("Нетопырь")}}},
		{ID: "li_2", MediaPayload: abs.MediaPayload{Metadata: &abs.MetadataPayload{Publisher: new(""), PublishedYear: new("2012")}}},
	})

	require.NoError(t, err)
	assert.Equal(t, 2, n)
	// A field that is set is sent, a cleared one goes out as "", and one left
	// out has no key at all.
	assert.JSONEq(t, `[
		{"id":"li_1","mediaPayload":{"metadata":{"title":"Нетопырь"}}},
		{"id":"li_2","mediaPayload":{"metadata":{"publisher":"","publishedYear":"2012"}}}
	]`, string(srv.LastBody()))
}

func TestUpdateItems_Non200IsError(t *testing.T) {
	c, _ := newClient(t, map[string]any{})

	_, err := c.UpdateItems(t.Context(), []abs.ItemUpdate{{ID: "li_1"}})

	require.ErrorContains(t, err, "ABS API 404")
}

func TestLastBodyFor_ReturnsBodyOfThatPath(t *testing.T) {
	c, srv := newClient(t, map[string]any{
		"/api/items/batch/get":    map[string]any{"libraryItems": []any{}},
		"/api/items/batch/update": map[string]any{"success": true, "updates": 0},
	})
	_, err := c.UpdateItems(t.Context(), []abs.ItemUpdate{{ID: "li_1"}})
	require.NoError(t, err)
	_, err = c.ItemsByID(t.Context(), []string{"li_1"})
	require.NoError(t, err)

	assert.JSONEq(t, `[{"id":"li_1","mediaPayload":{}}]`, string(srv.LastBodyFor("/api/items/batch/update")))
	assert.JSONEq(t, `{"libraryItemIds":["li_1"]}`, string(srv.LastBody()))
	assert.Nil(t, srv.LastBodyFor("/api/other"))
}

func TestClient_Me(t *testing.T) {
	c, _ := newClient(t, map[string]any{"/api/me": map[string]any{
		"id": "u1", "username": "artem", "type": "root",
		"permissions": map[string]any{"update": true, "delete": false, "upload": true},
	}})

	u, err := c.Me(t.Context())

	require.NoError(t, err)
	assert.Equal(t, abs.User{ID: "u1", Username: "artem", Type: "root", Permissions: abs.UserPermissions{Update: true, Upload: true}}, u)
}

func TestSeries_AsksForProgress(t *testing.T) {
	c, srv := newClient(t, map[string]any{"/api/series/s1": map[string]any{
		"id": "s1", "name": "Holly Gibney",
		"progress": map[string]any{"libraryItemIds": []string{"li_1", "li_3"}},
	}})

	series, err := c.Series(t.Context(), "s1")

	require.NoError(t, err)
	assert.Equal(t, "progress", query(srv).Get("include"))
	require.NotNil(t, series.Progress)
	assert.Equal(t, []string{"li_1", "li_3"}, series.Progress.LibraryItemIDs)
}

func TestSeries_WithoutProgress(t *testing.T) {
	c, _ := newClient(t, map[string]any{"/api/series/s1": map[string]any{"id": "s1", "name": "Holly Gibney"}})

	series, err := c.Series(t.Context(), "s1")

	require.NoError(t, err)
	assert.Nil(t, series.Progress)
}

func TestItem_DecodesAuthorsNarratorsAndSeries(t *testing.T) {
	c, _ := newClient(t, map[string]any{"/api/items/li_1": abstest.BookItemFull("li_1", map[string]any{
		"title":     "Holly",
		"authors":   []any{map[string]any{"id": "au_1", "name": "Stephen King"}},
		"narrators": []string{"Will Patton"},
		"series":    []any{map[string]any{"id": "s1", "name": "Holly Gibney", "sequence": "3"}},
	}, 60)})

	item, err := c.Item(t.Context(), "li_1")
	require.NoError(t, err)
	book, err := item.AsBook()

	require.NoError(t, err)
	assert.Equal(t, []abs.AuthorRef{{ID: "au_1", Name: "Stephen King"}}, book.Metadata.Authors)
	assert.Equal(t, []string{"Will Patton"}, book.Metadata.Narrators)
	assert.Equal(t, abs.FlexSeries{{ID: "s1", Name: "Holly Gibney", Sequence: "3"}}, book.Metadata.Series)
}

func TestSearchCovers(t *testing.T) {
	c, srv := newClient(t, map[string]any{"/api/search/covers": map[string]any{
		"results": []string{"https://a/1.jpg", "https://b/2.jpg"},
	}})

	urls, err := c.SearchCovers(t.Context(), "google", "Holly", "Stephen King")

	require.NoError(t, err)
	assert.Equal(t, url.Values{"provider": {"google"}, "title": {"Holly"}, "author": {"Stephen King"}}, query(srv))
	assert.Equal(t, []string{"https://a/1.jpg", "https://b/2.jpg"}, urls)
}

func TestSearchCovers_ErrorIsStatusError(t *testing.T) {
	c, _ := newClient(t, map[string]any{})

	_, err := c.SearchCovers(t.Context(), "google", "Holly", "")

	var se *abs.StatusError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, http.StatusNotFound, se.StatusCode)
}

func TestItemCover(t *testing.T) {
	jpegBytes := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0xff, 0xd9}

	t.Run("returns the bytes and the MIME type", func(t *testing.T) {
		c, srv := newClient(t, map[string]any{
			"/api/items/li_1/cover": abstest.Raw{Status: http.StatusOK, ContentType: "image/jpeg", Body: jpegBytes},
		})

		img, err := c.ItemCover(t.Context(), "li_1", 400)

		require.NoError(t, err)
		assert.Equal(t, url.Values{"width": {"400"}, "format": {"jpeg"}}, query(srv))
		assert.Equal(t, abs.Image{Data: jpegBytes, MIMEType: "image/jpeg"}, img)
	})

	t.Run("drops parameters from the MIME type", func(t *testing.T) {
		c, _ := newClient(t, map[string]any{
			"/api/items/li_1/cover": abstest.Raw{Status: http.StatusOK, ContentType: "image/jpeg; charset=binary", Body: jpegBytes},
		})

		img, err := c.ItemCover(t.Context(), "li_1", 400)

		require.NoError(t, err)
		assert.Equal(t, "image/jpeg", img.MIMEType)
	})

	t.Run("a book without a cover is a 404 status error", func(t *testing.T) {
		c, _ := newClient(t, map[string]any{"/api/items/li_1/cover": abstest.Raw{Status: http.StatusNotFound}})

		_, err := c.ItemCover(t.Context(), "li_1", 400)

		var se *abs.StatusError
		require.ErrorAs(t, err, &se)
		assert.Equal(t, http.StatusNotFound, se.StatusCode)
	})

	t.Run("a body of exactly the limit is accepted", func(t *testing.T) {
		body := make([]byte, abs.MaxImageBytes)
		c, _ := newClient(t, map[string]any{
			"/api/items/li_1/cover": abstest.Raw{Status: http.StatusOK, ContentType: "image/jpeg", Body: body},
		})

		img, err := c.ItemCover(t.Context(), "li_1", 400)

		require.NoError(t, err)
		assert.Len(t, img.Data, abs.MaxImageBytes)
	})

	t.Run("a body over the limit is refused", func(t *testing.T) {
		body := make([]byte, abs.MaxImageBytes+1)
		c, _ := newClient(t, map[string]any{
			"/api/items/li_1/cover": abstest.Raw{Status: http.StatusOK, ContentType: "image/jpeg", Body: body},
		})

		_, err := c.ItemCover(t.Context(), "li_1", 400)

		require.ErrorContains(t, err, "2 MiB")
	})
}

func TestSetCoverURL(t *testing.T) {
	t.Run("posts the URL", func(t *testing.T) {
		c, srv := newClient(t, map[string]any{
			"/api/items/li_1/cover": map[string]any{"success": true, "cover": "/metadata/items/li_1/cover.jpg"},
		})

		err := c.SetCoverURL(t.Context(), "li_1", "https://a/1.jpg")

		require.NoError(t, err)
		assert.Equal(t, http.MethodPost, srv.LastRequest().Method)
		assert.JSONEq(t, `{"url":"https://a/1.jpg"}`, string(srv.LastBodyFor("/api/items/li_1/cover")))
	})

	t.Run("a refusal is a status error", func(t *testing.T) {
		c, _ := newClient(t, map[string]any{
			"/api/items/li_1/cover": abstest.Raw{Status: http.StatusForbidden, ContentType: "text/plain", Body: []byte("Forbidden")},
		})

		err := c.SetCoverURL(t.Context(), "li_1", "https://a/1.jpg")

		var se *abs.StatusError
		require.ErrorAs(t, err, &se)
		assert.Equal(t, http.StatusForbidden, se.StatusCode)
		assert.Equal(t, "Forbidden", se.Body)
	})
}

// uploadedPart is the one part of a multipart body.
type uploadedPart struct {
	field       string
	filename    string
	contentType string
	data        []byte
}

// readUpload reads the multipart body the fake server last received for path
// and returns its only part.
func readUpload(t *testing.T, srv *abstest.Server, path string) uploadedPart {
	t.Helper()
	mediaType, params, err := mime.ParseMediaType(srv.LastRequest().Header.Get("Content-Type"))
	require.NoError(t, err)
	require.Equal(t, "multipart/form-data", mediaType)

	r := multipart.NewReader(bytes.NewReader(srv.LastBodyFor(path)), params["boundary"])
	part, err := r.NextPart()
	require.NoError(t, err)
	data, err := io.ReadAll(part)
	require.NoError(t, err)
	_, err = r.NextPart()
	require.ErrorIs(t, err, io.EOF, "the body has more than one part")
	return uploadedPart{
		field:       part.FormName(),
		filename:    part.FileName(),
		contentType: part.Header.Get("Content-Type"),
		data:        data,
	}
}

func TestSetCoverFile_UploadsAMultipartCover(t *testing.T) {
	tests := []struct {
		mimeType string
		filename string
	}{
		{"image/png", "cover.png"},
		{"image/jpeg", "cover.jpg"},
		{"image/webp", "cover.webp"},
	}
	for _, tt := range tests {
		t.Run(tt.mimeType, func(t *testing.T) {
			data := []byte{0x00, 0x01, 0xff, '\r', '\n', '-', '-', 0xfe, 0x7f}
			c, srv := newClient(t, map[string]any{
				"/api/items/li_1/cover": map[string]any{"success": true, "cover": "/metadata/items/li_1/cover.png"},
			})

			err := c.SetCoverFile(t.Context(), "li_1", abs.Image{Data: data, MIMEType: tt.mimeType})

			require.NoError(t, err)
			assert.Equal(t, http.MethodPost, srv.LastRequest().Method)
			assert.Equal(t, "Bearer "+abstest.Token, srv.LastRequest().Header.Get("Authorization"))
			assert.Equal(t, uploadedPart{
				field: "cover", filename: tt.filename, contentType: tt.mimeType, data: data,
			}, readUpload(t, srv, "/api/items/li_1/cover"))
			// The header as written, which a strict parser takes: name first, both quoted.
			assert.Contains(t, string(srv.LastBodyFor("/api/items/li_1/cover")),
				"\r\nContent-Disposition: form-data; name=\"cover\"; filename=\""+tt.filename+"\"\r\n")
		})
	}

	t.Run("a refusal is a status error", func(t *testing.T) {
		c, _ := newClient(t, map[string]any{
			"/api/items/li_1/cover": abstest.Raw{Status: http.StatusForbidden, ContentType: "text/plain", Body: []byte("Forbidden")},
		})

		err := c.SetCoverFile(t.Context(), "li_1", abs.Image{Data: []byte{1}, MIMEType: "image/png"})

		var se *abs.StatusError
		require.ErrorAs(t, err, &se)
		assert.Equal(t, http.StatusForbidden, se.StatusCode)
		assert.Equal(t, "Forbidden", se.Body)
	})
}

func TestSetCoverFile_RefusesATypeAudiobookshelfDoesNot(t *testing.T) {
	for _, mimeType := range []string{"image/gif", "text/plain", ""} {
		t.Run(cmp.Or(mimeType, "no type"), func(t *testing.T) {
			c, srv := newClient(t, map[string]any{"/api/items/li_1/cover": map[string]any{"success": true}})

			err := c.SetCoverFile(t.Context(), "li_1", abs.Image{Data: []byte{1}, MIMEType: mimeType})

			require.ErrorContains(t, err, "PNG, JPEG or WebP")
			assert.Nil(t, srv.LastRequest(), "no request is made")
		})
	}
}

func TestUpdateItems_SeriesAuthorsNarrators(t *testing.T) {
	payload := abs.MediaPayload{Metadata: &abs.MetadataPayload{
		Series:    &[]abs.SeriesRef{{Name: "Holly Gibney", Sequence: "3"}},
		Authors:   &[]abs.AuthorRef{{Name: "Stephen King"}},
		Narrators: &[]string{"Will Patton"},
	}}

	got, err := json.Marshal(payload)

	require.NoError(t, err)
	assert.JSONEq(t, `{"metadata":{"series":[{"name":"Holly Gibney","sequence":"3"}],"authors":[{"name":"Stephen King"}],"narrators":["Will Patton"]}}`, string(got))
}

func TestUpdateItems_EmptyListsAreSent(t *testing.T) {
	payload := abs.MediaPayload{Metadata: &abs.MetadataPayload{
		Series:    &[]abs.SeriesRef{},
		Authors:   &[]abs.AuthorRef{},
		Narrators: &[]string{},
	}}

	got, err := json.Marshal(payload)

	require.NoError(t, err)
	assert.JSONEq(t, `{"metadata":{"series":[],"authors":[],"narrators":[]}}`, string(got))
}
