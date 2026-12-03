package service

import (
	"errors"

	"github.com/sierikov/audiobookshelf-mcp/internal/abs"
)

// APIStatus returns the HTTP status of the Audiobookshelf answer that err
// holds, however deep it is wrapped, or 0 when err holds none: a network
// failure, an error of this package, or an error of another service such as
// Gemini. The tools use it to say what to do about a 401 or a 403 without
// knowing the API client.
func APIStatus(err error) int {
	if se, ok := errors.AsType[*abs.StatusError](err); ok {
		return se.StatusCode
	}
	return 0
}
