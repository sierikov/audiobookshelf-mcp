package tools

import (
	"context"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// BrowseTools returns the tools in the browse toolset.
func BrowseTools(svc BrowseService) []ServerTool {
	return []ServerTool{
		listSeries(svc),
		getSeries(svc),
		getAuthor(svc),
		listCollections(svc),
	}
}

type seriesSummary struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	NumBooks int    `json:"numBooks"`
}

// seriesListOutput is list_series' answer: one page of series.
type seriesListOutput struct {
	Series []seriesSummary `json:"series"`
	Total  int             `json:"total"`
}

func listSeries(svc BrowseService) ServerTool {
	var out output[seriesListOutput]
	return ServerTool{
		Toolset: metaBrowse,
		Tool: mcp.Tool{
			Name:        "list_series",
			Title:       "List series",
			Description: "List all series in a library",
			Annotations: readAnnotations(),
			InputSchema: &jsonschema.Schema{
				Type: "object",
				Properties: map[string]*jsonschema.Schema{
					"libraryId": libraryIDSchema(),
					"limit":     limitSchema("Max results per page (default 20)"),
					"page":      pageSchema(),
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

			res, err := svc.ListSeries(ctx, libraryID, page)
			if err != nil {
				return failure(ctx, "failed to list series: ", err)
			}

			series := make([]seriesSummary, 0, len(res.Series))
			for _, s := range res.Series {
				series = append(series, seriesSummary{ID: s.ID, Name: s.Name, NumBooks: s.NumBooks})
			}
			return out.result(seriesListOutput{Series: series, Total: res.Total})
		},
	}
}

// seriesBook is a book of a series; Sequence is left out for a book without a number.
type seriesBook struct {
	libraryItemSummary
	Sequence string `json:"sequence,omitempty"`
}

type seriesDetail struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Description string       `json:"description,omitempty"`
	Books       []seriesBook `json:"books"`
}

func getSeries(svc BrowseService) ServerTool {
	var out output[seriesDetail]
	return ServerTool{
		Toolset: metaBrowse,
		Tool: mcp.Tool{
			Name:        "get_series",
			Title:       "Get a series",
			Description: "Get details of a series including its books, in reading order, each with its number in the series when it has one",
			Annotations: readAnnotations(),
			InputSchema: &jsonschema.Schema{
				Type: "object",
				Properties: map[string]*jsonschema.Schema{
					"seriesId": {
						Type:        "string",
						Description: "Series ID (from list_series or search_library)",
					},
				},
				Required: []string{"seriesId"},
			},
			OutputSchema: out.schema(),
		},
		Handler: func(ctx context.Context, req *mcp.CallToolRequest, args map[string]any) (*mcp.CallToolResult, error) {
			seriesID, err := RequiredParam[string](args, "seriesId")
			if err != nil {
				return errResult(err.Error())
			}

			s, err := svc.Series(ctx, seriesID)
			if err != nil {
				return failure(ctx, "failed to get series: ", err)
			}

			detail := seriesDetail{ID: s.ID, Name: s.Name, Description: s.Description, Books: make([]seriesBook, 0, len(s.Books))}
			for _, b := range s.Books {
				detail.Books = append(detail.Books, seriesBook{libraryItemSummary: toLibraryItemSummary(b.Item), Sequence: b.Sequence})
			}
			return out.result(detail)
		},
	}
}

// authorBook is a book of an author, as compact as a list line can be: its ID
// for get_item, its title, the series it is in with its number there, and its
// duration.
type authorBook struct {
	ID       string         `json:"id"`
	Title    string         `json:"title"`
	Series   []seriesOutput `json:"series,omitempty"`
	Duration string         `json:"duration,omitempty"`
}

// authorDetail is an author as get_author shows them. NumBooks is the number
// of books listed.
type authorDetail struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Description string       `json:"description,omitempty"`
	NumBooks    int          `json:"numBooks"`
	Books       []authorBook `json:"books,omitempty"`
}

func getAuthor(svc BrowseService) ServerTool {
	var out output[authorDetail]
	return ServerTool{
		Toolset: metaBrowse,
		Tool: mcp.Tool{
			Name:        "get_author",
			Title:       "Get an author",
			Description: "Get details about an author including their books, each with its series and its number in the series when it has one",
			Annotations: readAnnotations(),
			InputSchema: &jsonschema.Schema{
				Type: "object",
				Properties: map[string]*jsonschema.Schema{
					"authorId": {
						Type:        "string",
						Description: "Author ID (from search_library)",
					},
				},
				Required: []string{"authorId"},
			},
			OutputSchema: out.schema(),
		},
		Handler: func(ctx context.Context, req *mcp.CallToolRequest, args map[string]any) (*mcp.CallToolResult, error) {
			authorID, err := RequiredParam[string](args, "authorId")
			if err != nil {
				return errResult(err.Error())
			}

			a, err := svc.Author(ctx, authorID)
			if err != nil {
				return failure(ctx, "failed to get author: ", err)
			}

			detail := authorDetail{ID: a.ID, Name: a.Name, Description: a.Description, NumBooks: len(a.Books)}
			for _, b := range a.Books {
				detail.Books = append(detail.Books, authorBook{
					ID: b.ID, Title: b.Title, Series: toSeriesOutput(b.Series), Duration: itemDuration(b.Item),
				})
			}
			return out.result(detail)
		},
	}
}

type collectionSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	NumBooks    int    `json:"numBooks"`
}

// collectionListOutput is list_collections' answer: one page of collections.
type collectionListOutput struct {
	Collections []collectionSummary `json:"collections"`
	Total       int                 `json:"total"`
}

func listCollections(svc BrowseService) ServerTool {
	var out output[collectionListOutput]
	return ServerTool{
		Toolset: metaBrowse,
		Tool: mcp.Tool{
			Name:        "list_collections",
			Title:       "List collections",
			Description: "List collections in a library",
			Annotations: readAnnotations(),
			InputSchema: &jsonschema.Schema{
				Type: "object",
				Properties: map[string]*jsonschema.Schema{
					"libraryId": libraryIDSchema(),
					"limit":     limitSchema("Max results per page (default 20)"),
					"page":      pageSchema(),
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

			res, err := svc.Collections(ctx, libraryID, page)
			if err != nil {
				return failure(ctx, "failed to list collections: ", err)
			}

			collections := make([]collectionSummary, 0, len(res.Collections))
			for _, c := range res.Collections {
				collections = append(collections, collectionSummary{
					ID: c.ID, Name: c.Name, Description: c.Description, NumBooks: c.NumBooks,
				})
			}
			return out.result(collectionListOutput{Collections: collections, Total: res.Total})
		},
	}
}
