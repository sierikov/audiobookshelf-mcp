package tools

import (
	"context"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/sierikov/audiobookshelf-mcp/internal/service"
)

// PlaybackTools returns the tools in the playback toolset.
func PlaybackTools(svc PlaybackService) []ServerTool {
	return []ServerTool{
		getListeningStats(svc),
		getListeningSessions(svc),
		getMediaProgress(svc),
	}
}

type listeningStatsOutput struct {
	TotalTime      string            `json:"totalTime"`
	Today          string            `json:"today"`
	DayOfWeek      map[string]string `json:"dayOfWeek,omitempty"`
	RecentSessions []sessionSummary  `json:"recentSessions,omitempty"`
}

func getListeningStats(svc PlaybackService) ServerTool {
	var out output[listeningStatsOutput]
	return ServerTool{
		Toolset: metaPlayback,
		Tool: mcp.Tool{
			Name:        "get_listening_stats",
			Title:       "Get listening stats",
			Description: "Get your overall listening statistics including total time and daily breakdown",
			Annotations: readAnnotations(),
			InputSchema: &jsonschema.Schema{
				Type:       "object",
				Properties: map[string]*jsonschema.Schema{},
			},
			OutputSchema: out.schema(),
		},
		Handler: func(ctx context.Context, req *mcp.CallToolRequest, args map[string]any) (*mcp.CallToolResult, error) {
			stats, err := svc.Stats(ctx)
			if err != nil {
				return failure(ctx, "failed to get listening stats: ", err)
			}

			answer := listeningStatsOutput{
				TotalTime: FormatDuration(stats.Total),
				Today:     FormatDuration(stats.Today),
			}
			if len(stats.DayOfWeek) > 0 {
				answer.DayOfWeek = make(map[string]string, len(stats.DayOfWeek))
				for day, d := range stats.DayOfWeek {
					answer.DayOfWeek[day] = FormatDuration(d)
				}
			}
			for _, s := range stats.RecentSessions {
				answer.RecentSessions = append(answer.RecentSessions, toSessionSummary(s))
			}
			return out.result(answer)
		},
	}
}

type sessionSummary struct {
	DisplayTitle  string `json:"displayTitle"`
	DisplayAuthor string `json:"displayAuthor,omitempty"`
	Duration      string `json:"duration"`
	Date          string `json:"date"`
}

func toSessionSummary(s service.Session) sessionSummary {
	return sessionSummary{
		DisplayTitle:  s.Title,
		DisplayAuthor: s.Author,
		Duration:      FormatDuration(s.Duration),
		Date:          FormatTimestamp(s.StartedAt),
	}
}

// sessionListOutput is get_listening_sessions' answer.
type sessionListOutput struct {
	Sessions []sessionSummary `json:"sessions"`
	Total    int              `json:"total"`
}

func getListeningSessions(svc PlaybackService) ServerTool {
	var out output[sessionListOutput]
	return ServerTool{
		Toolset: metaPlayback,
		Tool: mcp.Tool{
			Name:        "get_listening_sessions",
			Title:       "List listening sessions",
			Description: "Get your recent listening sessions with titles, dates, and durations",
			Annotations: readAnnotations(),
			InputSchema: &jsonschema.Schema{
				Type: "object",
				Properties: map[string]*jsonschema.Schema{
					"limit": limitSchema("Max sessions to return (default 25)"),
				},
			},
			OutputSchema: out.schema(),
		},
		Handler: func(ctx context.Context, req *mcp.CallToolRequest, args map[string]any) (*mcp.CallToolResult, error) {
			limit := OptionalIntParam(args, "limit", 25)

			page, err := svc.Sessions(ctx, limit)
			if err != nil {
				return failure(ctx, "failed to get listening sessions: ", err)
			}

			sessions := make([]sessionSummary, 0, len(page.Sessions))
			for _, s := range page.Sessions {
				sessions = append(sessions, toSessionSummary(s))
			}
			return out.result(sessionListOutput{Sessions: sessions, Total: page.Total})
		},
	}
}

type progressOutput struct {
	Progress    string `json:"progress"`
	CurrentTime string `json:"currentTime"`
	Duration    string `json:"duration"`
	IsFinished  bool   `json:"isFinished"`
	LastUpdate  string `json:"lastUpdate,omitempty"`
	StartedAt   string `json:"startedAt,omitempty"`
}

func getMediaProgress(svc PlaybackService) ServerTool {
	var out output[progressOutput]
	return ServerTool{
		Toolset: metaPlayback,
		Tool: mcp.Tool{
			Name:        "get_media_progress",
			Title:       "Get listening progress",
			Description: "Get your reading/listening progress for a specific audiobook or podcast episode",
			Annotations: readAnnotations(),
			InputSchema: &jsonschema.Schema{
				Type: "object",
				Properties: map[string]*jsonschema.Schema{
					"itemId": {
						Type:        "string",
						Description: "Library item ID",
					},
					"episodeId": {
						Type:        "string",
						Description: "Episode ID (for podcasts)",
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
			episodeID, _ := OptionalParam[string](args, "episodeId")

			p, err := svc.Progress(ctx, itemID, episodeID)
			if err != nil {
				return failure(ctx, "failed to get media progress: ", err)
			}

			return out.result(progressOutput{
				Progress:    FormatProgress(p.Fraction),
				CurrentTime: FormatDuration(p.CurrentTime),
				Duration:    FormatDuration(p.Duration),
				IsFinished:  p.IsFinished,
				LastUpdate:  FormatTimestamp(p.LastUpdate),
				StartedAt:   FormatTimestamp(p.StartedAt),
			})
		},
	}
}
