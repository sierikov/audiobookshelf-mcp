package service

import (
	"errors"
	"fmt"
)

// ValueCount is a value and how many books carry it.
type ValueCount struct {
	Name  string
	Count int
}

// MissingCounts is how many books lack each field.
type MissingCounts struct {
	Genres      int
	Tags        int
	Language    int
	Description int
}

// MetadataOverview surveys a library's genres, tags and languages, each
// value with its book count, and how many books lack each field.
type MetadataOverview struct {
	LibraryID string
	Books     int
	Genres    []ValueCount
	Tags      []ValueCount
	Languages []ValueCount
	Missing   MissingCounts
}

// MissingField names a field a book may lack.
type MissingField string

// The fields a search can find books missing.
const (
	MissingGenres      MissingField = "genres"
	MissingTags        MissingField = "tags"
	MissingLanguage    MissingField = "language"
	MissingDescription MissingField = "description"
)

// MissingFields returns the fields a book can be found missing, in the order
// they are offered to callers.
func MissingFields() []MissingField {
	return []MissingField{MissingGenres, MissingTags, MissingLanguage, MissingDescription}
}

// ItemFilter selects books by exact genre, tag or language, or by a missing
// field. An empty field means no filter on it; set fields all must match.
type ItemFilter struct {
	Genre    string
	Tag      string
	Language string
	Missing  MissingField
}

// MetadataItem is a book with the metadata the metadata tools work on.
// Description is plain text.
type MetadataItem struct {
	ID          string
	Title       string
	Author      string
	Series      string
	Language    string
	Genres      []string
	Tags        []string
	Description string
}

// MetadataPage is one page of books matching a filter. Total counts all the
// matches, not just this page; Page is 0-based.
type MetadataPage struct {
	Items []MetadataItem
	Total int
	Page  int
}

// MetadataCandidate is a book as a metadata provider describes it, cleaned:
// Description is the provider's HTML reduced to the description allowlist,
// and every other field is plain text.
type MetadataCandidate struct {
	Title         string
	Subtitle      string
	Author        string
	Narrator      string
	Publisher     string
	PublishedYear string
	Language      string
	Genres        []string
	Tags          []string
	Description   string
}

// MetadataSearch is the result of asking a provider about a book: the book,
// the provider and the candidates found. Region is set only for audible.
type MetadataSearch struct {
	Book       Item
	Provider   string
	Region     string
	Candidates []MetadataCandidate
}

// MetadataProviders returns the providers Audiobookshelf can search for book
// metadata and covers, in the order they are offered to callers.
func MetadataProviders() []string {
	return []string{"fantlab", "google", "audible", "openlibrary", "itunes"}
}

// ListChange is the outcome for one book of adding or removing list values:
// the list before and after, and Values, the values this call added to or
// removed from the book, in the order they were asked for. Values is empty
// for a book that did not change.
type ListChange struct {
	ItemID   string
	Title    string
	Previous []string
	Now      []string
	Values   []string
}

// ListChangeResult is the outcome of adding or removing list values. Changed
// counts the books that changed; Items has every book asked about.
type ListChangeResult struct {
	Changed int
	Items   []ListChange
}

// SeriesEntry places a book in a series. Sequence is free text such as "1",
// "1.5" or "0", and empty when the book has no number.
type SeriesEntry struct {
	Name, Sequence string
}

// ItemChange is a requested change to one book. A nil field is left alone;
// an empty string clears a language, subtitle, description, publisher or
// published year, and is refused for a title; a pointer to an empty list
// removes every series, author or narrator the book has, and any other list
// replaces what the book has.
type ItemChange struct {
	ItemID        string
	Title         *string
	Language      *string
	Subtitle      *string
	Description   *string
	Series        *[]SeriesEntry
	Authors       *[]string
	Narrators     *[]string
	Publisher     *string
	PublishedYear *string
}

// ItemFields is the book's fields that an [ItemChange] can set. A nil field
// was not part of the change; a list that was is never nil, and an empty one
// is a book with none.
type ItemFields struct {
	Title         *string
	Language      *string
	Subtitle      *string
	Description   *string
	Series        *[]SeriesEntry
	Authors       *[]string
	Narrators     *[]string
	Publisher     *string
	PublishedYear *string
}

