package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sierikov/audiobookshelf-mcp/internal/abs"
	"github.com/sierikov/audiobookshelf-mcp/internal/gemini"
	"github.com/sierikov/audiobookshelf-mcp/internal/service"
)

func TestMarshalledResult_KeepsHTML(t *testing.T) {
	result, err := marshalledResult(map[string]string{"d": "<p>A & B</p>"})

	require.NoError(t, err)
	// JSONEq treats "<" and its \u003c escape as equal, so look at the text itself.
	assert.Contains(t, resultText(result), `"<p>A & B</p>"`)
	assert.NotContains(t, resultText(result), `\u00`)
	assert.False(t, strings.HasSuffix(resultText(result), "\n"), "no trailing newline")
}

// sample is a result type for the tests of output.
type sample struct {
	Name string   `json:"name"`
	Tags []string `json:"tags,omitempty"`
}

func TestOutput_SchemaIsAClosedObject(t *testing.T) {
	schema := output[sample]{}.schema()

	assert.Equal(t, "object", schema.Type)
	assert.Contains(t, schema.Properties, "name")
	assert.Contains(t, schema.Properties, "tags")
	assert.Equal(t, []string{"name"}, schema.Required)
	assert.NotNil(t, schema.AdditionalProperties, "the schema refuses properties it doesn't declare")
}

func TestOutput_SchemaPanicsWhenTheRootIsNotAnObject(t *testing.T) {
	assert.Panics(t, func() { output[[]sample]{}.schema() })
}

func TestOutput_ResultGivesTheSameJSONTwice(t *testing.T) {
	result, err := output[sample]{}.result(sample{Name: "Сапковский <b>&</b>"})

	require.NoError(t, err)
	assert.False(t, result.IsError)
	want := `{"name":"Сапковский <b>&</b>"}`
	assert.Equal(t, want, resultText(result))
	structured, ok := result.StructuredContent.(json.RawMessage)
	require.True(t, ok, "structuredContent is %T, want json.RawMessage", result.StructuredContent)
	assert.Equal(t, want, string(structured))
}

// withFloat is a result type that can hold a value JSON can't encode.
type withFloat struct {
	F float64 `json:"f"`
}

func TestOutput_ResultOfAValueThatCannotBeEncoded(t *testing.T) {
	result, err := output[withFloat]{}.result(withFloat{F: math.NaN()})

	require.NoError(t, err)
	assert.True(t, result.IsError)
	assert.True(t, strings.HasPrefix(resultText(result), "failed to marshal result: "), resultText(result))
	assert.Nil(t, result.StructuredContent)
}

func TestWriteFailure_KeepsHTML(t *testing.T) {
	err := fmt.Errorf("%w: %w", service.ErrPartlySaved, errBoom)

	result, callErr := writeFailure(t.Context(), "failed: ", err, []previousOutput[string]{{ItemID: "li_1", Title: "T", Previous: "<p>x</p>"}})

	require.NoError(t, callErr)
	assert.True(t, result.IsError)
	assert.Equal(t, `failed: the write failed after saving some of the books: ABS API 500: boom; `+
		`previous values: [{"itemId":"li_1","title":"T","previous":"<p>x</p>"}]`, resultText(result))
}

func TestWriteFailure_NothingSavedHasNoPreviousValues(t *testing.T) {
	// A user without the Update permission gets a 403, and nothing is saved.
	err := fmt.Errorf("%w: %w", service.ErrNotSaved, &abs.StatusError{StatusCode: http.StatusForbidden, Body: "Forbidden"})

	result, _ := writeFailure(t.Context(), "failed: ", err, []previousOutput[string]{{ItemID: "li_1", Title: "T", Previous: "x"}})

	assertToolError(t, "failed: the write failed, and no book was saved: ABS API 403: Forbidden\n"+
		"The Audiobookshelf user lacks a permission this needs (such as Update, Upload or Delete); an admin can grant it under Settings → Users.", result)
}

func TestWriteFailure_OtherErrorsHaveNoPreviousValues(t *testing.T) {
	result, _ := writeFailure(t.Context(), "failed: ", errBoom, []previousOutput[string]{{ItemID: "li_1", Title: "T", Previous: "x"}})

	assertToolError(t, "failed: ABS API 500: boom", result)
}

