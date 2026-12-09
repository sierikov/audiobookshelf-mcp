package tools

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sierikov/audiobookshelf-mcp/internal/toolsnaps"
)

// TestToolSnapshots compares every tool, as a client lists it with every
// toolset on and a Gemini key set, with its snapshot in __toolsnaps__. Run
// `make toolsnaps` to refresh them after a change on purpose.
func TestToolSnapshots(t *testing.T) {
	session := connectSession(t, NewServer(mockServices(t), Options{Toolsets: []string{"all"}}))
	res, err := session.ListTools(t.Context(), nil)
	require.NoError(t, err)
	require.NotEmpty(t, res.Tools)

	names := make([]string, 0, len(res.Tools))
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		t.Run(tool.Name, func(t *testing.T) {
			require.NoError(t, toolsnaps.Test(tool.Name, tool))
		})
	}

	entries, err := os.ReadDir("__toolsnaps__")
	require.NoError(t, err)
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".snap")
		assert.True(t, ok && slices.Contains(names, name), "__toolsnaps__/%s belongs to no tool; delete it", e.Name())
	}
}
