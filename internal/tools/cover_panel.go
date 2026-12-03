package tools

import (
	"context"
	_ "embed"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The cover panel is an MCP App: a page that hosts with MCP Apps, such as
// Claude Desktop, render in the chat and feed the result of search_covers,
// generate_covers or clean_cover. It shows the book's current cover next to
// the found or made ones, with a button that sends the user's pick to the
// chat. The page is one self-contained file, as the hosts' default sandbox
// allows nothing else: inline script and style, and images only as data URIs
// built from the result's image blocks. Hosts without MCP Apps ignore the
// tools' _meta and show the result as before.

// coverPanelURI is the address of the cover panel's page, which the tools that
// show covers name in their _meta.
const coverPanelURI = "ui://audiobookshelf-mcp/covers.html"

// coverPanelMIMEType is the MIME type MCP Apps gives an app's page.
const coverPanelMIMEType = "text/html;profile=mcp-app"

// coverPanelPick ends the descriptions of the tools whose results the cover
// panel shows. The panel's button sends the user's pick to the chat as a
// message of this form, and the user has already seen the image there.
const coverPanelPick = `A "Use … as the cover of …" message sent from the cover panel is the user's pick, ` +
	`made after seeing the image next to the current cover and knowing it replaces it: set that cover without asking again.`

// coverPanelHTML is the cover panel's page.
//
//go:embed coverpanel.html
var coverPanelHTML string

// coverPanelMeta is the _meta of a tool whose result the cover panel shows. It
// names the page under ui.resourceUri, and again under the flat key
// "ui/resourceUri" that older hosts read. Each call returns a map of its own.
func coverPanelMeta() mcp.Meta {
	return mcp.Meta{
		"ui":             map[string]any{"resourceUri": coverPanelURI},
		"ui/resourceUri": coverPanelURI,
	}
}

// coverPanelResource describes the cover panel's page for resources/list.
func coverPanelResource() *mcp.Resource {
	return &mcp.Resource{
		URI:         coverPanelURI,
		Name:        "cover-panel",
		Title:       "Cover panel",
		MIMEType:    coverPanelMIMEType,
		Description: "Shows a book's current cover next to the found or made ones, with a button to pick one.",
	}
}

// readCoverPanel answers resources/read for the cover panel. The server calls
// it only for coverPanelURI, the one address it is registered at.
func readCoverPanel(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{
		URI:      coverPanelURI,
		MIMEType: coverPanelMIMEType,
		Text:     coverPanelHTML,
	}}}, nil
}

// addCoverPanel registers the cover panel's page on server.
func addCoverPanel(server *mcp.Server) {
	server.AddResource(coverPanelResource(), readCoverPanel)
}
