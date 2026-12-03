package tools

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/sierikov/audiobookshelf-mcp/internal/service"
)

// marshalJSON encodes v as JSON without escaping <, > and &, so descriptions
// stay readable and don't grow by six characters per angle bracket. Clients
// read the result as JSON, never as HTML.
func marshalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// textResult returns a successful tool result with text content.
func textResult(text string) (*mcp.CallToolResult, error) {
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: text}},
	}, nil
}

// marshalledResult marshals v as JSON and returns it as a text result.
func marshalledResult(v any) (*mcp.CallToolResult, error) {
	data, err := marshalJSON(v)
	if err != nil {
		return errResult("failed to marshal result: " + err.Error())
	}
	return textResult(string(data))
}

// errResult returns an error tool result (API-level error, not protocol error).
func errResult(msg string) (*mcp.CallToolResult, error) {
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: msg}},
		IsError: true,
	}, nil
}

// What to do when Audiobookshelf refuses a call with a 401 or a 403, which
// failure puts on the last line of the tool error.
const (
	tokenRefusedHint = "The Audiobookshelf token was refused; run audiobookshelf-mcp setup to set a new one."
	permissionHint   = "The Audiobookshelf user lacks a permission this needs (such as Update, Upload or Delete); " +
		"an admin can grant it under Settings → Users."
)

// failure returns the error result for a call that failed with err: prefix
// and the text of err, and, when err holds a 401 or a 403 from Audiobookshelf,
// a last line saying what to do about it. Every tool turns the error of a
// service into text here, so none needs to know the hints.
func failure(prefix string, err error) (*mcp.CallToolResult, error) {
	return errResult(withHint(prefix+err.Error(), err))
}

// withHint returns msg, the text of err, with the hint for err's status on a
// line of its own at the end when Audiobookshelf answered 401 or 403. Any
// other error leaves msg as it is. A 403 that a tool has its own sentence for
// never gets here: that tool builds its message without err.
func withHint(msg string, err error) string {
	switch service.APIStatus(err) {
	case http.StatusUnauthorized:
		return strings.TrimRight(msg, "\n") + "\n" + tokenRefusedHint
	case http.StatusForbidden:
		return strings.TrimRight(msg, "\n") + "\n" + permissionHint
	}
	return msg
}
