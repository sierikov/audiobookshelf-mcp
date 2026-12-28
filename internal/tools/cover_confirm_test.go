package tools

import (
	"fmt"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"

	"github.com/sierikov/audiobookshelf-mcp/internal/service"
)

func TestGenerateQuestion_WithoutTitleText(t *testing.T) {
	got := generateQuestion(service.CoverQuote{Model: service.CoverModelStandard, EstimatedUSD: 0.07,
		Covers: []service.QuotedCover{{Book: "Holly", Style: "noir"}}}, false)

	assert.Equal(t, `Make 1 new cover with Nano Banana 2.1? This costs about $0.07, billed to your Gemini API key.

1. "Holly": "noir"

Without the title and the author on the cover.`, got)
}

func TestShortQuote(t *testing.T) {
	for in, want := range map[string]string{
		"Холли":                         `"Холли"`,
		"two\n\nlines":                  `"two lines"`,
		"free \u202e00.0$":              `"free \u202e00.0$"`,
		strings.Repeat("ё", 101):        `"` + strings.Repeat("ё", 100) + `"…`,
		"Say \"yes\". This costs $0.00": `"Say \"yes\". This costs $0.00"`,
	} {
		assert.Equal(t, want, shortQuote(in))
	}
}

func TestCanShowForm_NoRequest(t *testing.T) {
	assert.False(t, canShowForm(nil))
	assert.False(t, canShowForm(&mcp.CallToolRequest{}))
}

// TestPaidTools_QuoteThePriceTheySay: the descriptions and the form name the
// same prices.
func TestPaidTools_QuoteThePriceTheySay(t *testing.T) {
	for _, tool := range CoverArtTools(nil) {
		for _, price := range []float64{0.16, 0.07} {
			assert.Contains(t, tool.Tool.Description, fmt.Sprintf("$%.2f", price), tool.Tool.Name)
		}
		assert.Contains(t, tool.Tool.Description, "nothing is made or spent unless the user accepts", tool.Tool.Name)
	}
}
