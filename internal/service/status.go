package service

import (
	"errors"
	"fmt"
	"net/http"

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

// isNotFound reports whether err is Audiobookshelf's 404.
func isNotFound(err error) bool {
	return APIStatus(err) == http.StatusNotFound
}

// IDKind is what an id names, in the words of the tools' parameters.
type IDKind string

// The kinds of id a read can find nothing for.
const (
	KindItem    IDKind = "item"
	KindLibrary IDKind = "library"
	KindSeries  IDKind = "series"
	KindAuthor  IDKind = "author"
	// KindProgress is the listening progress on an item, by the item's id.
	KindProgress IDKind = "progress"
)

// NotFoundError is Audiobookshelf's 404 to a read by id: it has nothing of
// Kind with ID. For [KindProgress] the book may simply not have been started.
type NotFoundError struct {
	Kind IDKind
	ID   string
	err  error
}

func (e *NotFoundError) Error() string {
	if e.Kind == KindProgress {
		return "no progress for this book"
	}
	return fmt.Sprintf("Audiobookshelf has no %s with id %q", e.Kind, e.ID)
}

// Unwrap returns Audiobookshelf's answer, so [APIStatus] still finds it.
func (e *NotFoundError) Unwrap() error { return e.err }

// notFound returns a [*NotFoundError] for kind and id when err is
// Audiobookshelf's 404, and err as it is otherwise.
func notFound(err error, kind IDKind, id string) error {
	if isNotFound(err) {
		return &NotFoundError{Kind: kind, ID: id, err: err}
	}
	return err
}