func TestWriteFailure_KeepsTheTextShort(t *testing.T) {
	previous := make([]previousOutput[string], 0, 100)
	for i := range 100 {
		previous = append(previous, previousOutput[string]{ItemID: fmt.Sprintf("li_%03d", i), Title: "T", Previous: strings.Repeat("x", 500)})
	}
	err := fmt.Errorf("%w: %w", service.ErrWriteIncomplete, errBoom)

	result, _ := writeFailure(t.Context(), "failed: ", err, previous)

	text := resultText(result)
	assert.LessOrEqual(t, len(text), maxErrorText)
	head, ids, found := strings.Cut(text, " more books are left out to keep this error short: ")
	require.True(t, found, text)
	values := head[strings.Index(head, "[") : strings.LastIndex(head, "]")+1]
	var shown []previousOutput[string]
	require.NoError(t, json.Unmarshal([]byte(values), &shown))
	left := strings.Split(ids, ", ")
	assert.Len(t, left, 100-len(shown))
	assert.Equal(t, previous[:len(shown)], shown, "the first books keep their values")
	assert.Equal(t, "li_099", left[len(left)-1], "the rest are named")
	assert.Contains(t, head, fmt.Sprintf("; the previous values of %d", len(left)))
}

func TestFailure_HintsForARefusedToken(t *testing.T) {
	err := fmt.Errorf("item li_1: %w", &abs.StatusError{StatusCode: http.StatusUnauthorized, Body: "Unauthorized"})

	result, callErr := failure(t.Context(), "failed to get item: ", err)

	require.NoError(t, callErr)
	assertToolError(t, "failed to get item: item li_1: ABS API 401: Unauthorized\n"+
		"The Audiobookshelf token was refused; run audiobookshelf-mcp setup to set a new one.", result)
}

func TestFailure_HintsForAMissingPermission(t *testing.T) {
	err := fmt.Errorf("item li_1: %w", &abs.StatusError{StatusCode: http.StatusForbidden, Body: "Forbidden"})

	result, callErr := failure(t.Context(), "failed to get item: ", err)

	require.NoError(t, callErr)
	assertToolError(t, "failed to get item: item li_1: ABS API 403: Forbidden\n"+
		"The Audiobookshelf user lacks a permission this needs (such as Update, Upload or Delete); "+
		"an admin can grant it under Settings → Users.", result)
}

func TestFailure_HintGoesOnItsOwnLine(t *testing.T) {
	// A plain-text body keeps its newline; the hint must not leave a blank line.
	err := &abs.StatusError{StatusCode: http.StatusUnauthorized, Body: "unauthorized\n"}

	result, _ := failure(t.Context(), "failed: ", err)

	assertToolError(t, "failed: ABS API 401: unauthorized\nThe Audiobookshelf token was refused; run audiobookshelf-mcp setup to set a new one.", result)
}

// allTools is a context in which the server has every tool that gives ids.
func allTools(t *testing.T) context.Context {
	t.Helper()
	return contextWithTools(t.Context(), map[string]bool{
		"search_library": true, "list_library_items": true, "find_items": true,
		"list_libraries": true, "list_series": true,
	})
}

// TestFailure_SaysWhereToTakeIDs: an id Audiobookshelf has nothing for gets
// a last line naming the tools that give valid ids of that kind.
func TestFailure_SaysWhereToTakeIDs(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"an item", &service.NotFoundError{Kind: service.KindItem, ID: "x_9"},
			`Audiobookshelf has no item with id "x_9"` + "\nTake item ids from search_library, list_library_items or find_items."},
		{"a library", &service.NotFoundError{Kind: service.KindLibrary, ID: "x_9"},
			`Audiobookshelf has no library with id "x_9"` + "\nTake library ids from list_libraries."},
		{"a series", &service.NotFoundError{Kind: service.KindSeries, ID: "x_9"},
			`Audiobookshelf has no series with id "x_9"` + "\nTake series ids from list_series or search_library."},
		{"an author", &service.NotFoundError{Kind: service.KindAuthor, ID: "x_9"},
			`Audiobookshelf has no author with id "x_9"` + "\nTake author ids from search_library."},
		{"items a batch does not know", fmt.Errorf("%w: li_8, li_9", service.ErrUnknownItems),
			"unknown item ids: li_8, li_9\nTake item ids from search_library, list_library_items or find_items."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, _ := failure(allTools(t), "failed: ", tt.err)

			assertToolError(t, "failed: "+tt.want, result)
		})
	}
}

