package abs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
)

// Libraries lists all libraries the token can see.
func (c *Client) Libraries(ctx context.Context) ([]Library, error) {
	var resp struct {
		Libraries []Library `json:"libraries"`
	}
	err := c.get(ctx, "/api/libraries", nil, &resp)
	return resp.Libraries, err
}

// SearchLibrary searches a library by title, author or narrator.
func (c *Client) SearchLibrary(ctx context.Context, libraryID, query string, limit int) (SearchResults, error) {
	params := url.Values{
		"q":     {query},
		"limit": {strconv.Itoa(limit)},
	}
	var resp SearchResults
	err := c.get(ctx, "/api/libraries/"+pathParam(libraryID)+"/search", params, &resp)
	return resp, err
}

// LibraryItems lists one page of a library's items, sorted by sort when set.
func (c *Client) LibraryItems(ctx context.Context, libraryID string, page Page, sort string) (ItemsPage, error) {
	params := page.query()
	if sort != "" {
		params.Set("sort", sort)
	}
	var resp ItemsPage
	err := c.get(ctx, "/api/libraries/"+pathParam(libraryID)+"/items", params, &resp)
	return resp, err
}

// Item fetches one library item with expanded media.
func (c *Client) Item(ctx context.Context, itemID string) (LibraryItem, error) {
	var item LibraryItem
	err := c.get(ctx, "/api/items/"+pathParam(itemID), url.Values{"expanded": {"1"}}, &item)
	return item, err
}

// ItemsInProgress lists the items the user is currently listening to.
func (c *Client) ItemsInProgress(ctx context.Context, limit int) ([]LibraryItem, error) {
	var resp struct {
		LibraryItems []LibraryItem `json:"libraryItems"`
	}
	err := c.get(ctx, "/api/me/items-in-progress", url.Values{"limit": {strconv.Itoa(limit)}}, &resp)
	return resp.LibraryItems, err
}

// Progress fetches the user's progress on an item, or on one podcast episode
// when episodeID is set.
func (c *Client) Progress(ctx context.Context, itemID, episodeID string) (MediaProgress, error) {
	path := "/api/me/progress/" + pathParam(itemID)
	if episodeID != "" {
		path += "/" + pathParam(episodeID)
	}
	var prog MediaProgress
	err := c.get(ctx, path, nil, &prog)
	return prog, err
}

// ListeningStats fetches the user's aggregated listening statistics.
func (c *Client) ListeningStats(ctx context.Context) (ListeningStats, error) {
	var stats ListeningStats
	err := c.get(ctx, "/api/me/listening-stats", nil, &stats)
	return stats, err
}

// ListeningSessions lists the user's most recent listening sessions.
func (c *Client) ListeningSessions(ctx context.Context, limit int) (SessionsPage, error) {
	var resp SessionsPage
	err := c.get(ctx, "/api/me/listening-sessions", url.Values{"itemsPerPage": {strconv.Itoa(limit)}}, &resp)
	return resp, err
}

// LibrarySeries lists one page of a library's series.
func (c *Client) LibrarySeries(ctx context.Context, libraryID string, page Page) (SeriesPage, error) {
	var resp SeriesPage
	err := c.get(ctx, "/api/libraries/"+pathParam(libraryID)+"/series", page.query(), &resp)
	return resp, err
}

// Series fetches one series with its books and the user's progress on them.
func (c *Client) Series(ctx context.Context, seriesID string) (Series, error) {
	var series Series
	err := c.get(ctx, "/api/series/"+pathParam(seriesID), url.Values{"include": {"progress"}}, &series)
	return series, err
}

// Author fetches one author with their library items, and those items grouped
// by series (include=items,series). Without include the endpoint sends the
// author alone.
func (c *Client) Author(ctx context.Context, authorID string) (Author, error) {
	var author Author
	err := c.get(ctx, "/api/authors/"+pathParam(authorID), url.Values{"include": {"items,series"}}, &author)
	return author, err
}

