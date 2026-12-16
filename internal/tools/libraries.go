package tools

import (
	"context"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/sierikov/audiobookshelf-mcp/internal/service"
)

// LibraryTools returns the tools in the libraries toolset.
func LibraryTools(svc LibraryService) []ServerTool {
	return []ServerTool{
		listLibraries(svc),
		searchLibrary(svc),
		listLibraryItems(svc),
	}
}

type librarySummary struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	MediaType string `json:"mediaType"`
}

// libraryListOutput is list_libraries' answer. MCP wants an object, so the
// list is wrapped; it is [] when there are no libraries.
type libraryListOutput struct {
	Libraries []librarySummary `json:"libraries"`
}

func listLibraries(svc LibraryService) ServerTool {
	var out output[libraryListOutput]
	return ServerTool{
		Toolset: metaLibraries,
		Tool: mcp.Tool{
			Name:        "list_libraries",
			Title:       "List libraries",
			Description: "List all audiobook and podcast libraries",
			Annotations: readAnnotations(),
			InputSchema: &jsonschema.Schema{
				Type:       "object",
				Properties: map[string]*jsonschema.Schema{},
			},
			OutputSchema: out.schema(),
		},
		Handler: func(ctx context.Context, req *mcp.CallToolRequest, args map[string]any) (*mcp.CallToolResult, error) {
			libs, err := svc.List(ctx)
			if err != nil {
				return failure(ctx, "failed to list libraries: ", err)
			}

			summaries := make([]librarySummary, len(libs))
			for i, lib := range libs {
				summaries[i] = librarySummary{ID: lib.ID, Name: lib.Name, MediaType: lib.MediaType}
			}
			return out.result(libraryListOutput{Libraries: summaries})
		},
	}
}

type searchResultItem struct {
	Type     string `json:"type"`
	ID       string `json:"id"`
	Title    string `json:"title"`
	Author   string `json:"author,omitempty"`
	Duration string `json:"duration,omitempty"`
}

// searchResultsOutput is search_library's answer: the hits, [] when there are
// none.
type searchResultsOutput struct {
	Results []searchResultItem `json:"results"`
}

func searchLibrary(svc LibraryService) ServerTool {
	var out output[searchResultsOutput]
	return ServerTool{
		Toolset: metaLibraries,
		Tool: mcp.Tool{
			Name:        "search_library",
			Title:       "Search a library",
			Description: "Search a library for audiobooks or podcasts by title, author, or narrator. An author result's id goes to get_author for that author's books.",
			Annotations: readAnnotations(),
			InputSchema: &jsonschema.Schema{
				Type: "object",
				Properties: map[string]*jsonschema.Schema{
					"libraryId": libraryIDSchema(),
					"query": {
						Type:        "string",
						Description: "Search term (title, author, narrator)",
					},
					"limit": limitSchema("Max results (default 10)"),
				},
				Required: []string{"libraryId", "query"},
			},
			OutputSchema: out.schema(),
		},
		Handler: func(ctx context.Context, req *mcp.CallToolRequest, args map[string]any) (*mcp.CallToolResult, error) {
			libraryID, err := RequiredParam[string](args, "libraryId")
			if err != nil {
				return errResult(err.Error())
			}
			query, err := RequiredParam[string](args, "query")
			if err != nil {
				return errResult(err.Error())
			}
			limit := OptionalIntParam(args, "limit", 10)

			hits, err := svc.Search(ctx, libraryID, query, limit)
			if err != nil {
				return failure(ctx, "search failed: ", err)
			}
			results := make([]searchResultItem, len(hits))
			for i, h := range hits {
				results[i] = searchResultItem{
					Type:     h.Type,
					ID:       h.ID,
					Title:    h.Title,
					Author:   h.Author,
					Duration: itemDuration(h.Item),
				}
			}
			return out.result(searchResultsOutput{Results: results})
		},
	}
}

type libraryItemSummary struct {
	ID        string `json:"id"`
	MediaType string `json:"mediaType"`
	Title     string `json:"title"`
	Author    string `json:"author,omitempty"`
	Duration  string `json:"duration,omitempty"`
}

func toLibraryItemSummary(it service.Item) libraryItemSummary {
	return libraryItemSummary{
		ID:        it.ID,
		MediaType: it.MediaType,
		Title:     it.Title,
		Author:    it.Author,
		Duration:  itemDuration(it),
	}
}

// libraryItemsOutput is list_library_items' answer: one page of items.
type libraryItemsOutput struct {
	Items []libraryItemSummary `json:"items"`
	Total int                  `json:"total"`
	Page  int                  `json:"page"`
}

func listLibraryItems(svc LibraryService) ServerTool {
	var out output[libraryItemsOutput]
	return ServerTool{
		Toolset: metaLibraries,
		Tool: mcp.Tool{
			Name:        "list_library_items",
			Title:       "List library items",
			Description: "List items in a library with pagination",
			Annotations: readAnnotations(),
			InputSchema: &jsonschema.Schema{
				Type: "object",
				Properties: map[string]*jsonschema.Schema{
					"libraryId": libraryIDSchema(),
					"limit":     limitSchema("Max items per page (default 20)"),
					"page":      pageSchema(),
					"sort": {
						Type:        "string",
						Description: "Sort field (e.g. media.metadata.title)",
					},
				},
				Required: []string{"libraryId"},
			},
			OutputSchema: out.schema(),
		},
		Handler: func(ctx context.Context, req *mcp.CallToolRequest, args map[string]any) (*mcp.CallToolResult, error) {
			libraryID, err := RequiredParam[string](args, "libraryId")
			if err != nil {
				return errResult(err.Error())
			}
			page := pageParams(args, 20)
			sort, _ := OptionalParam[string](args, "sort")

			res, err := svc.Items(ctx, libraryID, page, sort)
			if err != nil {
				return failure(ctx, "failed to list items: ", err)
			}

			items := make([]libraryItemSummary, 0, len(res.Items))
			for _, it := range res.Items {
				items = append(items, toLibraryItemSummary(it))
			}
			return out.result(libraryItemsOutput{Items: items, Total: res.Total, Page: res.Page})
		},
	}
}

// pageParams reads the optional "limit" (default defaultLimit) and "page"
// (default 0) arguments shared by the paginated list tools.
func pageParams(args map[string]any, defaultLimit int) service.Page {
	return service.Page{Limit: OptionalIntParam(args, "limit", defaultLimit), Page: OptionalIntParam(args, "page", 0)}
}
