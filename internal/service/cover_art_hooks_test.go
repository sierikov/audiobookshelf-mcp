package service

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/sierikov/audiobookshelf-mcp/internal/gemini"
)

var errNo = errors.New("no")

// refuse is a Confirm that keeps the quote it got and says no.
func refuse(got *[]CoverQuote) CoverHooks {
	return CoverHooks{Confirm: func(q CoverQuote) error {
		*got = append(*got, q)
		return errNo
	}}
}

// TestGenerate_ConfirmComesBeforeTheFirstRequest: the mock model fails the
// test if it is asked for anything.
func TestGenerate_ConfirmComesBeforeTheFirstRequest(t *testing.T) {
	api := hollyAPI(t, 1)
	api.EXPECT().Item(mock.Anything, "li_2").Return(bleedsItem(), nil).Once()
	api.EXPECT().ItemCover(mock.Anything, "li_2", CurrentCoverWidth).Return(hollyCover, nil).Once()
	art := NewCoverArt(api, NewMockImageModel(t))
	covers := append(coversIn("li_1", 1, 2), coversIn("li_2", 1)...)
	covers[1].Title = " Холли "
	var got []CoverQuote

	_, err := art.Generate(t.Context(), GenerateRequest{Covers: covers, TitleText: true, CoverHooks: refuse(&got)})

	require.ErrorIs(t, err, errNo)
	require.Len(t, got, 1, "asked once for all the covers")
	assert.Equal(t, CoverModelPro, got[0].Model, "no model is pro")
	assert.Equal(t, []QuotedCover{
		{Book: "Holly", Style: "style 1"},
		{Book: "Holly", ShownTitle: "Холли", Style: "style 2"},
		{Book: "If It Bleeds", Style: "style 1"},
	}, got[0].Covers)
	assert.InDelta(t, 0.48, got[0].EstimatedUSD, 1e-9)
	assert.Equal(t, Spend{}, art.spend())
}

func TestGenerate_NoTitleIsQuotedForACoverWithoutText(t *testing.T) {
	covers := coversIn("li_1", 1)
	covers[0].Title = "Холли"
	var got []CoverQuote

	_, err := NewCoverArt(hollyAPI(t, 1), NewMockImageModel(t)).Generate(t.Context(), GenerateRequest{
		Covers: covers, CoverHooks: refuse(&got),
	})

	require.ErrorIs(t, err, errNo)
	require.Len(t, got, 1)
	assert.Equal(t, []QuotedCover{{Book: "Holly", Style: "style 1"}}, got[0].Covers)
}

func TestGenerate_ConfirmIsNotAskedForACallThatFailsItsChecks(t *testing.T) {
	var got []CoverQuote

	_, err := NewCoverArt(NewMockCoverArtAPI(t), NewMockImageModel(t)).Generate(t.Context(), GenerateRequest{
		Covers: []NewCoverRequest{{ItemID: "li_1"}}, CoverHooks: refuse(&got),
	})

	require.Error(t, err, "a style is required")
	assert.Empty(t, got)
}

func TestClean_ConfirmComesBeforeTheRequest(t *testing.T) {
	api := NewMockCoverArtAPI(t)
	api.EXPECT().Item(mock.Anything, "li_1").Return(promptItem(), nil).Once()
	api.EXPECT().ItemCover(mock.Anything, "li_1", 1024).Return(jpegOf(t, gradient(64, 64)), nil).Once()
	var got []CoverQuote

	_, err := NewCoverArt(api, NewMockImageModel(t)).Clean(t.Context(), CleanRequest{
		ItemID: "li_1", Instructions: "remove the label", Model: CoverModelStandard, CoverHooks: refuse(&got),
	})

	require.ErrorIs(t, err, errNo)
	assert.Equal(t, []CoverQuote{{Model: CoverModelStandard, Covers: []QuotedCover{{Book: "Holly"}}, EstimatedUSD: 0.07}}, got)
}

// TestGenerate_ReportsEachFinishedCover: a cover Google fails to make is
// finished too, or the count would never reach the total.
func TestGenerate_ReportsEachFinishedCover(t *testing.T) {
	var calls atomic.Int32
	model, _ := modelAnswering(t, func(ctx context.Context, r gemini.Request) (gemini.Result, error) {
		if calls.Add(1) == 1 {
			return gemini.Result{}, &gemini.StatusError{Code: 500}
		}
		return makes(ctx, r)
	})
	var got [][2]int // no lock: the reports come one at a time, and -race checks it

	_, err := NewCoverArt(hollyAPI(t, 1), model).Generate(t.Context(), GenerateRequest{
		Covers:     coversIn("li_1", 1, 2, 3),
		CoverHooks: CoverHooks{Progress: func(done, total int) { got = append(got, [2]int{done, total}) }},
	})

	require.NoError(t, err)
	assert.Equal(t, [][2]int{{0, 3}, {1, 3}, {2, 3}, {3, 3}}, got)
}

func TestEveryCoverModelHasAPriceToQuote(t *testing.T) {
	for _, m := range []CoverModel{CoverModelPro, CoverModelStandard} {
		assert.Positive(t, coverPrices[m], m)
	}
}