// LibraryCollections lists one page of a library's collections.
func (c *Client) LibraryCollections(ctx context.Context, libraryID string, page Page) (CollectionsPage, error) {
	var resp CollectionsPage
	err := c.get(ctx, "/api/libraries/"+pathParam(libraryID)+"/collections", page.query(), &resp)
	return resp, err
}

// SearchBooks asks a metadata provider ("audible", "audible.de", …) for books
// matching title and author. When itemID is set, Audiobookshelf compares the
// results with that item and sorts Audible results by how close their
// runtime is to the item's duration.
func (c *Client) SearchBooks(ctx context.Context, provider, title, author, itemID string) ([]BookMatch, error) {
	params := url.Values{"provider": {provider}, "title": {title}}
	if author != "" {
		params.Set("author", author)
	}
	if itemID != "" {
		params.Set("id", itemID)
	}
	var matches []BookMatch
	err := c.get(ctx, "/api/search/books", params, &matches)
	return matches, err
}

// AudibleChapters fetches Audible's chapters for an ASIN in a region.
// Audiobookshelf reports a lookup failure (not found, invalid ASIN or region)
// as a successful response with an error message, which becomes an error here.
func (c *Client) AudibleChapters(ctx context.Context, asin, region string) (AudibleChapters, error) {
	var resp struct {
		AudibleChapters
		Error string `json:"error"`
	}
	err := c.get(ctx, "/api/search/chapters", url.Values{"asin": {asin}, "region": {region}}, &resp)
	if err != nil {
		return AudibleChapters{}, err
	}
	if resp.Error != "" {
		return AudibleChapters{}, fmt.Errorf("ABS API: %s", resp.Error)
	}
	return resp.AudibleChapters, nil
}

// audioPathPrefix starts the path of every audio file a book's tracks name.
const audioPathPrefix = "/api/items/"

// OpenAudio reads the audio file at contentURL, the [AudioTrack.ContentURL]
// of one of a book's tracks, with a GET or a HEAD request, and asks for
// byteRange, the value of a Range header, when it is set. Audiobookshelf
// serves the file with Express's sendFile, which honours Range.
//
// A response with status 200, 206 or 416 is returned as it is, with its body
// open for the caller to read and close; no timeout bounds the body, only the
// wait for its headers, so ctx should end the read. Any other status is a
// [*StatusError], or a [*RedirectError] for a redirect, which is never
// followed. A contentURL that is not a path under /api/items/ is an error,
// and no request is made: the token goes to the server the user named alone.
func (c *Client) OpenAudio(ctx context.Context, method, contentURL, byteRange string) (*http.Response, error) {
	if !strings.HasPrefix(contentURL, audioPathPrefix) {
		return nil, errors.New("the track has no audio file path under " + audioPathPrefix)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+contentURL, http.NoBody)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if byteRange != "" {
		req.Header.Set("Range", byteRange)
	}
	resp, err := c.streamClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	switch resp.StatusCode {
	case http.StatusOK, http.StatusPartialContent, http.StatusRequestedRangeNotSatisfiable:
		return resp, nil
	}
	defer func() { _ = resp.Body.Close() }()
	return nil, c.statusError(resp)
}

// SaveChapters replaces all of an item's chapters and reports whether
// anything changed. An empty list removes all chapters.
func (c *Client) SaveChapters(ctx context.Context, itemID string, chapters []Chapter) (bool, error) {
	if chapters == nil {
		chapters = []Chapter{} // Audiobookshelf rejects null.
	}
	body := struct {
		Chapters []Chapter `json:"chapters"`
	}{chapters}
	var resp struct {
		Updated bool `json:"updated"`
	}
	err := c.do(ctx, http.MethodPost, "/api/items/"+pathParam(itemID)+"/chapters", nil, body, &resp)
	return resp.Updated, err
}

// ItemsByID fetches several library items in one request.
func (c *Client) ItemsByID(ctx context.Context, ids []string) ([]LibraryItem, error) {
	body := struct {
		LibraryItemIDs []string `json:"libraryItemIds"`
	}{ids}
	var resp struct {
		LibraryItems []LibraryItem `json:"libraryItems"`
	}
	err := c.do(ctx, http.MethodPost, "/api/items/batch/get", nil, body, &resp)
	return resp.LibraryItems, err
}

