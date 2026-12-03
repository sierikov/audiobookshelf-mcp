package tools

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// coverPanelPickText is the sentence that ends the descriptions of the tools
// the cover panel shows, word for word.
const coverPanelPickText = `A "Use … as the cover of …" message sent from the cover panel is the user's pick, ` +
	`made after seeing the image next to the current cover and knowing it replaces it: set that cover without asking again.`

// coverPanelTools are the tools whose results the cover panel shows.
var coverPanelTools = []string{"search_covers", "generate_covers", "clean_cover"}

// TestCoverPanel_ResourceOnlyWithCovers checks, through a client session, that
// the server offers the cover panel's page, and says it has resources, only
// with the covers toolset on, key or not; with covers off its capabilities are
// tools only, as before.
func TestCoverPanel_ResourceOnlyWithCovers(t *testing.T) {
	withKey := mockServices(t)
	noKey := mockServices(t)
	noKey.CoverArt = nil
	tests := []struct {
		name     string
		svcs     Services
		toolsets []string
		on       bool
	}{
		{"covers on and a key", withKey, []string{"covers"}, true},
		{"covers on and no key", noKey, []string{"covers"}, true},
		{"covers on through all", withKey, []string{"all"}, true},
		{"the defaults", withKey, nil, false},
		{"other toolsets", withKey, []string{"items", "metadata"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cs := connectSession(t, NewServer(tt.svcs, Options{Toolsets: tt.toolsets}))

			caps, err := json.Marshal(cs.InitializeResult().Capabilities)
			require.NoError(t, err)
			if !tt.on {
				assert.JSONEq(t, `{"tools":{}}`, string(caps), "tools only, and no list changes")
				_, err := cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: coverPanelURI})
				require.Error(t, err, "there is no cover panel")
				return
			}
			assert.JSONEq(t, `{"tools":{},"resources":{}}`, string(caps), "the resources list never changes either")

			list, err := cs.ListResources(t.Context(), nil)
			require.NoError(t, err)
			require.Len(t, list.Resources, 1)
			assert.Equal(t, &mcp.Resource{
				URI:         "ui://audiobookshelf-mcp/covers.html",
				Name:        "cover-panel",
				Title:       "Cover panel",
				MIMEType:    "text/html;profile=mcp-app",
				Description: "Shows a book's current cover next to the found or made ones, with a button to pick one.",
			}, list.Resources[0])

			read, err := cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: "ui://audiobookshelf-mcp/covers.html"})
			require.NoError(t, err)
			require.Len(t, read.Contents, 1)
			page := read.Contents[0]
			assert.Equal(t, "ui://audiobookshelf-mcp/covers.html", page.URI)
			assert.Equal(t, "text/html;profile=mcp-app", page.MIMEType)
			assert.Equal(t, coverPanelHTML, page.Text)
			assert.True(t, strings.HasPrefix(page.Text, "<!DOCTYPE html>"), "the page itself")
			assert.Empty(t, page.Blob)
		})
	}
}

// TestCoverPanel_ToolMeta checks, through a client session, that the tools
// the cover panel shows name it in _meta, under both keys, and that no other
// tool has UI meta.
func TestCoverPanel_ToolMeta(t *testing.T) {
	cs := connectSession(t, NewServer(mockServices(t), Options{Toolsets: []string{"all"}}))
	list, err := cs.ListTools(t.Context(), nil)
	require.NoError(t, err)

	seen := 0
	for _, tool := range list.Tools {
		raw, err := json.Marshal(tool)
		require.NoError(t, err)
		var listed struct {
			Meta map[string]any `json:"_meta"`
		}
		require.NoError(t, json.Unmarshal(raw, &listed))

		if !slices.Contains(coverPanelTools, tool.Name) {
			assert.NotContains(t, listed.Meta, "ui", tool.Name)
			assert.NotContains(t, listed.Meta, "ui/resourceUri", tool.Name)
			continue
		}
		seen++
		assert.Equal(t, map[string]any{
			"ui":             map[string]any{"resourceUri": "ui://audiobookshelf-mcp/covers.html"},
			"ui/resourceUri": "ui://audiobookshelf-mcp/covers.html",
		}, listed.Meta, tool.Name)
	}
	assert.Equal(t, len(coverPanelTools), seen, "all three tools are listed")
}

