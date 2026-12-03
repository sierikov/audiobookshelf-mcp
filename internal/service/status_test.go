package service

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/sierikov/audiobookshelf-mcp/internal/abs"
	"github.com/sierikov/audiobookshelf-mcp/internal/gemini"
)

func TestAPIStatus(t *testing.T) {
	forbidden := &abs.StatusError{StatusCode: http.StatusForbidden, Body: "Forbidden"}
	tests := []struct {
		name string
		err  error
		want int
	}{
		{"an Audiobookshelf answer", forbidden, http.StatusForbidden},
		{"one wrapped once", fmt.Errorf("setting the cover of item li_1: %w", forbidden), http.StatusForbidden},
		{"one wrapped deeper", fmt.Errorf("a: %w", errors.Join(errors.New("b"), fmt.Errorf("c: %w", forbidden))), http.StatusForbidden},
		{"another status", &abs.StatusError{StatusCode: http.StatusUnauthorized}, http.StatusUnauthorized},
		{"a redirect is not a status error", &abs.RedirectError{StatusCode: http.StatusFound}, 0},
		{"Gemini's answer is not Audiobookshelf's", &gemini.StatusError{Code: http.StatusUnauthorized}, 0},
		{"an error without an answer", errors.New("request failed"), 0},
		{"no error", nil, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, APIStatus(tt.err))
		})
	}
}
