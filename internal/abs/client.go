// Package abs is a minimal client for the Audiobookshelf HTTP API.
//
// It only speaks HTTP: one method per endpoint, returning the API's own wire
// types. It knows nothing about MCP, formatting, or how results are used.
package abs

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// Client is an HTTP client for the Audiobookshelf API.
type Client struct {
	baseURL    string
	token      string
	httpClient *http.Client
	// streamClient reads audio files, which can take longer than any fixed
	// limit, so only its wait for the response headers is bounded.
	streamClient *http.Client
}

const (
	// requestTimeout bounds an API request, body included.
	requestTimeout = 15 * time.Second
	// streamHeaderTimeout bounds the wait for the headers of an audio file.
	streamHeaderTimeout = 15 * time.Second
)

// NewClient creates a client for the Audiobookshelf instance at baseURL,
// authenticating with the given API token. The client follows no redirect: the
// token is meant for the server the user named alone, so a 3xx answer is a
// [*RedirectError], the place it points to is never asked, and a write is
// never sent again to another address.
func NewClient(baseURL, token string) *Client {
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   token,
		httpClient: &http.Client{
			Timeout:       requestTimeout,
			Transport:     withheldLocation{base: http.DefaultTransport},
			CheckRedirect: noRedirect,
		},
		streamClient: &http.Client{
			Transport:     withheldLocation{base: streamTransport()},
			CheckRedirect: noRedirect,
		},
	}
}

// streamTransport returns the default transport with the wait for response
// headers bounded by [streamHeaderTimeout].
func streamTransport() http.RoundTripper {
	t, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return http.DefaultTransport
	}
	t = t.Clone()
	t.ResponseHeaderTimeout = streamHeaderTimeout
	return t
}

// savedLocationHeader is where [withheldLocation] keeps the Location of a
// redirect, for [redirectTarget]. It is not a header a server sends: it is
// always set, or removed, by the transport.
const savedLocationHeader = "Audiobookshelf-Mcp-Saved-Location"

// withheldLocation is a transport that, on a 3xx response, moves the Location
// header to [savedLocationHeader] before the http.Client sees the response.
// The client parses Location before it asks CheckRedirect, and one that does
// not parse makes it fail with an error that holds the whole header. Without
// a Location it returns the response as it is, which is what we want for every
// 3xx.
type withheldLocation struct {
	base http.RoundTripper
}

// RoundTrip implements [http.RoundTripper].
func (t withheldLocation) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil || resp.StatusCode < 300 || resp.StatusCode >= 400 {
		return resp, err
	}
	resp.Header.Del(savedLocationHeader) // never one the server sent
	if location := resp.Header.Get("Location"); location != "" {
		resp.Header.Set(savedLocationHeader, location)
		resp.Header.Del("Location")
	}
	return resp, nil
}

// pathParam escapes a caller-supplied ID for safe use in URL paths.
// Prevents path traversal (e.g. "../../admin") by percent-encoding slashes.
func pathParam(id string) string {
	return url.PathEscape(id)
}

// StatusError is the error for an API response with a status other than 200.
// Callers match it with [errors.As] to tell, say, a 404 from a 403.
type StatusError struct {
	StatusCode int
	Body       string
}

// Error implements the error interface.
func (e *StatusError) Error() string {
	return fmt.Sprintf("ABS API %d: %s", e.StatusCode, e.Body)
}

// RedirectError is the error for an API response that redirects (a 3xx
// status). The client does not follow it, since the token is for the server
// the user named alone.
type RedirectError struct {
	StatusCode int
	// Target is the scheme and host the response redirects to, such as
	// "https://abs.example.com", and nothing else of the address, which may
	// carry more than should be shown. It is empty when the response names no
	// usable http or https address.
	Target string
	// Within is set when Target is the address the request was sent to: the
	// server redirects within its own address, to another path.
	Within bool
}

// Error implements the error interface. It says what to do about it: the
// usual cause is a server URL that lacks the https the server insists on, or,
// for a redirect within the address, the path a proxy serves it under.
func (e *RedirectError) Error() string {
	switch {
	case e.Within:
		return "Audiobookshelf answered with a redirect within its own address; " +
			"the server URL may need a path (for example /audiobookshelf); set it by running audiobookshelf-mcp setup"
	case e.Target == "":
		return "Audiobookshelf answered with a redirect; set the server URL to the address it redirects to " +
			"(for example its https URL) by running audiobookshelf-mcp setup"
	}
	return "Audiobookshelf answered with a redirect to " + e.Target + "; set the server URL to that address " +
		"(for example its https URL) by running audiobookshelf-mcp setup"
}

// redirectError is the error for a 3xx response. The address it redirects to
// is read from the Location header that [withheldLocation] saved, which may be
// relative to the request, and only its scheme and host are kept.
func redirectError(resp *http.Response) error {
	target := redirectTarget(resp)
	within := target != "" && resp.Request != nil && strings.EqualFold(target, origin(resp.Request.URL))
	return &RedirectError{StatusCode: resp.StatusCode, Target: target, Within: within}
}

