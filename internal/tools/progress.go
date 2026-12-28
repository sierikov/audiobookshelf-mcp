package tools

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// progressSender returns a function that sends the client a
// notifications/progress for the call req, or nil when the call carries no
// progress token. Some clients wait longer for a call that reports progress.
// A notification that can't be sent is dropped.
func progressSender(ctx context.Context, req *mcp.CallToolRequest) func(progress, total float64, message string) {
	if req == nil || req.Params == nil || req.Session == nil {
		return nil
	}
	token := req.Params.GetProgressToken()
	if token == nil {
		return nil
	}
	return func(progress, total float64, message string) {
		_ = req.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
			ProgressToken: token, Progress: progress, Total: total, Message: message,
		})
	}
}
