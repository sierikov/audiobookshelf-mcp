package service

import (
	"fmt"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckItemIDs(t *testing.T) {
	t.Run("trims ids", func(t *testing.T) {
		got, err := checkItemIDs([]string{" li_1", "li_2 "})

		require.NoError(t, err)
		assert.Equal(t, []string{"li_1", "li_2"}, got)
	})
	t.Run("no ids", func(t *testing.T) {
		_, err := checkItemIDs([]string{})

		assert.ErrorIs(t, err, ErrNoItems)
	})
	t.Run("too many ids", func(t *testing.T) {
		ids := make([]string, MaxItemsPerCall+1)
		for i := range ids {
			ids[i] = "li_" + strconv.Itoa(i)
		}

		_, err := checkItemIDs(ids)

		require.ErrorIs(t, err, ErrTooManyItems)
		assert.Contains(t, err.Error(), "101, at most 100 per call")
	})
	t.Run("exactly the maximum is fine", func(t *testing.T) {
		ids := make([]string, MaxItemsPerCall)
		for i := range ids {
			ids[i] = "li_" + strconv.Itoa(i)
		}

		got, err := checkItemIDs(ids)

		require.NoError(t, err)
		assert.Len(t, got, MaxItemsPerCall)
	})
	t.Run("empty id", func(t *testing.T) {
		_, err := checkItemIDs([]string{"li_1", ""})

		var ie *ItemError
		require.ErrorAs(t, err, &ie)
		assert.Equal(t, 2, ie.Position)
		assert.Equal(t, "item 2 (): has no id", err.Error())
	})
	t.Run("repeated id after trimming", func(t *testing.T) {
		_, err := checkItemIDs([]string{"li_1", " li_1"})

		var ie *ItemError
		require.ErrorAs(t, err, &ie)
		assert.Equal(t, "li_1", ie.ItemID)
		assert.Equal(t, "item 2 (li_1): is listed twice", err.Error())
	})
	t.Run("ids differing in case are distinct", func(t *testing.T) {
		got, err := checkItemIDs([]string{"li_a", "li_A"})

		require.NoError(t, err)
		assert.Equal(t, []string{"li_a", "li_A"}, got)
	})
}

func TestCheckValues(t *testing.T) {
	t.Run("trims values", func(t *testing.T) {
		got, err := checkValues([]string{" Science Fiction "}, addToList)

		require.NoError(t, err)
		assert.Equal(t, []string{"Science Fiction"}, got)
	})
	t.Run("no values", func(t *testing.T) {
		_, err := checkValues([]string{}, addToList)

		assert.ErrorIs(t, err, ErrNoValues)
	})
	t.Run("empty value", func(t *testing.T) {
		_, err := checkValues([]string{"A", " "}, addToList)

		var ve *ValueError
		require.ErrorAs(t, err, &ve)
		assert.Equal(t, 2, ve.Position)
		assert.Equal(t, "value 2 is empty", err.Error())
	})
	t.Run("case variants to add", func(t *testing.T) {
		_, err := checkValues([]string{"Fiction", "fiction"}, addToList)

		var ve *ValueError
		require.ErrorAs(t, err, &ve)
		assert.Equal(t, 2, ve.Position)
		assert.Equal(t, `value 2 differs only in case from value 1 ("Fiction")`, err.Error())
	})
	t.Run("case variants to add, in Cyrillic", func(t *testing.T) {
		_, err := checkValues([]string{"Фантастика", "фантастика"}, addToList)

		assert.EqualError(t, err, `value 2 differs only in case from value 1 ("Фантастика")`)
	})
	// A book can hold Sci-Fi and sci-fi both, and one call removes them.
	t.Run("case variants to remove", func(t *testing.T) {
		got, err := checkValues([]string{"Sci-Fi", " sci-fi"}, removeFromList)

		require.NoError(t, err)
		assert.Equal(t, []string{"Sci-Fi", "sci-fi"}, got)
	})
	for _, op := range []listOp{addToList, removeFromList} {
		t.Run(fmt.Sprintf("a repeat, op %d", op), func(t *testing.T) {
			_, err := checkValues([]string{"Fiction", " Fiction"}, op)

			assert.EqualError(t, err, `value 2 repeats value 1 ("Fiction")`)
		})
	}
}

func TestAddValues(t *testing.T) {
	tests := []struct {
		name         string
		current, add []string
		want, added  []string
		conflict     string
	}{
		{"into nil", nil, []string{"A"}, []string{"A"}, []string{"A"}, ""},
		{"skips present", []string{"A"}, []string{"A", "B"}, []string{"A", "B"}, []string{"B"}, ""},
		{"all present", []string{"A", "B"}, []string{"B", "A"}, []string{"A", "B"}, nil, ""},
		{"added in request order", []string{"B"}, []string{"C", "B", "A"}, []string{"B", "C", "A"}, []string{"C", "A"}, ""},
		{"case conflict", []string{"fiction"}, []string{"Fiction"}, []string{"fiction", "Fiction"}, []string{"Fiction"},
			`already has "fiction"; remove it before adding "Fiction"`},
		{"stored with spaces is present", []string{"Fiction "}, []string{"Fiction"}, []string{"Fiction "}, nil, ""},
		{"case conflict with stored spaces names the stored value", []string{"fiction "}, []string{"Fiction"},
			[]string{"fiction ", "Fiction"}, []string{"Fiction"},
			`already has "fiction "; remove it before adding "Fiction"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, added, conflict := addValues(tt.current, tt.add)

			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.added, added)
			assert.Equal(t, tt.conflict, conflict)
		})
	}

	t.Run("does not change the input", func(t *testing.T) {
		backing := []string{"A", ""}
		current := backing[:1]

		got, _, _ := addValues(current, []string{"B"})

		assert.Equal(t, []string{"A", "B"}, got)
		assert.Equal(t, []string{"A"}, current)
		assert.Empty(t, backing[1])
	})
}

func TestRemoveValues(t *testing.T) {
	tests := []struct {
		name            string
		current, remove []string
		want, removed   []string
	}{
		{"drops match", []string{"A", "B"}, []string{"A"}, []string{"B"}, []string{"A"}},
		{"to empty", []string{"A"}, []string{"A"}, []string{}, []string{"A"}},
		{"from nil", nil, []string{"A"}, []string{}, nil},
		{"exact match only", []string{"Fiction"}, []string{"fiction"}, []string{"Fiction"}, nil},
		{"removed in request order", []string{"B", "A", "C"}, []string{"A", "D", "B"}, []string{"C"}, []string{"A", "B"}},
		{"stored with spaces matches", []string{"Fiction "}, []string{"Fiction"}, []string{}, []string{"Fiction"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, removed := removeValues(tt.current, tt.remove)

			assert.NotNil(t, got, "removing every value sends []")
			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.removed, removed)
		})
	}
}

func TestMatchesFilter(t *testing.T) {
	m := MetadataItem{
		Genres:      []string{"Fantasy", "Adventure"},
		Tags:        []string{"to-read"},
		Language:    "English",
		Description: "text",
	}
	tests := []struct {
		name string
		f    ItemFilter
		want bool
	}{
		{"empty filter", ItemFilter{}, true},
		{"genre", ItemFilter{Genre: "Fantasy"}, true},
		{"genre absent", ItemFilter{Genre: "Horror"}, false},
		{"genre is case sensitive", ItemFilter{Genre: "fantasy"}, false},
		{"tag", ItemFilter{Tag: "to-read"}, true},
		{"tag absent", ItemFilter{Tag: "read"}, false},
		{"language", ItemFilter{Language: "English"}, true},
		{"language is case sensitive", ItemFilter{Language: "english"}, false},
		{"missing genres but has them", ItemFilter{Missing: MissingGenres}, false},
		{"genre and language", ItemFilter{Genre: "Fantasy", Language: "English"}, true},
		{"genre ok, language not", ItemFilter{Genre: "Fantasy", Language: "German"}, false},
		{"language ok, genre not", ItemFilter{Genre: "Horror", Language: "English"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, matchesFilter(m, tt.f))
		})
	}

	t.Run("missing filter selects books lacking the field", func(t *testing.T) {
		bare := MetadataItem{}

		assert.True(t, matchesFilter(bare, ItemFilter{Missing: MissingTags}))
		assert.False(t, matchesFilter(m, ItemFilter{Missing: MissingTags}))
	})
}

func TestIsMissing(t *testing.T) {
	full := MetadataItem{Genres: []string{"G"}, Tags: []string{"T"}, Language: "English", Description: "Text"}
	tests := []struct {
		name string
		m    MetadataItem
		f    MissingField
		want bool
	}{
		{"empty description", MetadataItem{Description: " "}, MissingDescription, true},
		{"invisible-only description", MetadataItem{Description: "\u200e\u200d"}, MissingDescription, true},
		{"description present", full, MissingDescription, false},
		{"description that looks like markup", MetadataItem{Description: "<untitled>"}, MissingDescription, false},
		{"blank language", MetadataItem{Language: "  "}, MissingLanguage, true},
		{"language present", full, MissingLanguage, false},
		{"empty genres", MetadataItem{}, MissingGenres, true},
		{"genres present", full, MissingGenres, false},
		{"empty tags", MetadataItem{}, MissingTags, true},
		{"tags present", full, MissingTags, false},
		{"unknown field", MetadataItem{}, MissingField("other"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, isMissing(tt.m, tt.f))
		})
	}
}

func TestCountValues(t *testing.T) {
	t.Run("by count then name", func(t *testing.T) {
		got := countValues([][]string{{"B", "A"}, {"A"}, nil})

		assert.Equal(t, []ValueCount{{Name: "A", Count: 2}, {Name: "B", Count: 1}}, got)
	})
	t.Run("ties by name", func(t *testing.T) {
		got := countValues([][]string{{"B"}, {"A"}})

		assert.Equal(t, []ValueCount{{Name: "A", Count: 1}, {Name: "B", Count: 1}}, got)
	})
	t.Run("a value twice in one book counts once", func(t *testing.T) {
		got := countValues([][]string{{"Horror", "Horror"}, {"Horror"}})

		assert.Equal(t, []ValueCount{{Name: "Horror", Count: 2}}, got)
	})
	t.Run("nothing", func(t *testing.T) {
		assert.Empty(t, countValues(nil))
	})
}

func TestMissingFieldsAndProviders(t *testing.T) {
	assert.Equal(t,
		[]MissingField{MissingGenres, MissingTags, MissingLanguage, MissingDescription},
		MissingFields())
	assert.Equal(t,
		[]string{"fantlab", "google", "audible", "openlibrary", "itunes"},
		MetadataProviders())
}
