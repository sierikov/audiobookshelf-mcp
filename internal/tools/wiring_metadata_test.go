package tools

import (
	"testing"

	"github.com/stretchr/testify/suite"

	"github.com/sierikov/audiobookshelf-mcp/internal/abs/abstest"
)

type MetadataWiringSuite struct {
	wiringSuite
}

func TestMetadataSuite(t *testing.T) {
	suite.Run(t, new(MetadataWiringSuite))
}

// routeSolaris serves one Russian book with one genre and accepts the batch update.
func (s *MetadataWiringSuite) routeSolaris() {
	s.routes["/api/items/batch/get"] = map[string]any{
		"libraryItems": []any{
			abstest.BookWithMetadata("li_1", "Солярис", []string{"Научная фантастика"}, nil, "", ""),
		},
	}
	s.routes["/api/items/batch/update"] = map[string]any{"success": true, "updates": 1}
}

func (s *MetadataWiringSuite) TestAddGenres_FullStack() {
	s.routeSolaris()
	s.StartServer()

	result := s.callTool("add_genres", map[string]any{
		"itemIds": []any{"li_1"},
		"genres":  []any{"Science Fiction"},
	})

	s.Require().False(result.IsError, resultText(result))
	s.JSONEq(`[{"id":"li_1","mediaPayload":{"metadata":{"genres":["Научная фантастика","Science Fiction"]}}}]`,
		string(s.srv.LastBody()))

	var out struct {
		Changed int `json:"changed"`
	}
	s.resultJSON(result, &out)
	s.Equal(1, out.Changed)
}

func (s *MetadataWiringSuite) TestUpdateItems_FullStack() {
	s.routeSolaris()
	s.StartServer()

	result := s.callTool("update_items", map[string]any{
		"items": []any{map[string]any{"itemId": "li_1", "language": "Russian"}},
	})

	s.Require().False(result.IsError, resultText(result))
	s.JSONEq(`[{"id":"li_1","mediaPayload":{"metadata":{"language":"Russian"}}}]`,
		string(s.srv.LastBodyFor("/api/items/batch/update")))

	var out struct {
		Changed int `json:"changed"`
	}
	s.resultJSON(result, &out)
	s.Equal(1, out.Changed)
}

func (s *MetadataWiringSuite) TestUpdateItems_SubtitleFullStack() {
	// A book with a junk subtitle, which the user wants gone.
	s.routes["/api/items/batch/get"] = map[string]any{"libraryItems": []any{map[string]any{
		"id": "li_1", "mediaType": "book",
		"media": map[string]any{"metadata": map[string]any{"title": "Солярис", "subtitle": "[роман]"}},
	}}}
	s.routes["/api/items/batch/update"] = map[string]any{"success": true, "updates": 1}
	s.StartServer()

	result := s.callTool("update_items", map[string]any{
		"items": []any{map[string]any{"itemId": "li_1", "subtitle": ""}},
	})

	s.Require().False(result.IsError, resultText(result))
	s.JSONEq(`[{"id":"li_1","mediaPayload":{"metadata":{"subtitle":""}}}]`,
		string(s.srv.LastBodyFor("/api/items/batch/update")), "a removed subtitle goes out as an empty string, and nothing else")

	var out struct {
		Changed int `json:"changed"`
		Items   []struct {
			Previous map[string]any `json:"previous"`
		} `json:"items"`
	}
	s.resultJSON(result, &out)
	s.Equal(1, out.Changed)
	s.Require().Len(out.Items, 1)
	s.Equal(map[string]any{"subtitle": "[роман]"}, out.Items[0].Previous, "the subtitle that was there, and no other field")
}

func (s *MetadataWiringSuite) TestUpdateItems_TitleFullStack() {
	// A book with a typo in its title.
	s.routes["/api/items/batch/get"] = map[string]any{"libraryItems": []any{map[string]any{
		"id": "li_1", "mediaType": "book",
		"media": map[string]any{"metadata": map[string]any{"title": "Неотопырь", "publisher": "Азбука", "publishedYear": "2009"}},
	}}}
	s.routes["/api/items/batch/update"] = map[string]any{"success": true, "updates": 1}
	s.StartServer()

	result := s.callTool("update_items", map[string]any{
		"items": []any{map[string]any{"itemId": "li_1", "title": "Нетопырь", "publishedYear": "2010"}},
	})

	s.Require().False(result.IsError, resultText(result))
	s.JSONEq(`[{"id":"li_1","mediaPayload":{"metadata":{"title":"Нетопырь","publishedYear":"2010"}}}]`,
		string(s.srv.LastBodyFor("/api/items/batch/update")), "the new title and year, and nothing else")

	var out struct {
		Items []struct {
			Previous map[string]any `json:"previous"`
		} `json:"items"`
	}
	s.resultJSON(result, &out)
	s.Require().Len(out.Items, 1)
	s.Equal(map[string]any{"title": "Неотопырь", "publishedYear": "2009"}, out.Items[0].Previous, "the title and year that were there, and no other field")
}

func (s *MetadataWiringSuite) TestUpdateItems_SeriesFullStack() {
	s.routeSolaris()
	s.StartServer()

	result := s.callTool("update_items", map[string]any{
		"items": []any{map[string]any{
			"itemId": "li_1",
			"series": []any{map[string]any{"name": "Holly Gibney", "sequence": "3"}},
		}},
	})

	s.Require().False(result.IsError, resultText(result))
	s.JSONEq(`[{"id":"li_1","mediaPayload":{"metadata":{"series":[{"name":"Holly Gibney","sequence":"3"}]}}}]`,
		string(s.srv.LastBodyFor("/api/items/batch/update")))

	var out struct {
		Changed int `json:"changed"`
		Items   []struct {
			Previous map[string]any `json:"previous"`
		} `json:"items"`
	}
	s.resultJSON(result, &out)
	s.Equal(1, out.Changed)
	s.Require().Len(out.Items, 1)
	s.Equal([]any{}, out.Items[0].Previous["series"], "a book with no series shows [], not null")
}

// TestFindItems_TheOnlyBookLibraryFullStack: without a libraryId, find_items
// reads the one book library, leaving the podcast library alone.
func (s *MetadataWiringSuite) TestFindItems_TheOnlyBookLibraryFullStack() {
	s.routes["/api/libraries"] = map[string]any{
		"libraries": []map[string]any{
			abstest.Library("lib-p", "Podcasts", "podcast"),
			abstest.Library("lib-1", "Audiobooks", "book"),
		},
	}
	s.routes["/api/libraries/lib-1/items"] = map[string]any{
		"results": []any{abstest.BookWithMetadata("li_1", "Солярис", []string{"Научная фантастика"}, nil, "", "")},
		"total":   1,
	}
	s.StartServer()

	result := s.callTool("find_items", map[string]any{})

	s.Require().False(result.IsError, resultText(result))
	var out struct {
		Total int `json:"total"`
		Items []struct {
			ItemID string `json:"itemId"`
		} `json:"items"`
	}
	s.resultJSON(result, &out)
	s.Equal(1, out.Total)
	s.Require().Len(out.Items, 1)
	s.Equal("li_1", out.Items[0].ItemID)
}