// ItemUpdateResult is the outcome for one book of an update: the fields
// before and after, for the fields that were asked about. Previous is as
// stored: a null reads as "" or an empty list, and a description is its HTML.
type ItemUpdateResult struct {
	ItemID   string
	Title    string
	Previous ItemFields
	Now      ItemFields
}

// UpdateResult is the outcome of updating books. Changed counts the books
// that changed; Items has every book asked about.
type UpdateResult struct {
	Changed int
	Items   []ItemUpdateResult
}

// Limits on what the metadata tools accept.
const (
	// MaxItemsPerCall is the most books one write call may name.
	MaxItemsPerCall = 100
	// MaxDescriptionsPerCall is the most descriptions one update may change.
	MaxDescriptionsPerCall = 10
	// MaxPageLimit is the most books one page of results may hold.
	MaxPageLimit = 100
	// MaxValueLength is the most characters a genre, tag, language, series,
	// author, narrator or publisher written by the metadata tools may have.
	MaxValueLength = 64
	// MaxSubtitleLength is the most characters a new subtitle may have.
	MaxSubtitleLength = 200
	// MaxDescriptionLength is the most characters a new description may have.
	MaxDescriptionLength = 10000
	// MaxSequenceLength is the most characters a new series sequence may have.
	MaxSequenceLength = 16
)

// Errors returned by the Metadata service. They are wrapped with details, so
// match them with [errors.Is].
var (
	ErrBooksOnly = errors.New("this works on books only")
	// ErrLibraryNeeded is a call without a library id when Audiobookshelf has
	// more than one book library; its text names them.
	ErrLibraryNeeded = errors.New("libraryId is needed")
	// ErrNoBookLibrary is a call without a library id when Audiobookshelf has
	// no book library at all.
	ErrNoBookLibrary       = errors.New("this Audiobookshelf has no book library")
	ErrUnknownItems        = errors.New("unknown item ids")
	ErrUnknownProvider     = errors.New("unknown metadata provider")
	ErrRegionNotAudible    = errors.New("region applies to the audible provider only")
	ErrUnknownMissing      = errors.New("unknown missing field")
	ErrNoItems             = errors.New("no items given")
	ErrTooManyItems        = errors.New("too many items")
	ErrTooManyDescriptions = errors.New("too many descriptions")
	ErrNoValues            = errors.New("no values given")
	ErrBadPage             = errors.New("bad page")
	// ErrNotSaved is a write that failed, after which a second read found
	// every book it sent as it was.
	ErrNotSaved = errors.New("the write failed, and no book was saved")
	// ErrPartlySaved is a write that failed, after which a second read found
	// some of the books it sent changed.
	ErrPartlySaved = errors.New("the write failed after saving some of the books")
	// ErrWriteIncomplete is a write that failed, after which the second read
	// failed too, so what was saved is unknown.
	ErrWriteIncomplete = errors.New("the write failed; some books may already be saved")
	// ErrReadBack is a write that went through, followed by a failed read of
	// the books for their new values; the previous values are still known.
	ErrReadBack = errors.New("the books were saved, but reading them back failed")
)

// ValueError reports a value that fails the checks before saving.
// Position is the 1-based position in the list.
type ValueError struct {
	Position int
	Reason   string
}

func (e *ValueError) Error() string {
	return fmt.Sprintf("value %d %s", e.Position, e.Reason)
}

// ItemError reports a book that fails the checks before saving. Position is
// the 1-based position in the list.
type ItemError struct {
	Position int
	ItemID   string
	Title    string // the book's title, once the book has been read
	Reason   string
}

func (e *ItemError) Error() string {
	if e.Title != "" {
		return fmt.Sprintf("item %d (%s, %q): %s", e.Position, e.ItemID, e.Title, e.Reason)
	}
	return fmt.Sprintf("item %d (%s): %s", e.Position, e.ItemID, e.Reason)
}
