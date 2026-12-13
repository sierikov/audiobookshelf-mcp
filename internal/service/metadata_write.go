package service

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/sierikov/audiobookshelf-mcp/internal/abs"
)

// AddGenres adds genres to books, as [Metadata.changeLists] describes. A
// genre a book already has is skipped; one it has in another case is an
// [*ItemError], and then nothing is saved.
func (s *Metadata) AddGenres(ctx context.Context, itemIDs, genres []string) (ListChangeResult, error) {
	return s.changeLists(ctx, itemIDs, genres, genresList, addToList)
}

// RemoveGenres removes genres from books, as [Metadata.changeLists]
// describes. Genres match exactly, ignoring the spaces around a stored one;
// a book without them is left unchanged.
func (s *Metadata) RemoveGenres(ctx context.Context, itemIDs, genres []string) (ListChangeResult, error) {
	return s.changeLists(ctx, itemIDs, genres, genresList, removeFromList)
}

// AddTags adds tags to books, as [Metadata.changeLists] describes. A tag a
// book already has is skipped; one it has in another case is an
// [*ItemError], and then nothing is saved.
func (s *Metadata) AddTags(ctx context.Context, itemIDs, tags []string) (ListChangeResult, error) {
	return s.changeLists(ctx, itemIDs, tags, tagsList, addToList)
}

// RemoveTags removes tags from books, as [Metadata.changeLists] describes.
// Tags match exactly, ignoring the spaces around a stored one; a book
// without them is left unchanged.
func (s *Metadata) RemoveTags(ctx context.Context, itemIDs, tags []string) (ListChangeResult, error) {
	return s.changeLists(ctx, itemIDs, tags, tagsList, removeFromList)
}

// listField is the list on a book that a list write changes.
type listField int

const (
	genresList listField = iota // the genres, under the book's metadata
	tagsList                    // the tags, at the top level of its media
)

// of returns the book's list as stored.
func (f listField) of(b *abs.BookMedia) []string {
	if f == tagsList {
		return b.Tags
	}
	return b.Metadata.Genres
}

// payload is an update that sends list as this field and nothing else.
func (f listField) payload(list []string) abs.MediaPayload {
	if f == tagsList {
		return abs.MediaPayload{Tags: &list}
	}
	return abs.MediaPayload{Metadata: &abs.MetadataPayload{Genres: &list}}
}

// listOp is what a list write does with its values.
type listOp int

const (
	addToList listOp = iota
	removeFromList
)

// apply runs [addValues] or [removeValues] on current; a remove has no
// conflict.
func (op listOp) apply(current, values []string) (list, changed []string, conflict string) {
	if op == removeFromList {
		list, changed = removeValues(current, values)
		return list, changed, ""
	}
	return addValues(current, values)
}

