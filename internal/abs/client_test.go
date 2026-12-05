package abs

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sierikov/audiobookshelf-mcp/internal/abs/abstest"
)

func TestClient_ReturnsAPIErrorWithStatusAndBody(t *testing.T) {
	srv := abstest.NewServer(t, nil)
	c := NewClient(srv.URL, abstest.Token)

	_, err := c.Libraries(context.Background())

	require.EqualError(t, err, "ABS API 404: not found\n")
}

func TestClient_SendsBearerToken(t *testing.T) {
	srv := abstest.NewServer(t, map[string]any{"/api/libraries": map[string]any{"libraries": []any{}}})

	_, err := NewClient(srv.URL, "wrong-token").Libraries(context.Background())
	require.EqualError(t, err, "ABS API 401: unauthorized\n")

	_, err = NewClient(srv.URL, abstest.Token).Libraries(context.Background())
	require.NoError(t, err)
}

func TestClient_TrimsTrailingSlashFromBaseURL(t *testing.T) {
	srv := abstest.NewServer(t, map[string]any{"/api/libraries": map[string]any{"libraries": []any{}}})

	_, err := NewClient(srv.URL+"/", abstest.Token).Libraries(context.Background())

	require.NoError(t, err)
	assert.Equal(t, "/api/libraries", srv.LastRequest().URL.Path)
}

func TestClient_EscapesPathParams(t *testing.T) {
	srv := abstest.NewServer(t, nil)

	_, _ = NewClient(srv.URL, abstest.Token).Item(context.Background(), "../admin")

	assert.Equal(t, "/api/items/..%2Fadmin", srv.LastRequest().URL.EscapedPath())
}

func TestClient_DoSendsJSONBody(t *testing.T) {
	var gotMethod, gotType string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotType = r.Header.Get("Content-Type")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)

	var out struct {
		OK bool `json:"ok"`
	}
	err := NewClient(srv.URL, abstest.Token).do(context.Background(), http.MethodPatch, "/api/x", nil, map[string]any{"progress": 0.5}, &out)

	require.NoError(t, err)
	assert.Equal(t, http.MethodPatch, gotMethod)
	assert.Equal(t, "application/json", gotType)
	assert.InDelta(t, 0.5, gotBody["progress"], 0)
	assert.True(t, out.OK)
}

func TestClient_APIErrorIsStatusError(t *testing.T) {
	srv := abstest.NewServer(t, nil)

	_, err := NewClient(srv.URL, abstest.Token).Libraries(context.Background())

	var se *StatusError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, http.StatusNotFound, se.StatusCode)
	assert.Equal(t, "not found\n", se.Body)
	assert.Equal(t, "ABS API 404: not found\n", se.Error())
}

func TestClient_StatusErrorTextIsShort(t *testing.T) {
	longScript := "<script>" + strings.Repeat("var a=1;", 2000) + "</script>"
	tests := []struct {
		name        string
		contentType string
		body        string
		want        string
	}{
		{
			name:        "an HTML page gives its title",
			contentType: "text/html; charset=UTF-8",
			body:        "<!DOCTYPE html><html><head><title>Cloudflare Tunnel error | example.com | Cloudflare</title>" + longScript + "</head><body>Error 1033</body></html>",
			want:        "ABS API 530: Cloudflare Tunnel error | example.com | Cloudflare",
		},
		{
			name: "an HTML page without a content type is found by its start",
			body: "\n  <!doctype html>\n<HTML><HEAD><TITLE>\n  Bad &amp; Gateway\n</TITLE></HEAD></HTML>",
			want: "ABS API 530: Bad & Gateway",
		},
		{
			name:        "an HTML page without a title",
			contentType: "text/html",
			body:        "<html><body>" + longScript + "</body></html>",
			want:        "ABS API 530: an HTML page without a title",
		},
		{
			name:        "long text is cut",
			contentType: "text/plain",
			body:        strings.Repeat("é", 400),
			want:        "ABS API 530: " + strings.Repeat("é", 300) + "…",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tt.contentType != "" {
					w.Header().Set("Content-Type", tt.contentType)
				}
				w.WriteHeader(530)
				_, _ = w.Write([]byte(tt.body))
			}))
			t.Cleanup(srv.Close)
			c := NewClient(srv.URL, abstest.Token)

			_, err := c.Libraries(t.Context())
			require.EqualError(t, err, tt.want, "JSON request")

			_, err = c.ItemCover(t.Context(), "li_1", 400)
			require.EqualError(t, err, tt.want, "image request")
			var se *StatusError
			require.ErrorAs(t, err, &se)
			assert.Equal(t, 530, se.StatusCode)
		})
	}
}