// TestFailure_NamesOnlyTheToolsThatAreOn: a hint never names a tool the
// server doesn't have, such as find_items with the metadata toolset off.
func TestFailure_NamesOnlyTheToolsThatAreOn(t *testing.T) {
	tests := []struct {
		name  string
		tools []string
		want  string
	}{
		{"the default toolsets", []string{"search_library", "list_library_items", "list_libraries", "get_item"},
			"\nTake item ids from search_library or list_library_items."},
		{"metadata alone", []string{"find_items", "update_items"}, "\nTake item ids from find_items."},
		{"no tool that gives item ids", []string{"get_item"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			on := make(map[string]bool)
			for _, name := range tt.tools {
				on[name] = true
			}
			ctx := contextWithTools(t.Context(), on)

			result, _ := failure(ctx, "failed: ", &service.NotFoundError{Kind: service.KindItem, ID: "x_9"})

			assertToolError(t, `failed: Audiobookshelf has no item with id "x_9"`+tt.want, result)
		})
	}
}

// TestFailure_WithoutTheToolsHasNoIDHint: a handler called outside a server
// doesn't know which tools there are, so it names none.
func TestFailure_WithoutTheToolsHasNoIDHint(t *testing.T) {
	result, _ := failure(t.Context(), "failed: ", &service.NotFoundError{Kind: service.KindItem, ID: "x_9"})

	assertToolError(t, `failed: Audiobookshelf has no item with id "x_9"`, result)
}

// TestFailure_NoProgressIsShort: Audiobookshelf has no progress for a book
// that was never played, which needs no hint.
func TestFailure_NoProgressIsShort(t *testing.T) {
	result, _ := failure(allTools(t), "failed to get media progress: ",
		&service.NotFoundError{Kind: service.KindProgress, ID: "x_9"})

	assertToolError(t, "failed to get media progress: no progress for this book", result)
}

func TestFailure_OtherErrorsHaveNoHint(t *testing.T) {
	tests := []struct {
		name string
		err  error
	}{
		{"another status", &abs.StatusError{StatusCode: http.StatusNotFound, Body: "not found"}},
		{"a server error", errBoom},
		{"a redirect", &abs.RedirectError{StatusCode: http.StatusFound, Target: "https://abs.example.com"}},
		{"a failure without an answer", errors.New("request failed: connection refused")},
		// The key Gemini refuses is not the Audiobookshelf token.
		{"a refusal by Gemini", &gemini.StatusError{Code: http.StatusUnauthorized, Message: "API key not valid"}},
		{"a permission Gemini lacks", &gemini.StatusError{Code: http.StatusForbidden, Message: "Not allowed"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, _ := failure(t.Context(), "failed: ", tt.err)

			assertToolError(t, "failed: "+tt.err.Error(), result)
		})
	}
}

func TestWriteFailure_HintComesAfterThePreviousValues(t *testing.T) {
	err := fmt.Errorf("%w: %w", service.ErrWriteIncomplete, &abs.StatusError{StatusCode: http.StatusForbidden, Body: "Forbidden"})

	result, _ := writeFailure(t.Context(), "failed: ", err, []previousOutput[string]{{ItemID: "li_1", Title: "T", Previous: "x"}})

	assertToolError(t, `failed: the write failed; some books may already be saved: ABS API 403: Forbidden; `+
		`previous values: [{"itemId":"li_1","title":"T","previous":"x"}]`+"\n"+
		"The Audiobookshelf user lacks a permission this needs (such as Update, Upload or Delete); an admin can grant it under Settings → Users.", result)
}
