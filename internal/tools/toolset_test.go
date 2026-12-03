package tools

import (
	"bytes"
	"context"
	"errors"
	"log"
	"log/slog"
	"sync"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRequiredParam(t *testing.T) {
	args := map[string]any{"name": "hello"}

	v, err := RequiredParam[string](args, "name")
	require.NoError(t, err)
	assert.Equal(t, "hello", v)

	_, err = RequiredParam[string](args, "missing")
	require.ErrorContains(t, err, "missing required parameter")

	_, err = RequiredParam[int](args, "name")
	require.ErrorContains(t, err, "missing required parameter: name", "a value of another type reads as absent")
}

func TestOptionalParam(t *testing.T) {
	args := map[string]any{"name": "hello"}

	v, ok := OptionalParam[string](args, "name")
	assert.True(t, ok)
	assert.Equal(t, "hello", v)

	_, ok = OptionalParam[string](args, "missing")
	assert.False(t, ok)
}

func TestOptionalIntParam(t *testing.T) {
	args := map[string]any{"limit": float64(42)}

	assert.Equal(t, 42, OptionalIntParam(args, "limit", 10))
	assert.Equal(t, 10, OptionalIntParam(args, "missing", 10))
	assert.Equal(t, 10, OptionalIntParam(map[string]any{"limit": "bad"}, "limit", 10), "a value of another type reads as absent")
}

func TestDefaultToolsets(t *testing.T) {
	defaults := DefaultToolsets()
	assert.True(t, defaults[toolsetLibraries])
	assert.True(t, defaults[toolsetItems])
	assert.True(t, defaults[toolsetPlayback])
	assert.False(t, defaults[toolsetBrowse])
	assert.False(t, defaults[toolsetChapters])
	assert.False(t, defaults[toolsetMetadata])
	assert.False(t, defaults[toolsetCovers])
}

func TestResolveToolsets(t *testing.T) {
	assert.Equal(t, DefaultToolsets(), resolveToolsets(nil))
	assert.Equal(t, map[ToolsetID]bool{toolsetBrowse: true, toolsetItems: true}, resolveToolsets([]string{"browse", " items "}))
	assert.Len(t, resolveToolsets([]string{"all"}), len(AllToolsetMetas()))
	assert.True(t, resolveToolsets([]string{"all"})[toolsetChapters])
	assert.True(t, resolveToolsets([]string{"all"})[toolsetMetadata])
	assert.True(t, resolveToolsets([]string{"all"})[toolsetCovers])
	assert.Equal(t, map[ToolsetID]bool{toolsetChapters: true}, resolveToolsets([]string{"chapters"}))
	assert.Equal(t, map[ToolsetID]bool{toolsetMetadata: true}, resolveToolsets([]string{"metadata"}))
	assert.Equal(t, map[ToolsetID]bool{toolsetCovers: true}, resolveToolsets([]string{"covers"}))
}

func TestToolsets_CoversOptIn(t *testing.T) {
	assert.False(t, DefaultToolsets()[toolsetCovers], "covers is off unless asked for")
	assert.False(t, resolveToolsets(nil)[toolsetCovers])
	assert.True(t, resolveToolsets([]string{"all"})[toolsetCovers], "all includes covers")
	assert.True(t, resolveToolsets([]string{"covers"})[toolsetCovers])
	assert.Contains(t, AllToolsetMetas(), metaCovers)
	assert.False(t, metaCovers.Default)
	assert.Equal(t, "Find, make and set book covers (includes writes; making covers costs money)", metaCovers.Description)

	defaults := connectSession(t, NewServer(mockServices(t), Options{}))
	listed, err := defaults.ListTools(t.Context(), nil)
	require.NoError(t, err)
	for _, tool := range listed.Tools {
		assert.NotContains(t, []string{"search_covers", "set_cover", "get_cover_prompt", "generate_covers", "clean_cover"}, tool.Name,
			"the defaults leave the cover tools out")
	}

	all := connectSession(t, NewServer(mockServices(t), Options{Toolsets: []string{"all"}}))
	listed, err = all.ListTools(t.Context(), nil)
	require.NoError(t, err)
	names := make([]string, 0, len(listed.Tools))
	for _, tool := range listed.Tools {
		names = append(names, tool.Name)
	}
	assert.Contains(t, names, "search_covers")
	assert.Contains(t, names, "set_cover")
	assert.Contains(t, names, "get_cover_prompt")
	assert.Contains(t, names, "generate_covers", "the made-cover tools are in covers, when there is a service")
	assert.Contains(t, names, "clean_cover")
}

func TestToolsets_MadeCoverToolsNeedAService(t *testing.T) {
	svcs := mockServices(t)
	svcs.CoverArt = nil

	srv := connectSession(t, NewServer(svcs, Options{Toolsets: []string{"all"}}))
	listed, err := srv.ListTools(t.Context(), nil)
	require.NoError(t, err)
	names := make([]string, 0, len(listed.Tools))
	for _, tool := range listed.Tools {
		names = append(names, tool.Name)
	}
	assert.NotContains(t, names, "generate_covers", "no Gemini key, no paid tools")
	assert.NotContains(t, names, "clean_cover")
	assert.Contains(t, names, "set_cover")
	assert.Contains(t, names, "get_cover_prompt")
}

// syncBuffer is a bytes.Buffer that a handler's goroutine may write while the
// test reads it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// panicValue is a panic value of a type of its own, whose text is secret.
type panicValue struct{ secret string }

func (p panicValue) Error() string { return p.secret }

// textTool is a tool with one optional string argument, "query", whose handler
// is h, in the libraries toolset.
func textTool(name string, h ToolHandlerFunc) ServerTool {
	return ServerTool{
		Toolset: metaLibraries,
		Tool: mcp.Tool{
			Name: name,
			InputSchema: &jsonschema.Schema{
				Type:       "object",
				Properties: map[string]*jsonschema.Schema{"query": {Type: "string"}},
			},
		},
		Handler: h,
	}
}

// TestRegister_PanicBecomesAnErrorResult checks, through a real client session,
// that a panic in a tool's handler is an error result naming the tool, that the
// session keeps serving, and that the log gets the tool, the type of the panic
// value and the stack, but neither the value's text nor the call's arguments.
func TestRegister_PanicBecomesAnErrorResult(t *testing.T) {
	var logs syncBuffer
	// slog.SetDefault also points the standard log package at the new handler,
	// so its writer and flags are put back as well.
	previous, writer, flags := slog.Default(), log.Writer(), log.Flags()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() {
		slog.SetDefault(previous)
		log.SetOutput(writer)
		log.SetFlags(flags)
	})

	srv := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	boom := textTool("boom", func(context.Context, *mcp.CallToolRequest, map[string]any) (*mcp.CallToolResult, error) {
		panic(panicValue{secret: "panic-secret-text"})
	})
	fine := textTool("fine", func(context.Context, *mcp.CallToolRequest, map[string]any) (*mcp.CallToolResult, error) {
		return textResult("still here")
	})
	boom.Register(srv)
	fine.Register(srv)
	session := connectSession(t, srv)

	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "boom", Arguments: map[string]any{"query": "boom-secret-query"}})
	require.NoError(t, err, "the panic is a tool error, not a protocol error")
	assertToolError(t, "internal error in boom", res)

	res, err = session.CallTool(t.Context(), &mcp.CallToolParams{Name: "fine"})
	require.NoError(t, err, "the session survives the panic")
	assertToolText(t, "still here", res)

	res, err = session.CallTool(t.Context(), &mcp.CallToolParams{Name: "boom"})
	require.NoError(t, err)
	assertToolError(t, "internal error in boom", res)

	logged := logs.String()
	assert.Contains(t, logged, "tool handler panicked")
	assert.Contains(t, logged, "tool=boom")
	assert.Contains(t, logged, "tools.panicValue", "the type of the panic value is logged")
	assert.Contains(t, logged, "goroutine", "the stack is logged")
	assert.NotContains(t, logged, "panic-secret-text", "the panic value's text may hold the user's words")
	assert.NotContains(t, logged, "boom-secret-query", "the arguments are never logged")
}

// Whatever a handler panics with, whether a runtime error, an error value or a
// string, the call ends in the same error result.
func TestRegister_RecoversWhateverTheValue(t *testing.T) {
	srv := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	var nilMap map[string]any
	for name, h := range map[string]ToolHandlerFunc{
		"nil_map_write": func(context.Context, *mcp.CallToolRequest, map[string]any) (*mcp.CallToolResult, error) {
			nilMap["x"] = 1
			return textResult("unreachable")
		},
		"panic_with_error": func(context.Context, *mcp.CallToolRequest, map[string]any) (*mcp.CallToolResult, error) {
			panic(errors.New("an error value"))
		},
		"panic_with_string": func(context.Context, *mcp.CallToolRequest, map[string]any) (*mcp.CallToolResult, error) {
			panic("a string value")
		},
	} {
		tool := textTool(name, h)
		tool.Register(srv)
	}
	session := connectSession(t, srv)

	for _, name := range []string{"nil_map_write", "panic_with_error", "panic_with_string"} {
		res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name})

		require.NoError(t, err, name)
		assertToolError(t, "internal error in "+name, res)
	}
}
