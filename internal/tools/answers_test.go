package tools

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// answers records, across the package's tests, which tools have an output
// schema and which of them had a successful answer checked against it.
// TestMain fails a run of the whole package that left one unchecked.
var answers answerLog

// answerLog is safe for use by several tests at once.
type answerLog struct {
	mu         sync.Mutex
	withSchema map[string]bool
	done       map[string]bool
}

// sawSchemas notes the tools, as a client lists them, that have an output
// schema.
func (l *answerLog) sawSchemas(tools []*mcp.Tool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.withSchema == nil {
		l.withSchema = make(map[string]bool)
	}
	for _, tool := range tools {
		if tool.OutputSchema != nil {
			l.withSchema[tool.Name] = true
		}
	}
}

// checked notes that a successful answer of the named tool passed
// answerProblems.
func (l *answerLog) checked(name string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.done == nil {
		l.done = make(map[string]bool)
	}
	l.done[name] = true
}

// missing returns, sorted, the tools seen with an output schema that never
// had a successful answer checked.
func (l *answerLog) missing() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var names []string
	for name := range l.withSchema {
		if !l.done[name] {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// answerProblems lists what is wrong with res, an answer of tool as a client
// lists it, so tool.OutputSchema is decoded JSON. An error result never
// carries structuredContent, and neither does a tool without an output
// schema. A successful answer of a tool with one carries structuredContent
// that fits the schema, and one text block with the same JSON value.
func answerProblems(tool *mcp.Tool, res *mcp.CallToolResult) []string {
	switch {
	case res.IsError && res.StructuredContent != nil:
		return []string{tool.Name + ": error result has structuredContent"}
	case res.IsError:
		return nil
	case tool.OutputSchema == nil && res.StructuredContent != nil:
		return []string{tool.Name + " has no output schema but its result has structuredContent"}
	case tool.OutputSchema == nil:
		return nil
	case res.StructuredContent == nil:
		return []string{tool.Name + ": successful result has no structuredContent"}
	}

	structured, err := decodeJSON(res.StructuredContent)
	if err != nil {
		return []string{fmt.Sprintf("%s: structuredContent is not JSON: %v", tool.Name, err)}
	}
	var problems []string
	if err := validateAgainst(tool.OutputSchema, structured); err != nil {
		problems = append(problems, fmt.Sprintf("%s: structuredContent does not match its output schema: %v", tool.Name, err))
	}
	if p := textProblem(res.Content, structured); p != "" {
		problems = append(problems, tool.Name+": "+p)
	}
	return problems
}

// decodeJSON returns v as a client decodes it: encoded and decoded into any,
// so a json.RawMessage and a Go value compare like the JSON they hold.
func decodeJSON(v any) (any, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var decoded any
	err = json.Unmarshal(data, &decoded)
	return decoded, err
}

// validateAgainst checks v against schema, a JSON Schema as decoded JSON.
func validateAgainst(schema, v any) error {
	data, err := json.Marshal(schema)
	if err != nil {
		return err
	}
	var s jsonschema.Schema
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	resolved, err := s.Resolve(nil)
	if err != nil {
		return err
	}
	return resolved.Validate(v)
}

// textProblem says what is wrong with the content of a successful answer
// whose structured content is structured: it must be one text block holding
// the same JSON value.
func textProblem(content []mcp.Content, structured any) string {
	if len(content) != 1 {
		return fmt.Sprintf("successful result has %d content blocks, want one text block", len(content))
	}
	tc, ok := content[0].(*mcp.TextContent)
	if !ok {
		return fmt.Sprintf("successful result's content is %T, want a text block", content[0])
	}
	var fromText any
	if err := json.Unmarshal([]byte(tc.Text), &fromText); err != nil {
		return fmt.Sprintf("text and structuredContent differ: the text is not JSON: %v", err)
	}
	if !reflect.DeepEqual(fromText, structured) {
		return fmt.Sprintf("text and structuredContent differ: text %s, structuredContent %v", tc.Text, structured)
	}
	return ""
}

// textOnly returns a result with one text block and nothing else.
func textOnly(text string, isError bool) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}, IsError: isError}
}

// withStructured returns a result with one text block and structured content.
func withStructured(text string, structured any, isError bool) *mcp.CallToolResult {
	res := textOnly(text, isError)
	res.StructuredContent = structured
	return res
}

func TestAnswerProblems(t *testing.T) {
	// The tool as a client lists it: its output schema is decoded JSON.
	withSchema := &mcp.Tool{Name: "count", OutputSchema: map[string]any{
		"type":                 "object",
		"properties":           map[string]any{"n": map[string]any{"type": "integer"}},
		"required":             []any{"n"},
		"additionalProperties": false,
	}}
	noSchema := &mcp.Tool{Name: "pictures"}

	tests := []struct {
		name string
		tool *mcp.Tool
		res  *mcp.CallToolResult
		want string // a part of the one problem, or "" for none
	}{
		{"fine", withSchema, withStructured(`{"n":1}`, map[string]any{"n": 1.0}, false), ""},
		{"no structuredContent", withSchema, textOnly(`{"n":1}`, false), "no structuredContent"},
		{"fails the schema", withSchema, withStructured(`{"n":1,"x":2}`, map[string]any{"n": 1.0, "x": 2.0}, false),
			"does not match its output schema"},
		{"text disagrees", withSchema, withStructured(`{"n":2}`, map[string]any{"n": 1.0}, false),
			"text and structuredContent differ"},
		{"text not JSON", withSchema, withStructured(`n is 1`, map[string]any{"n": 1.0}, false),
			"text and structuredContent differ"},
		{"error with structuredContent", withSchema, withStructured("boom", map[string]any{"n": 1.0}, true),
			"error result has structuredContent"},
		{"error without it", withSchema, textOnly("boom", true), ""},
		{"no schema, with structuredContent", noSchema, withStructured(`{"n":1}`, map[string]any{"n": 1.0}, false),
			"has no output schema but its result has structuredContent"},
		{"no schema, text only", noSchema, textOnly(`{"n":1}`, false), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			problems := answerProblems(tt.tool, tt.res)
			if tt.want == "" {
				assert.Empty(t, problems)
				return
			}
			require.Len(t, problems, 1, "problems: %q", problems)
			assert.Contains(t, problems[0], tt.want)
		})
	}
}

func TestAnswerLog_Missing(t *testing.T) {
	var log answerLog
	log.sawSchemas([]*mcp.Tool{
		{Name: "a", OutputSchema: map[string]any{"type": "object"}},
		{Name: "b", OutputSchema: map[string]any{"type": "object"}},
		{Name: "c"},
	})
	log.checked("a")
	assert.Equal(t, []string{"b"}, log.missing())

	log.checked("b")
	assert.Empty(t, log.missing())
}