// UpdateItems updates the media of several items in one request and returns
// the number of items Audiobookshelf changed.
func (c *Client) UpdateItems(ctx context.Context, updates []ItemUpdate) (int, error) {
	var resp struct {
		Updates int `json:"updates"`
	}
	err := c.do(ctx, http.MethodPost, "/api/items/batch/update", nil, updates, &resp)
	return resp.Updates, err
}

// Me returns the account behind the token, which also checks that the token works.
func (c *Client) Me(ctx context.Context) (User, error) {
	var user User
	err := c.get(ctx, "/api/me", nil, &user)
	return user, err
}

// SearchCovers asks a cover provider ("google", "audible", …) for cover image
// URLs matching title and author.
func (c *Client) SearchCovers(ctx context.Context, provider, title, author string) ([]string, error) {
	params := url.Values{"provider": {provider}, "title": {title}, "author": {author}}
	var resp struct {
		Results []string `json:"results"`
	}
	err := c.get(ctx, "/api/search/covers", params, &resp)
	return resp.Results, err
}

// ItemCover fetches an item's current cover as a JPEG scaled to width pixels.
// It reads at most [MaxImageBytes]. An item without a cover is a
// [*StatusError] with status 404.
func (c *Client) ItemCover(ctx context.Context, itemID string, width int) (Image, error) {
	params := url.Values{"width": {strconv.Itoa(width)}, "format": {"jpeg"}}
	return c.getImage(ctx, "/api/items/"+pathParam(itemID)+"/cover", params, MaxImageBytes)
}

// SetCoverURL makes the image at coverURL the item's cover. Audiobookshelf
// downloads it, replaces the old cover file and needs the user's Update and
// Upload permissions, without either of which it answers with the same 403
// [*StatusError].
func (c *Client) SetCoverURL(ctx context.Context, itemID, coverURL string) error {
	body := struct {
		URL string `json:"url"`
	}{coverURL}
	return c.do(ctx, http.MethodPost, "/api/items/"+pathParam(itemID)+"/cover", nil, body, nil)
}

// coverFileExtensions maps the image types Audiobookshelf takes as an
// uploaded cover to the file extension it reads the type from.
var coverFileExtensions = map[string]string{
	"image/png":  "png",
	"image/jpeg": "jpg",
	"image/webp": "webp",
}

// SetCoverFile makes img the item's cover by uploading it as a multipart file.
// Audiobookshelf takes only PNG, JPEG and WebP and reads the type from the
// file name, so any other MIME type is an error and no request is made. As
// with [Client.SetCoverURL], it replaces the old cover file and needs the
// user's Update and Upload permissions, without either of which it answers
// with a 403 [*StatusError].
func (c *Client) SetCoverFile(ctx context.Context, itemID string, img Image) error {
	ext, ok := coverFileExtensions[img.MIMEType]
	if !ok {
		return fmt.Errorf("cover type %q is not one Audiobookshelf takes: use PNG, JPEG or WebP", img.MIMEType)
	}

	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	header := textproto.MIMEHeader{}
	// Written by hand, as [multipart.Writer.CreateFormFile] does, because
	// mime.FormatMediaType sorts the parameters and leaves a plain value
	// unquoted, which a strict parser may not take. ext is from the fixed map.
	header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="cover"; filename="cover.%s"`, ext))
	header.Set("Content-Type", img.MIMEType)
	part, err := form.CreatePart(header)
	if err != nil {
		return fmt.Errorf("encoding request: %w", err)
	}
	if _, err := part.Write(img.Data); err != nil {
		return fmt.Errorf("encoding request: %w", err)
	}
	if err := form.Close(); err != nil {
		return fmt.Errorf("encoding request: %w", err)
	}

	body := formBody{contentType: form.FormDataContentType(), data: buf.Bytes()}
	return c.do(ctx, http.MethodPost, "/api/items/"+pathParam(itemID)+"/cover", nil, body, nil)
}
