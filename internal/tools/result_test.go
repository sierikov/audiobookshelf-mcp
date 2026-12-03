package tools

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sierikov/audiobookshelf-mcp/internal/abs"
	"github.com/sierikov/audiobookshelf-mcp/internal/gemini"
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
	result, err := writeFailure("failed: ", errBoom, []previousOutput[string]{{ItemID: "li_1", Title: "T", Previous: "<p>x</p>"}})

	require.NoError(t, err)
	assert.True(t, result.IsError)
	assert.Equal(t, `failed: ABS API 500: boom; previous values: [{"itemId":"li_1","title":"T","previous":"<p>x</p>"}]`, resultText(result))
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
	err := &abs.StatusError{StatusCode: http.StatusForbidden, Body: "Forbidden"}

	result, _ := writeFailure("failed: ", err, []previousOutput[string]{{ItemID: "li_1", Title: "T", Previous: "x"}})

	assertToolError(t, `failed: ABS API 403: Forbidden; previous values: [{"itemId":"li_1","title":"T","previous":"x"}]`+"\n"+
		"The Audiobookshelf user lacks a permission this needs (such as Update, Upload or Delete); an admin can grant it under Settings → Users.", result)
}
