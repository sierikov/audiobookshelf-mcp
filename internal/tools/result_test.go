package tools

import (
	"encoding/json"
	"errors"
	"fmt"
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

func TestWriteFailure_KeepsHTML(t *testing.T) {
	err := fmt.Errorf("%w: %w", service.ErrPartlySaved, errBoom)

	result, callErr := writeFailure("failed: ", err, []previousOutput[string]{{ItemID: "li_1", Title: "T", Previous: "<p>x</p>"}})

	require.NoError(t, callErr)
	assert.True(t, result.IsError)
	assert.Equal(t, `failed: the write failed after saving some of the books: ABS API 500: boom; `+
		`previous values: [{"itemId":"li_1","title":"T","previous":"<p>x</p>"}]`, resultText(result))
}

func TestWriteFailure_NothingSavedHasNoPreviousValues(t *testing.T) {
	// A user without the Update permission gets a 403, and nothing is saved.
	err := fmt.Errorf("%w: %w", service.ErrNotSaved, &abs.StatusError{StatusCode: http.StatusForbidden, Body: "Forbidden"})

	result, _ := writeFailure("failed: ", err, []previousOutput[string]{{ItemID: "li_1", Title: "T", Previous: "x"}})

	assertToolError(t, "failed: the write failed, and no book was saved: ABS API 403: Forbidden\n"+
		"The Audiobookshelf user lacks a permission this needs (such as Update, Upload or Delete); an admin can grant it under Settings → Users.", result)
}

func TestWriteFailure_OtherErrorsHaveNoPreviousValues(t *testing.T) {
	result, _ := writeFailure("failed: ", errBoom, []previousOutput[string]{{ItemID: "li_1", Title: "T", Previous: "x"}})

	assertToolError(t, "failed: ABS API 500: boom", result)
}

func TestWriteFailure_KeepsTheTextShort(t *testing.T) {
	previous := make([]previousOutput[string], 0, 100)
	for i := range 100 {
		previous = append(previous, previousOutput[string]{ItemID: fmt.Sprintf("li_%03d", i), Title: "T", Previous: strings.Repeat("x", 500)})
	}
	err := fmt.Errorf("%w: %w", service.ErrWriteIncomplete, errBoom)

	result, _ := writeFailure("failed: ", err, previous)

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

	result, callErr := failure("failed to get item: ", err)

	require.NoError(t, callErr)
	assertToolError(t, "failed to get item: item li_1: ABS API 401: Unauthorized\n"+
		"The Audiobookshelf token was refused; run audiobookshelf-mcp setup to set a new one.", result)
}

func TestFailure_HintsForAMissingPermission(t *testing.T) {
	err := fmt.Errorf("item li_1: %w", &abs.StatusError{StatusCode: http.StatusForbidden, Body: "Forbidden"})

	result, callErr := failure("failed to get item: ", err)

	require.NoError(t, callErr)
	assertToolError(t, "failed to get item: item li_1: ABS API 403: Forbidden\n"+
		"The Audiobookshelf user lacks a permission this needs (such as Update, Upload or Delete); "+
		"an admin can grant it under Settings → Users.", result)
}

func TestFailure_HintGoesOnItsOwnLine(t *testing.T) {
	// A plain-text body keeps its newline; the hint must not leave a blank line.
	err := &abs.StatusError{StatusCode: http.StatusUnauthorized, Body: "unauthorized\n"}

	result, _ := failure("failed: ", err)

	assertToolError(t, "failed: ABS API 401: unauthorized\nThe Audiobookshelf token was refused; run audiobookshelf-mcp setup to set a new one.", result)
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
			result, _ := failure("failed: ", tt.err)

			assertToolError(t, "failed: "+tt.err.Error(), result)
		})
	}
}

func TestWriteFailure_HintComesAfterThePreviousValues(t *testing.T) {
	err := fmt.Errorf("%w: %w", service.ErrWriteIncomplete, &abs.StatusError{StatusCode: http.StatusForbidden, Body: "Forbidden"})

	result, _ := writeFailure("failed: ", err, []previousOutput[string]{{ItemID: "li_1", Title: "T", Previous: "x"}})

	assertToolError(t, `failed: the write failed; some books may already be saved: ABS API 403: Forbidden; `+
		`previous values: [{"itemId":"li_1","title":"T","previous":"x"}]`+"\n"+
		"The Audiobookshelf user lacks a permission this needs (such as Update, Upload or Delete); an admin can grant it under Settings → Users.", result)
}