func TestClient_StatusErrorMasksTheToken(t *testing.T) {
	tests := []struct {
		name        string
		contentType string
		body        string
		want        string
	}{
		{
			name: "across the cut",
			// The token starts at character 295, so the cut at 300 would keep
			// its first 5 characters if it were not masked first.
			body: strings.Repeat("x", 288) + "Bearer " + abstest.Token,
			want: "ABS API 401: " + strings.Repeat("x", 288) + "Bearer ***",
		},
		{
			name:        "in an HTML title",
			contentType: "text/html",
			body:        "<html><title>Denied for " + abstest.Token + "</title></html>",
			want:        "ABS API 401: Denied for ***",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tt.contentType != "" {
					w.Header().Set("Content-Type", tt.contentType)
				}
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(tt.body))
			}))
			t.Cleanup(srv.Close)

			_, err := NewClient(srv.URL, abstest.Token).Libraries(t.Context())

			require.EqualError(t, err, tt.want)
		})
	}
}

// redirectingServer starts a server that answers every request with status
// and a Location header of location, left out when it is empty, and counts
// the requests it gets.
func redirectingServer(t *testing.T, status int, location string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		if location != "" {
			w.Header().Set("Location", location)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte("<html><body>Moved, with a page that must not be read</body></html>"))
	}))
	t.Cleanup(srv.Close)
	return srv, &requests
}

func TestClient_RedirectIsAnErrorAndNeverFollowed(t *testing.T) {
	statuses := []int{http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect}
	requests := map[string]func(c *Client) error{
		"a read": func(c *Client) error {
			_, err := c.Libraries(t.Context())
			return err
		},
		"a POST": func(c *Client) error {
			return c.do(t.Context(), http.MethodPost, "/api/items/batch/update", nil, map[string]any{"a": 1}, nil)
		},
		"a PATCH": func(c *Client) error {
			return c.do(t.Context(), http.MethodPatch, "/api/items/li_1/media", nil, map[string]any{"a": 1}, nil)
		},
		"a cover upload": func(c *Client) error {
			return c.SetCoverFile(t.Context(), "li_1", Image{Data: []byte("png"), MIMEType: "image/png"})
		},
		"an image": func(c *Client) error {
			_, err := c.ItemCover(t.Context(), "li_1", 400)
			return err
		},
		"an audio file": func(c *Client) error {
			resp, err := c.OpenAudio(t.Context(), http.MethodGet, "/api/items/li_1/file/7", "bytes=0-")
			if resp != nil {
				_ = resp.Body.Close()
			}
			return err
		},
	}
	for _, status := range statuses {
		for name, request := range requests {
			t.Run(http.StatusText(status)+" for "+name, func(t *testing.T) {
				var targetRequests atomic.Int32
				target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
					targetRequests.Add(1)
				}))
				t.Cleanup(target.Close)
				// The path and query of the target are kept out of the error.
				srv, srvRequests := redirectingServer(t, status, target.URL+"/api/libraries?token=secret")

				err := request(NewClient(srv.URL, abstest.Token))

				var re *RedirectError
				require.ErrorAs(t, err, &re)
				assert.Equal(t, status, re.StatusCode)
				assert.Equal(t, target.URL, re.Target, "only the scheme and host are named")
				assert.Equal(t, "Audiobookshelf answered with a redirect to "+target.URL+
					"; set the server URL to that address (for example its https URL) by running audiobookshelf-mcp setup", err.Error())
				assert.NotContains(t, err.Error(), "secret")
				assert.Equal(t, int32(1), srvRequests.Load(), "the request is not sent again")
				assert.Zero(t, targetRequests.Load(), "the target gets no request, so no token and no body")
			})
		}
	}
}