// origin returns the scheme and host of u, such as "https://abs.example.com".
func origin(u *url.URL) string {
	return u.Scheme + "://" + u.Host
}

// redirectTarget returns the scheme and host a 3xx response points to, or ""
// when its saved Location is missing, is not an address, is not http or
// https, or is longer than a host name can be.
func redirectTarget(resp *http.Response) string {
	location := resp.Header.Get(savedLocationHeader)
	if location == "" || resp.Request == nil {
		return ""
	}
	u, err := resp.Request.URL.Parse(location)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	target := origin(u)
	if len(target) > maxRedirectTarget {
		return ""
	}
	return target
}

const (
	// maxRedirectTarget is the longest scheme and host a [*RedirectError] names.
	maxRedirectTarget = 300
	// maxErrorRead is how much of an error response is read.
	maxErrorRead = 64 << 10
	// maxErrorText is how many characters of it a [StatusError] keeps.
	maxErrorText = 300
)

// statusError turns a response with a status other than 200 into an error. A
// redirect is a [*RedirectError]. Any other status is a [*StatusError] with a
// short Body, since the text ends up in the tool error the model reads. A
// proxy in front of Audiobookshelf answers with a whole HTML page when the
// server is down; of an HTML page only its title is kept, and any text longer
// than maxErrorText characters is cut. The client's token, should the
// response echo it, becomes "***" first, so the cut cannot leave part of it
// behind.
func (c *Client) statusError(resp *http.Response) error {
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return redirectError(resp)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorRead))
	if err != nil {
		return fmt.Errorf("reading response: %w", err)
	}
	text := string(raw)
	if c.token != "" {
		text = strings.ReplaceAll(text, c.token, "***")
	}
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if mediaType == "text/html" || isHTMLPage(text) {
		text = htmlTitle(text)
	}
	if utf8.RuneCountInString(text) > maxErrorText {
		text = string([]rune(text)[:maxErrorText]) + "…"
	}
	return &StatusError{StatusCode: resp.StatusCode, Body: text}
}

// isHTMLPage reports whether text starts like an HTML document.
func isHTMLPage(text string) bool {
	start := strings.ToLower(strings.TrimSpace(text))
	return strings.HasPrefix(start, "<!doctype html") || strings.HasPrefix(start, "<html")
}

// titleElement matches a page's title element, in any letter case.
var titleElement = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title`)

// htmlTitle returns the text of a page's title element, unescaped and with
// its whitespace collapsed.
func htmlTitle(page string) string {
	var title string
	if m := titleElement.FindStringSubmatch(page); m != nil {
		title = strings.Join(strings.Fields(html.UnescapeString(m[1])), " ")
	}
	return cmp.Or(title, "an HTML page without a title")
}

// formBody is a request body that is already encoded as multipart/form-data;
// contentType carries its boundary.
type formBody struct {
	contentType string
	data        []byte
}

// send sends a request and returns the response. A nil body sends none, a
// [formBody] is sent as it is, and anything else is encoded as JSON.
// The caller closes the response body and checks the status.
func (c *Client) send(ctx context.Context, method, path string, query url.Values, body any) (*http.Response, error) {
	u, err := url.Parse(c.baseURL + path)
	if err != nil {
		return nil, fmt.Errorf("invalid URL: %w", err)
	}
	if query != nil {
		u.RawQuery = query.Encode()
	}

	reqBody := io.Reader(http.NoBody)
	var contentType string
	switch b := body.(type) {
	case nil:
	case formBody:
		reqBody = bytes.NewReader(b.data)
		contentType = b.contentType
	default:
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encoding request: %w", err)
		}
		reqBody = bytes.NewReader(encoded)
		contentType = "application/json"
	}

	req, err := http.NewRequestWithContext(ctx, method, u.String(), reqBody)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	return resp, nil
}

// do sends a request with an optional body (see [Client.send]) and decodes a JSON response
// into out when out is non-nil. Any status other than 200 is a [*StatusError],
// or a [*RedirectError] for a redirect.
func (c *Client) do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	resp, err := c.send(ctx, method, path, query, body)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return c.statusError(resp)
	}
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("reading response: %w", err)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(respBody, out)
}

// get makes a GET request and decodes the JSON response into out.
func (c *Client) get(ctx context.Context, path string, query url.Values, out any) error {
	return c.do(ctx, http.MethodGet, path, query, nil, out)
}

// getImage makes a GET request for an image and reads at most limit bytes of
// it; a longer body is an error, so limit should be a whole number of MiB. The
// MIME type comes from the Content-Type header and is empty when there is
// none. Any status other than 200 is a [*StatusError], or a [*RedirectError]
// for a redirect.
func (c *Client) getImage(ctx context.Context, path string, query url.Values, limit int64) (Image, error) {
	resp, err := c.send(ctx, http.MethodGet, path, query, nil)
	if err != nil {
		return Image{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return Image{}, c.statusError(resp)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return Image{}, fmt.Errorf("reading image: %w", err)
	}
	if int64(len(data)) > limit {
		return Image{}, fmt.Errorf("image is larger than %d MiB", limit>>20)
	}
	mimeType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	return Image{Data: data, MIMEType: mimeType}, nil
}
