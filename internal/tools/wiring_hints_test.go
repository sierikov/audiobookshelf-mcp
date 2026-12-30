package tools

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/sierikov/audiobookshelf-mcp/internal/abs"
	"github.com/sierikov/audiobookshelf-mcp/internal/abs/abstest"
	"github.com/sierikov/audiobookshelf-mcp/internal/service"
)

// HintsWiringSuite checks, on the real services and client, what a tool error
// says when Audiobookshelf refuses a call.
type HintsWiringSuite struct {
	wiringSuite
}

func TestHintsSuite(t *testing.T) {
	suite.Run(t, new(HintsWiringSuite))
}

const (
	tokenHint = "Audiobookshelf refused the API key. Audiobookshelf 3 no longer takes the old per-user API token: " +
		"an admin can create an API key under Settings → API Keys; then run audiobookshelf-mcp setup to save it."
	permHint = "The Audiobookshelf user lacks a permission this needs (such as Update, Upload or Delete); " +
		"an admin can grant it under Settings → Users."
)

func (s *HintsWiringSuite) TestRefusedTokenOnARead() {
	s.routes["/api/libraries"] = abstest.Raw{Status: http.StatusUnauthorized, ContentType: "text/plain", Body: []byte("Unauthorized")}
	s.StartServer()

	result := s.callTool("list_libraries", nil)

	assertToolError(s.T(), "failed to list libraries: ABS API 401: Unauthorized\n"+tokenHint, result)
}

func (s *HintsWiringSuite) TestMissingPermissionOnARead() {
	s.routes["/api/items/li_1"] = abstest.Raw{
		Status: http.StatusForbidden, ContentType: "text/html", Body: []byte("<html><head><title>Forbidden</title></head></html>"),
	}
	s.StartServer()

	result := s.callTool("get_item", map[string]any{"itemId": "li_1"})

	assertToolError(s.T(), "failed to get item: ABS API 403: Forbidden\n"+permHint, result)
}

func (s *HintsWiringSuite) TestMissingPermissionOnAWrite() {
	s.routes["/api/items/batch/get"] = map[string]any{"libraryItems": []any{
		abstest.BookWithMetadata("li_1", "Солярис", []string{"Научная фантастика"}, nil, "", ""),
	}}
	s.routes["/api/items/batch/update"] = abstest.Raw{Status: http.StatusForbidden, ContentType: "text/plain", Body: []byte("Forbidden")}
	s.StartServer()

	result := s.callTool("add_genres", map[string]any{"itemIds": []any{"li_1"}, "genres": []any{"Science Fiction"}})

	s.True(result.IsError)
	s.Contains(resultText(result), "ABS API 403: Forbidden")
	s.True(strings.HasSuffix(resultText(result), "\n"+permHint), "the hint is the last line: %s", resultText(result))
}

func (s *HintsWiringSuite) TestAnotherStatusGetsNoHint() {
	s.routes["/api/items/li_1"] = abstest.Raw{Status: http.StatusInternalServerError, ContentType: "text/plain", Body: []byte("boom")}
	s.StartServer()

	result := s.callTool("get_item", map[string]any{"itemId": "li_1"})

	assertToolError(s.T(), "failed to get item: ABS API 500: boom", result)
}

// A write that Audiobookshelf answers with a redirect fails with the redirect
// error and is never sent on: the address it points to gets no request, so it
// never sees the token or the book's new values.
func TestRedirectedWriteFailsAndIsNotFollowed(t *testing.T) {
	var targetRequests atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { targetRequests.Add(1) }))
	t.Cleanup(target.Close)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/items/batch/get":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"libraryItems":[{"id":"li_1","mediaType":"book","media":{"metadata":{"title":"Солярис","genres":[]}}}]}`))
		default:
			w.Header().Set("Location", target.URL+r.URL.Path+"?secret=1")
			w.WriteHeader(http.StatusTemporaryRedirect)
		}
	}))
	t.Cleanup(srv.Close)
	tools := MetadataTools(service.NewMetadata(abs.NewClient(srv.URL, abstest.Token)))

	result := call(t, tools, "add_genres", map[string]any{"itemIds": []any{"li_1"}, "genres": []any{"Science Fiction"}})

	require.True(t, result.IsError)
	text := resultText(result)
	assert.Contains(t, text, "Audiobookshelf answered with a redirect to "+target.URL+
		"; set the server URL to that address (for example its https URL) by running audiobookshelf-mcp setup")
	assert.NotContains(t, text, "secret=1", "only the scheme and host are named")
	assert.NotContains(t, text, "refused the API key", "a redirect gets no 401 hint")
	assert.Zero(t, targetRequests.Load())
}
