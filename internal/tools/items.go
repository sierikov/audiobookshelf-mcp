package tools

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/sierikov/audiobookshelf-mcp/internal/service"
)

// ItemTools returns the tools in the items toolset.
func ItemTools(svc ItemService) []ServerTool {
	return []ServerTool{
		getItem(svc),
		getItemsInProgress(svc),
	}
}

// itemDetail is an item as get_item shows it. For a book, authors, narrators
// and series are lists in the shape update_items takes, always there and []
// when empty; a podcast has none of them.
type itemDetail struct {
	ID            string         `json:"id"`
	MediaType     string         `json:"mediaType"`
	Title         string         `json:"title"`
	Subtitle      string         `json:"subtitle,omitempty"`
	Author        string         `json:"author,omitempty"`
	Narrator      string         `json:"narrator,omitempty"`
	Authors       []string       `json:"authors,omitzero"`
	Narrators     []string       `json:"narrators,omitzero"`
	Series        []seriesOutput `json:"series,omitzero"`
	Description   string         `json:"description,omitempty"`
	Duration      string         `json:"duration,omitempty"`
	PublishedYear string         `json:"publishedYear,omitempty"`
	Publisher     string         `json:"publisher,omitempty"`
	Genres        []string       `json:"genres,omitempty"`
	Tags          []string       `json:"tags,omitempty"`
	Language      string         `json:"language,omitempty"`
	NumEpisodes   int            `json:"numEpisodes,omitempty"`
}

func getItem(svc ItemService) ServerTool {
	var out output[itemDetail]
	return ServerTool{
		Toolset: metaItems,
		Tool: mcp.Tool{
			Name:        "get_item",
			Title:       "Get an item",
			Description: "Get detailed information about an audiobook or podcast by its item ID",
			Annotations: readAnnotations(),
			InputSchema: &jsonschema.Schema{
				Type: "object",
				Properties: map[string]*jsonschema.Schema{
					"itemId": {
						Type:        "string",
						Description: "Library item ID",
					},
				},
				Required: []string{"itemId"},
			},
			OutputSchema: out.schema(),
		},
		Handler: func(ctx context.Context, req *mcp.CallToolRequest, args map[string]any) (*mcp.CallToolResult, error) {
			itemID, err := RequiredParam[string](args, "itemId")
			if err != nil {
				return errResult(err.Error())
			}

			d, err := svc.Get(ctx, itemID)
			var mediaErr *service.MediaError
			switch {
			case errors.As(err, &mediaErr):
				return errResult(fmt.Sprintf("failed to parse %s media: %v", mediaErr.MediaType, mediaErr.Err))
			case err != nil:
				return failure(ctx, "failed to get item: ", err)
			}

			return out.result(itemDetail{
				ID:            d.ID,
				MediaType:     d.MediaType,
				Title:         d.Title,
				Subtitle:      d.Subtitle,
				Author:        d.Author,
				Narrator:      d.Narrator,
				Authors:       d.Authors,
				Narrators:     d.Narrators,
				Series:        toSeriesOutput(d.Series),
				Description:   d.Description,
				Duration:      itemDuration(d.Item),
				PublishedYear: d.PublishedYear,
				Publisher:     d.Publisher,
				Genres:        d.Genres,
				Tags:          d.Tags,
				Language:      d.Language,
				NumEpisodes:   d.NumEpisodes,
			})
		},
	}
}

type inProgressItem struct {
	ID            string `json:"id"`
	Title         string `json:"title"`
	Author        string `json:"author,omitempty"`
	Duration      string `json:"duration,omitempty"`
	Progress      string `json:"progress"`
	TimeRemaining string `json:"timeRemaining,omitempty"`
}

func toInProgressItem(it service.InProgressItem) inProgressItem {
	out := inProgressItem{
		ID:       it.ID,
		Title:    it.Title,
		Author:   it.Author,
		Duration: itemDuration(it.Item),
	}
	if p := it.Progress; p != nil {
		out.Progress = FormatProgress(p.Fraction)
		if p.Remaining > 0 {
			out.TimeRemaining = FormatDuration(p.Remaining)
		}
	}
	return out
}

// inProgressOutput is get_items_in_progress' answer: the items, [] when
// nothing is in progress.
type inProgressOutput struct {
	Items []inProgressItem `json:"items"`
}

func getItemsInProgress(svc ItemService) ServerTool {
	var out output[inProgressOutput]
	return ServerTool{
		Toolset: metaItems,
		Tool: mcp.Tool{
			Name:        "get_items_in_progress",
			Title:       "List items in progress",
			Description: "Get audiobooks and podcasts currently being listened to",
			Annotations: readAnnotations(),
			InputSchema: &jsonschema.Schema{
				Type: "object",
				Properties: map[string]*jsonschema.Schema{
					"limit": limitSchema("Max items to return (default 25)"),
				},
			},
			OutputSchema: out.schema(),
		},
		Handler: func(ctx context.Context, req *mcp.CallToolRequest, args map[string]any) (*mcp.CallToolResult, error) {
			limit := OptionalIntParam(args, "limit", 25)

			inProgress, err := svc.InProgress(ctx, limit)
			if err != nil {
				return failure(ctx, "failed to get items in progress: ", err)
			}

			items := make([]inProgressItem, 0, len(inProgress))
			for _, it := range inProgress {
				items = append(items, toInProgressItem(it))
			}
			return out.result(inProgressOutput{Items: items})
		},
	}
}
