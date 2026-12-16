package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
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

// output ties a tool's output schema to the answers its handler gives: both
// come from T, so the schema can't drift from the answers. A tool declares
// one, as var out output[T], then sets OutputSchema: out.schema() and
// answers with out.result(v).
type output[T any] struct{}

// schema returns the output schema inferred from T. Structs infer as closed
// objects, and fields with omitempty or omitzero as optional. A T without a
// schema, or whose schema is not an object, is a programming error, so schema
// panics: MCP requires an object at the root, and clients fail a call whose
// structured content is a list.
func (output[T]) schema() *jsonschema.Schema {
	s, err := jsonschema.For[T](nil)
	if err != nil {
		panic(err)
	}
	if s.Type != "object" {
		panic(fmt.Sprintf("output schema of %s has type %q, want \"object\"", reflect.TypeFor[T](), s.Type))
	}
	return s
}

// result returns the successful answer v twice, as structuredContent and as
// one text block with the same JSON. Both come from one encoding, so they
// can't disagree, and the text stays as marshalJSON writes it. go-sdk's own
// typed tools store a json.RawMessage the same way.
func (output[T]) result(v T) (*mcp.CallToolResult, error) {
	data, err := marshalJSON(v)
	if err != nil {
		return errResult("failed to marshal result: " + err.Error())
	}
	return &mcp.CallToolResult{
		Content:           []mcp.Content{&mcp.TextContent{Text: string(data)}},
		StructuredContent: json.RawMessage(data),
	}, nil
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

// idSources are the tools that give each kind of id, in the order a hint
// names them.
var idSources = map[service.IDKind][]string{
	service.KindItem:    {"search_library", "list_library_items", "find_items"},
	service.KindLibrary: {"list_libraries"},
	service.KindSeries:  {"list_series", "search_library"},
	service.KindAuthor:  {"search_library"},
}

type toolsKey struct{}

// contextWithTools returns ctx carrying the names of the server's tools.
func contextWithTools(ctx context.Context, tools map[string]bool) context.Context {
	return context.WithValue(ctx, toolsKey{}, tools)
}

// withTools is the middleware that puts the names of the server's tools on
// the context of every call, so an error names only tools that are there.
func withTools(tools map[string]bool) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			return next(contextWithTools(ctx, tools), method, req)
		}
	}
}

// idHint says which of the server's tools give ids of kind, such as "Take
// item ids from search_library or list_library_items." It is empty when the
// server has none of them, or when ctx doesn't say which tools it has.
func idHint(ctx context.Context, kind service.IDKind) string {
	tools, _ := ctx.Value(toolsKey{}).(map[string]bool)
	var names []string
	for _, name := range idSources[kind] {
		if tools[name] {
			names = append(names, name)
		}
	}
	switch len(names) {
	case 0:
		return ""
	case 1:
		return fmt.Sprintf("Take %s ids from %s.", kind, names[0])
	}
	last := len(names) - 1
	return fmt.Sprintf("Take %s ids from %s or %s.", kind, strings.Join(names[:last], ", "), names[last])
}

// failure returns the error result for a call that failed with err: prefix
// and the text of err, and, when there is something to do about it, a last
// line that says what. Every tool turns the error of a service into text
// here, so none needs to know the hints.
func failure(ctx context.Context, prefix string, err error) (*mcp.CallToolResult, error) {
	return errResult(withHint(ctx, prefix+err.Error(), err))
}

// withHint returns msg, the text of err, with a hint on a line of its own at
// the end: which tools give a valid id when Audiobookshelf has nothing for
// one, or what to do when it answered 401 or 403. Any other error leaves msg
// as it is. A 403 that a tool has its own sentence for never gets here: that
// tool builds its message without err.
func withHint(ctx context.Context, msg string, err error) string {
	var hint string
	nf, isNotFound := errors.AsType[*service.NotFoundError](err)
	switch {
	case isNotFound:
		hint = idHint(ctx, nf.Kind)
	case errors.Is(err, service.ErrUnknownItems):
		hint = idHint(ctx, service.KindItem)
	case service.APIStatus(err) == http.StatusUnauthorized:
		hint = tokenRefusedHint
	case service.APIStatus(err) == http.StatusForbidden:
		hint = permissionHint
	}
	if hint == "" {
		return msg
	}
	return strings.TrimRight(msg, "\n") + "\n" + hint
}