// changeLists adds values to, or removes them from, one list on each book,
// and saves only the books whose list changed. It checks the ids and values
// first ([checkItemIDs], [checkValues], and on add [checkPlainValues]). An
// unknown id ([ErrUnknownItems]), an item that is not a book ([ErrBooksOnly])
// or, on add, a value a book has in another case (an [*ItemError]) stops it
// before any save; a failed save returns what [Metadata.listFailure] says.
func (s *Metadata) changeLists(ctx context.Context, itemIDs, values []string, field listField, op listOp) (ListChangeResult, error) {
	ids, err := checkItemIDs(itemIDs)
	if err != nil {
		return ListChangeResult{}, err
	}
	if values, err = checkValues(values, op); err != nil {
		return ListChangeResult{}, err
	}
	if op == addToList {
		if err := checkPlainValues(values); err != nil {
			return ListChangeResult{}, err
		}
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	books, err := s.readBooks(ctx, ids)
	if err != nil {
		return ListChangeResult{}, err
	}
	res := ListChangeResult{Items: make([]ListChange, len(ids))}
	updates := make([]abs.ItemUpdate, 0, len(ids))
	var sent []ListChange
	for i, b := range books {
		previous := field.of(b)
		now, changed, conflict := op.apply(previous, values)
		if conflict != "" {
			return ListChangeResult{}, &ItemError{Position: i + 1, ItemID: ids[i], Title: b.Metadata.Title, Reason: conflict}
		}
		res.Items[i] = ListChange{ItemID: ids[i], Title: b.Metadata.Title, Previous: previous, Now: now, Values: changed}
		if !slices.Equal(previous, now) {
			updates = append(updates, abs.ItemUpdate{ID: ids[i], MediaPayload: field.payload(now)})
			sent = append(sent, ListChange{ItemID: ids[i], Title: b.Metadata.Title, Previous: previous})
		}
	}
	if len(updates) == 0 {
		return res, nil
	}
	if _, err := s.api.UpdateItems(ctx, updates); err != nil {
		return s.listFailure(ctx, sent, field, err)
	}
	res.Changed = len(updates)
	return res, nil
}

// listFailure is the result of a list write whose save of the books in sent
// failed with saveErr. It reads those books again. If none changed, the error
// wraps [ErrNotSaved] and Items is empty; if some did, it wraps
// [ErrPartlySaved] and Items has just those. If that read fails, what was
// saved is unknown: the error wraps [ErrWriteIncomplete] and Items has every
// book sent. Items keep only their Previous values, and the error also wraps
// saveErr.
func (s *Metadata) listFailure(ctx context.Context, sent []ListChange, field listField, saveErr error) (ListChangeResult, error) {
	ids := make([]string, len(sent))
	for i, it := range sent {
		ids[i] = it.ItemID
	}
	after, err := s.readBooks(ctx, ids)
	if err != nil {
		return ListChangeResult{Items: sent}, fmt.Errorf("%w: %w", ErrWriteIncomplete, saveErr)
	}
	var saved []ListChange
	for i, it := range sent {
		if !slices.Equal(field.of(after[i]), it.Previous) {
			saved = append(saved, it)
		}
	}
	return ListChangeResult{Items: saved}, failedSave(len(saved), saveErr)
}

// failedSave is the error of a save that failed with err, once a second read
// has found how many of its books were saved.
func failedSave(saved int, err error) error {
	if saved == 0 {
		return fmt.Errorf("%w: %w", ErrNotSaved, err)
	}
	return fmt.Errorf("%w: %w", ErrPartlySaved, err)
}

// Update sets the fields an [ItemChange] can set on books. Before any save it runs [checkChanges], reads every
// book ([ErrUnknownItems], [ErrBooksOnly]) and runs [checkFields]. A failed
// save returns what [Metadata.updateFailure] says. If only the read after the
// save fails, Now is empty and the error wraps [ErrReadBack].
func (s *Metadata) Update(ctx context.Context, changes []ItemChange) (UpdateResult, error) {
	changes, ids, err := checkChanges(changes)
	if err != nil {
		return UpdateResult{}, err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	before, err := s.readBooks(ctx, ids)
	if err != nil {
		return UpdateResult{}, err
	}
	for i, c := range changes {
		if changes[i], err = checkFields(c, before[i], i+1); err != nil {
			return UpdateResult{}, err
		}
	}
	res := UpdateResult{Items: make([]ItemUpdateResult, len(changes))}
	updates := make([]abs.ItemUpdate, len(changes))
	for i, c := range changes {
		res.Items[i] = ItemUpdateResult{ItemID: c.ItemID, Title: before[i].Metadata.Title, Previous: storedFields(before[i], c)}
		updates[i] = abs.ItemUpdate{ID: c.ItemID, MediaPayload: abs.MediaPayload{Metadata: metadataPayload(c)}}
	}
	n, err := s.api.UpdateItems(ctx, updates)
	if err != nil {
		return s.updateFailure(ctx, ids, changes, res.Items, err)
	}
	res.Changed = n
	after, err := s.readBooks(ctx, ids)
	if err != nil {
		return res, fmt.Errorf("%w: %w", ErrReadBack, err)
	}
	for i, c := range changes {
		res.Items[i].Now = storedFields(after[i], c)
	}
	return res, nil
}

// updateFailure is the result of an update whose save failed with saveErr.
// It reads the books again. If none changed, the error wraps [ErrNotSaved]
// and Items is empty; if some did, it wraps [ErrPartlySaved] and Items has
// just those. If that read fails, what was saved is unknown: the error wraps
// [ErrWriteIncomplete] and Items has every book. Items keep only their
// Previous values, and the error also wraps saveErr.
func (s *Metadata) updateFailure(ctx context.Context, ids []string, changes []ItemChange, items []ItemUpdateResult, saveErr error) (UpdateResult, error) {
	after, err := s.readBooks(ctx, ids)
	if err != nil {
		return UpdateResult{Items: items}, fmt.Errorf("%w: %w", ErrWriteIncomplete, saveErr)
	}
	var saved []ItemUpdateResult
	for i, c := range changes {
		if !sameFields(storedFields(after[i], c), items[i].Previous) {
			saved = append(saved, items[i])
		}
	}
	return UpdateResult{Items: saved}, failedSave(len(saved), saveErr)
}

// sameFields reports whether a and b hold the same values. A missing list
// and an empty one count as the same.
func sameFields(a, b ItemFields) bool {
	return samePointee(a.Title, b.Title) && samePointee(a.Language, b.Language) &&
		samePointee(a.Subtitle, b.Subtitle) && samePointee(a.Description, b.Description) &&
		sameList(a.Series, b.Series) && sameList(a.Authors, b.Authors) && sameList(a.Narrators, b.Narrators) &&
		samePointee(a.Publisher, b.Publisher) && samePointee(a.PublishedYear, b.PublishedYear)
}

// samePointee reports whether a and b are both nil or point to equal values.
func samePointee[T comparable](a, b *T) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

// sameList reports whether a and b are both nil or point to equal lists.
func sameList[T comparable](a, b *[]T) bool {
	return (a == nil) == (b == nil) && (a == nil || slices.Equal(*a, *b))
}

// checkChanges returns the changes and their ids trimmed: ids, every string
// field, and the names and sequences of the lists. It fails
// with [ErrNoItems] or [ErrTooManyItems] for none or more than
// [MaxItemsPerCall], an [*ItemError] for an empty or repeated id or a change
// that sets nothing, and [ErrTooManyDescriptions] for more than
// [MaxDescriptionsPerCall] descriptions. The caller's changes are left as
// they are.
func checkChanges(changes []ItemChange) ([]ItemChange, []string, error) {
	ids := make([]string, len(changes))
	descriptions := 0
	for i, c := range changes {
		ids[i] = c.ItemID
		if c.Description != nil {
			descriptions++
		}
	}
	ids, err := checkItemIDs(ids)
	if err != nil {
		return nil, nil, err
	}
	if descriptions > MaxDescriptionsPerCall {
		return nil, nil, fmt.Errorf("%w: %d, at most %d per call", ErrTooManyDescriptions, descriptions, MaxDescriptionsPerCall)
	}
	out := make([]ItemChange, len(changes))
	for i, c := range changes {
		if c.setsNothing() {
			return nil, nil, &ItemError{Position: i + 1, ItemID: ids[i], Reason: "sets none of title, language, subtitle, description, series, authors, narrators, publisher, publishedYear"}
		}
		out[i] = ItemChange{
			ItemID: ids[i], Title: trimmed(c.Title), Language: trimmed(c.Language), Subtitle: trimmed(c.Subtitle), Description: trimmed(c.Description),
			Series: mapPtr(c.Series, trimmedEntry), Authors: mapPtr(c.Authors, strings.TrimSpace), Narrators: mapPtr(c.Narrators, strings.TrimSpace),
			Publisher: trimmed(c.Publisher), PublishedYear: trimmed(c.PublishedYear),
		}
	}
	return out, ids, nil
}

// trimmed returns a new pointer to s without surrounding spaces, or nil if s
// is nil.
func trimmed(s *string) *string {
	if s == nil {
		return nil
	}
	return new(strings.TrimSpace(*s))
}

// checkFields checks the fields c sets on book b, the change at position
// pos, and returns c with its description cleaned. c is trimmed, as
// [checkChanges] returns it. An empty string, which clears, and a value equal
// to the stored one, both trimmed, pass untouched, except that a title can't
// be cleared. A new title must pass [checkPlain] with [MaxTitleLength], a new
// subtitle with [MaxSubtitleLength], and a new language or publisher with
// [MaxValueLength]; a new description must be at most [MaxDescriptionLength]
// characters and keep some text through [cleanHTML]; the lists must pass
// [checkLists], and a new published year [checkYear]. A failure is an
// [*ItemError].
func checkFields(c ItemChange, b *abs.BookMedia, pos int) (ItemChange, error) {
	m := b.Metadata
	if reason := cmp.Or(
		checkBookTitle(c.Title, m.Title),
		newPlain("language", c.Language, m.Language, MaxValueLength),
		newPlain("subtitle", c.Subtitle, m.Subtitle, MaxSubtitleLength),
	); reason != "" {
		return c, &ItemError{Position: pos, ItemID: c.ItemID, Title: m.Title, Reason: reason}
	}
	if isNew(c.Description, m.Description) {
		cleaned, reason := cleanDescription(*c.Description)
		if reason != "" {
			return c, &ItemError{Position: pos, ItemID: c.ItemID, Title: m.Title, Reason: reason}
		}
		c.Description = &cleaned
	}
	if reason := cmp.Or(
		checkLists(c, m),
		newPlain("publisher", c.Publisher, m.Publisher, MaxValueLength),
		checkYear(c.PublishedYear, m.PublishedYear),
	); reason != "" {
		return c, &ItemError{Position: pos, ItemID: c.ItemID, Title: m.Title, Reason: reason}
	}
	return c, nil
}

// newPlain returns why a plain-text field, as the noun it is ("subtitle"), is
// refused, or "". A value [isNew] rejects passes untouched; any other must
// pass [checkPlain] with limit.
func newPlain(what string, v *string, stored string, limit int) string {
	if !isNew(v, stored) {
		return ""
	}
	return badValue(what, *v, limit)
}

// checkBookTitle returns why a book title is refused, or "": a book must keep
// a title, so an empty one is refused, and a new one is checked by
// [newPlain] with [MaxTitleLength].
func checkBookTitle(title *string, stored string) string {
	if title != nil && *title == "" {
		return "title is empty; a book must keep a title"
	}
	return newPlain("title", title, stored, MaxTitleLength)
}

// checkYear returns why a published year is refused, or "". A value [isNew]
// rejects passes untouched; any other must be four ASCII digits.
func checkYear(year *string, stored string) string {
	if !isNew(year, stored) {
		return ""
	}
	if len(*year) == 4 && !strings.ContainsFunc(*year, func(r rune) bool { return r < '0' || r > '9' }) {
		return ""
	}
	return fmt.Sprintf(`publishedYear (%s) is not a four-digit year such as "2012"`, quoted(*year))
}

// setsNothing reports whether c sets none of the fields a change can set.
func (c ItemChange) setsNothing() bool {
	return c.Title == nil && c.Language == nil && c.Subtitle == nil && c.Description == nil &&
		c.Series == nil && c.Authors == nil && c.Narrators == nil && c.Publisher == nil && c.PublishedYear == nil
}

// isNew reports whether v sets a value that is neither empty nor, trimmed,
// the stored one.
func isNew(v *string, stored string) bool {
	return v != nil && *v != "" && strings.TrimSpace(*v) != strings.TrimSpace(stored)
}

// cleanDescription returns a new description through [cleanHTML], or why it
// is refused: too long as sent, or no text left once cleaned.
func cleanDescription(s string) (cleaned, reason string) {
	if n := utf8.RuneCountInString(s); n > MaxDescriptionLength {
		return "", fmt.Sprintf("description is %d characters long; at most %d", n, MaxDescriptionLength)
	}
	cleaned = cleanHTML(s)
	if !hasVisibleText(plainText(cleaned)) {
		return "", `description has no text left once markup outside the allowlist is removed; send "" to clear it`
	}
	return cleaned, ""
}

// checkLists returns why the series, authors and narrators c sets on a book
// with metadata m are refused, or "". See [checkNames] and [checkSeries].
func checkLists(c ItemChange, m abs.BookMetadata) string {
	return cmp.Or(
		checkSeries(c.Series, storedSeries(m)),
		checkNames("author", c.Authors, storedAuthors(m)),
		checkNames("narrator", c.Narrators, m.Narrators),
	)
}

// checkNames returns why the names a change sets, as the noun they are
// ("author"), are refused, or "". A nil list, or one equal to stored, passes
// untouched, stored being compared without the spaces around its values.
// Otherwise a name must not be empty, nor repeat another ignoring case, and
// each one stored does not hold must pass [checkPlain] with [MaxValueLength].
func checkNames(noun string, names *[]string, stored []string) string {
	if names == nil || slices.EqualFunc(*names, stored, func(n, s string) bool { return n == strings.TrimSpace(s) }) {
		return ""
	}
	if reason := checkShape(noun, *names); reason != "" {
		return reason
	}
	for _, n := range *names {
		if hasValue(stored, n) {
			continue
		}
		if reason := badValue(noun, n, MaxValueLength); reason != "" {
			return reason
		}
	}
	return ""
}

// checkSeries returns why a series list a change sets is refused, or "". A
// nil list, or one equal to stored, passes untouched. Otherwise a name must
// not be empty, nor repeat another ignoring case, and each entry must pass
// [checkEntry].
func checkSeries(list *[]SeriesEntry, stored []SeriesEntry) string {
	if list == nil || slices.EqualFunc(*list, stored, sameEntry) {
		return ""
	}
	if reason := checkShape("series", mapList(*list, func(e SeriesEntry) string { return e.Name })); reason != "" {
		return reason
	}
	for _, e := range *list {
		if reason := checkEntry(e, stored); reason != "" {
			return reason
		}
	}
	return ""
}

// checkEntry returns why a series entry, a trimmed one, is refused, or "". An
// entry that is stored, a name that is, and an empty sequence pass untouched;
// a new name must pass [checkPlain] with [MaxValueLength] and a new sequence
// with [MaxSequenceLength].
func checkEntry(e SeriesEntry, stored []SeriesEntry) string {
	if slices.ContainsFunc(stored, func(s SeriesEntry) bool { return sameEntry(e, s) }) {
		return ""
	}
	var name, sequence string
	if !slices.ContainsFunc(stored, func(s SeriesEntry) bool { return e.Name == strings.TrimSpace(s.Name) }) {
		name = badValue("series name", e.Name, MaxValueLength)
	}
	if e.Sequence != "" {
		sequence = badValue("series sequence", e.Sequence, MaxSequenceLength)
	}
	return cmp.Or(name, sequence)
}

// sameEntry reports whether the entry e, a trimmed one, is the stored entry s,
// whose name and sequence are compared without surrounding spaces.
func sameEntry(e, s SeriesEntry) bool {
	return e.Name == strings.TrimSpace(s.Name) && e.Sequence == strings.TrimSpace(s.Sequence)
}

// checkShape returns why the trimmed names of a list of the noun are refused,
// or "": one is empty, or one repeats an earlier one, which includes an exact
// repeat, ignoring case. Positions are 1-based.
func checkShape(noun string, names []string) string {
	for j, n := range names {
		if n == "" {
			return fmt.Sprintf("%s %d has no name", noun, j+1)
		}
		if i := slices.IndexFunc(names[:j], func(earlier string) bool { return strings.EqualFold(earlier, n) }); i >= 0 {
			return fmt.Sprintf("%s %d (%s) repeats %s %d (%s), ignoring case", noun, j+1, quoted(n), noun, i+1, quoted(names[i]))
		}
	}
	return ""
}

// badValue returns why [checkPlain] refuses v with a limit, as a reason that
// says what v is, or "" for a good value.
func badValue(what, v string, limit int) string {
	reason := checkPlain(v, limit)
	if reason == "" {
		return ""
	}
	return fmt.Sprintf("%s (%s) %s", what, quoted(v), reason)
}

// trimmedEntry returns e without the spaces around its name and sequence.
func trimmedEntry(e SeriesEntry) SeriesEntry {
	return SeriesEntry{Name: strings.TrimSpace(e.Name), Sequence: strings.TrimSpace(e.Sequence)}
}

// storedSeries returns the book's series as stored, never nil.
func storedSeries(m abs.BookMetadata) []SeriesEntry {
	return mapList(m.Series, func(r abs.SeriesRef) SeriesEntry { return SeriesEntry{Name: r.Name, Sequence: r.Sequence} })
}

// storedAuthors returns the names of the book's authors as stored, never nil.
func storedAuthors(m abs.BookMetadata) []string {
	return mapList(m.Authors, func(a abs.AuthorRef) string { return a.Name })
}

// storedNarrators returns the book's narrators as stored, never nil.
func storedNarrators(m abs.BookMetadata) []string {
	return append([]string{}, m.Narrators...)
}

// mapList returns f of each element of list, as a list that is never nil.
func mapList[T, U any](list []T, f func(T) U) []U {
	out := make([]U, len(list))
	for i, v := range list {
		out[i] = f(v)
	}
	return out
}

// mapPtr is [mapList] for a list a change may leave out: nil stays nil, and
// the result of anything else is never a pointer to nil.
func mapPtr[T, U any](list *[]T, f func(T) U) *[]U {
	if list == nil {
		return nil
	}
	return new(mapList(*list, f))
}

// storedFields returns the book's stored values for the fields c sets. A
// null reads as "" or as an empty list; a description is its HTML.
func storedFields(b *abs.BookMedia, c ItemChange) ItemFields {
	var f ItemFields
	if c.Title != nil {
		f.Title = new(b.Metadata.Title)
	}
	if c.Language != nil {
		f.Language = new(b.Metadata.Language)
	}
	if c.Subtitle != nil {
		f.Subtitle = new(b.Metadata.Subtitle)
	}
	if c.Description != nil {
		f.Description = new(b.Metadata.Description)
	}
	if c.Series != nil {
		f.Series = new(storedSeries(b.Metadata))
	}
	if c.Authors != nil {
		f.Authors = new(storedAuthors(b.Metadata))
	}
	if c.Narrators != nil {
		f.Narrators = new(storedNarrators(b.Metadata))
	}
	if c.Publisher != nil {
		f.Publisher = new(b.Metadata.Publisher)
	}
	if c.PublishedYear != nil {
		f.PublishedYear = new(b.Metadata.PublishedYear)
	}
	return f
}

// metadataPayload is the update that sends the fields c sets and no others.
// Series and authors go by name: Audiobookshelf finds each one regardless of
// case, or creates it.
func metadataPayload(c ItemChange) *abs.MetadataPayload {
	return &abs.MetadataPayload{
		Title:         c.Title,
		Language:      c.Language,
		Subtitle:      c.Subtitle,
		Description:   c.Description,
		Series:        mapPtr(c.Series, func(e SeriesEntry) abs.SeriesRef { return abs.SeriesRef{Name: e.Name, Sequence: e.Sequence} }),
		Authors:       mapPtr(c.Authors, func(name string) abs.AuthorRef { return abs.AuthorRef{Name: name} }),
		Narrators:     c.Narrators,
		Publisher:     c.Publisher,
		PublishedYear: c.PublishedYear,
	}
}