// TestCoverPanel_ToolMetaIsNotShared keeps each tool's _meta a map of its own,
// so changing one tool's can never change another's.
func TestCoverPanel_ToolMetaIsNotShared(t *testing.T) {
	tools := AllTools(Services{CoverArt: NewMockCoverArtService(t)})
	search := findTool(tools, "search_covers").Tool.Meta
	search["ui/resourceUri"] = "changed"

	assert.Equal(t, coverPanelURI, findTool(tools, "generate_covers").Tool.Meta["ui/resourceUri"])
	assert.Equal(t, coverPanelURI, coverPanelMeta()["ui/resourceUri"])
}

// TestCoverPanel_PageIsSelfContained checks what the default sandbox of MCP
// Apps needs: nothing loaded from anywhere, and the methods of the protocol.
func TestCoverPanel_PageIsSelfContained(t *testing.T) {
	page := coverPanelHTML

	for _, banned := range []string{
		"<script src", "<link", "http://", "https://",
		"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "new Function", "srcdoc",
	} {
		assert.NotContains(t, page, banned)
	}
	for _, method := range []string{
		"ui/initialize", "ui/notifications/initialized", "ui/notifications/tool-result",
		"ui/notifications/size-changed", "ui/message",
	} {
		assert.Contains(t, page, `"`+method+`"`)
	}
}

// TestCoverPanel_PageTexts pins the page's own words, which the brief fixes.
func TestCoverPanel_PageTexts(t *testing.T) {
	for _, want := range []string{
		`appInfo: { name: "audiobookshelf-covers", version: "1" }`,
		`const PROTOCOL_VERSION = "2026-01-26";`,
		`"Loading covers…"`,
		`"Use this cover"`,
		`"Replaces the current cover in Audiobookshelf."`,
		`"Sent to the chat."`,
		`"Couldn't send; tell the assistant in the chat."`,
		`"Use candidate " + n + " (" + address + ")" + ofBook(title, data.book.itemId)`,
		`"Use made cover " + n + " (" + idForMessage(imageId) + ")" + ofBook(cover.title, cover.itemId)`,
		`return " as the cover of «" + forMessage(title) + "»" + (id ? " (" + id + ")" : "") + ".";`,
		`replace(/[\p{Cc}\p{Cf}«»]/gu, "")`,
		`"Made " + spent.images + " covers since the server started, about $" + spent.estimatedUSD`,
		`{ role: "user", content: [{ type: "text", text: message }] }`,
		`new Set(["image/jpeg", "image/png", "image/webp", "image/gif"])`,
		"event.source !== window.parent",
	} {
		assert.Contains(t, coverPanelHTML, want)
	}
}

// TestCoverPanel_Descriptions checks the sentence about a pick sent from the
// cover panel, word for word, at the end of each tool the panel shows, and in
// no other tool.
func TestCoverPanel_Descriptions(t *testing.T) {
	assert.Equal(t, coverPanelPickText, coverPanelPick)
	for _, st := range AllTools(Services{CoverArt: NewMockCoverArtService(t)}) {
		desc := st.Tool.Description
		if slices.Contains(coverPanelTools, st.Tool.Name) {
			assert.True(t, strings.HasSuffix(desc, ". "+coverPanelPickText), "%s: %s", st.Tool.Name, desc)
		} else {
			assert.NotContains(t, desc, "cover panel", st.Tool.Name)
		}
	}
	search := findTool(AllTools(Services{}), "search_covers").Tool.Description
	assert.True(t, strings.HasSuffix(search, "after showing the user the old and new covers side by side and getting their yes. "+coverPanelPickText), search)
}
