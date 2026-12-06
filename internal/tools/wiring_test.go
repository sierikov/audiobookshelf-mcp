package tools

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/suite"

	"github.com/sierikov/audiobookshelf-mcp/internal/abs"
	"github.com/sierikov/audiobookshelf-mcp/internal/abs/abstest"
	"github.com/sierikov/audiobookshelf-mcp/internal/service"
)

// wiringSuite runs tools on the real services and HTTP client against a fake
// Audiobookshelf server. These are the original end-to-end handler tests,
// kept to prove the layers fit together. Set routes, then call StartServer.
type wiringSuite struct {
	suite.Suite
	routes map[string]any
	svcs   Services
	srv    *abstest.Server
	// fetch downloads cover images: [loopbackFetcher] unless a test sets
	// another before StartServer.
	fetch service.ImageFetcher
}

func (s *wiringSuite) SetupTest() {
	s.routes = make(map[string]any)
	s.fetch = loopbackFetcher{}
}

// loopbackFetcher downloads cover images from a test's image host. The real
// fetcher refuses that host, as it runs on this machine; the real fetcher's
// own checks are tested in the service package.
type loopbackFetcher struct{}

func (loopbackFetcher) Fetch(ctx context.Context, imageURL string) (abs.Image, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, imageURL, http.NoBody)
	if err != nil {
		return abs.Image{}, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return abs.Image{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return abs.Image{}, err
	}
	return abs.Image{Data: data, MIMEType: resp.Header.Get("Content-Type")}, nil
}

// StartServer starts the fake API with the current routes and wires the real
// client and services to it.
func (s *wiringSuite) StartServer() {
	s.srv = abstest.NewServer(s.T(), s.routes)
	client := abs.NewClient(s.srv.URL, abstest.Token)
	s.svcs = Services{
		Libraries: service.NewLibraries(client),
		Items:     service.NewItems(client),
		Playback:  service.NewPlayback(client),
		Browse:    service.NewBrowse(client),
		Chapters:  service.NewChapters(client),
		Metadata:  service.NewMetadata(client),
		Covers:    service.NewCovers(client, s.fetch, s.srv.URL),
	}
}

// tool returns the named tool wired to the services.
func (s *wiringSuite) tool(name string) *ServerTool {
	return findTool(AllTools(s.svcs), name)
}

// callTool invokes a tool handler with the given args.
func (s *wiringSuite) callTool(tool *ServerTool, args map[string]any) *mcp.CallToolResult {
	s.T().Helper()
	s.Require().NotNil(tool, "tool must not be nil")
	result, err := tool.Handler(context.Background(), &mcp.CallToolRequest{}, args)
	s.Require().NoError(err)
	return result
}

// resultJSON unmarshals the text content into v.
func (s *wiringSuite) resultJSON(result *mcp.CallToolResult, v any) {
	s.T().Helper()
	text := resultText(result)
	s.Require().NotEmpty(text, "result has no text content")
	s.Require().NoError(json.Unmarshal([]byte(text), v))
}