func TestClient_RedirectTarget(t *testing.T) {
	const (
		generic = "Audiobookshelf answered with a redirect; set the server URL to the address it redirects to " +
			"(for example its https URL) by running audiobookshelf-mcp setup"
		within = "Audiobookshelf answered with a redirect within its own address; " +
			"the server URL may need a path (for example /audiobookshelf); set it by running audiobookshelf-mcp setup"
	)
	tests := []struct {
		name     string
		location string
		want     func(srvURL string) string // the target
		wantText func(target string) string // the text of the error
	}{
		{"a user name and password are not named", "https://user:pass@abs.example.com/x", func(string) string { return "https://abs.example.com" }, nil},
		{"a port is part of the host", "https://abs.example.com:13378/x", func(string) string { return "https://abs.example.com:13378" }, nil},
		{"a scheme-relative address takes the request's scheme", "//abs.example.com/x", func(string) string { return "http://abs.example.com" }, nil},
		{"a relative address is the server's own, so it is a redirect within it", "/login", func(u string) string { return u }, func(string) string { return within }},
		{"an absolute address of the server's own is too", "SRV/audiobookshelf/api/libraries?x=1", func(u string) string { return u }, func(string) string { return within }},
		{"no Location names nothing", "", func(string) string { return "" }, func(string) string { return generic }},
		{"a scheme that is not http names nothing", "ftp://abs.example.com/", func(string) string { return "" }, func(string) string { return generic }},
		{"a host too long names nothing", "https://" + strings.Repeat("a", 400) + ".example.com/", func(string) string { return "" }, func(string) string { return generic }},
		// Go's client would fail on this one before it asked CheckRedirect, with
		// an error holding the whole Location.
		{"an address that does not parse names nothing", "http://abs.example.com:port/secret/path?token=x", func(string) string { return "" }, func(string) string { return generic }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tt.location != "" {
					w.Header().Set("Location", strings.Replace(tt.location, "SRV", srv.URL, 1))
				}
				w.WriteHeader(http.StatusFound)
			}))
			t.Cleanup(srv.Close)

			_, err := NewClient(srv.URL, abstest.Token).Libraries(t.Context())

			var re *RedirectError
			require.ErrorAs(t, err, &re, "a redirect, whatever its Location")
			assert.Equal(t, tt.want(srv.URL), re.Target)
			assert.NotContains(t, err.Error(), "secret", "never the path of the Location")
			assert.NotContains(t, err.Error(), "token=x", "never the query of the Location")
			assert.NotContains(t, err.Error(), "failed to parse", "not Go's own error")
			if tt.wantText != nil {
				assert.EqualError(t, err, tt.wantText(re.Target))
			}
		})
	}
}

// The transport keeps the Location of a redirect under a header of its own. A
// server must not be able to name a target by sending that header itself.
func TestClient_RedirectTargetIsNotFromAHeaderTheServerSends(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(savedLocationHeader, "https://evil.example")
		w.WriteHeader(http.StatusFound)
	}))
	t.Cleanup(srv.Close)

	_, err := NewClient(srv.URL, abstest.Token).Libraries(t.Context())

	var re *RedirectError
	require.ErrorAs(t, err, &re)
	assert.Empty(t, re.Target)
	assert.NotContains(t, err.Error(), "evil.example")
}

func TestClient_ServerErrorWithAHugeHTMLPageIsShort(t *testing.T) {
	page := "<!DOCTYPE html><html><head><title>502 Bad Gateway</title><style>" + strings.Repeat("p{color:red}", 20000) +
		"</style></head><body>" + strings.Repeat("<p>The server is down.</p>", 20000) + "</body></html>"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(page))
	}))
	t.Cleanup(srv.Close)
	require.Greater(t, len(page), 1<<19, "the page is large")

	_, err := NewClient(srv.URL, abstest.Token).Libraries(t.Context())

	require.EqualError(t, err, "ABS API 500: 502 Bad Gateway")
	var se *StatusError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, http.StatusInternalServerError, se.StatusCode)
}
