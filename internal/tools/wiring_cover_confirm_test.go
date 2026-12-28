package tools

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// formClient is a client app: what it can show, the protocol it speaks, how
// its user answers a form, and what it saw.
type formClient struct {
	elicitation *mcp.ElicitationCapabilities // nil for an app without forms
	protocol    string                       // empty for the latest
	action      string                       // the user's answer to a form

	mu       sync.Mutex
	forms    []*mcp.ElicitParams
	progress []string
}

var formsOnly = &mcp.ElicitationCapabilities{Form: &mcp.FormElicitationCapabilities{}}

// callFrom calls a tool from the app c, with a progress token.
func (s *CoverArtWiringSuite) callFrom(c *formClient, name string, args map[string]any) *mcp.CallToolResult {
	s.T().Helper()
	opts := &mcp.ClientOptions{
		Capabilities: &mcp.ClientCapabilities{Elicitation: c.elicitation},
		ProgressNotificationHandler: func(_ context.Context, r *mcp.ProgressNotificationClientRequest) {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.progress = append(c.progress, r.Params.Message)
		},
	}
	if c.elicitation != nil {
		opts.ElicitationHandler = func(_ context.Context, r *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.forms = append(c.forms, r.Params)
			return &mcp.ElicitResult{Action: c.action}, nil
		}
	}
	st, ct := mcp.NewInMemoryTransports()
	_, err := NewServer(s.svcs, Options{Toolsets: []string{"all"}}).Connect(s.T().Context(), st, nil)
	s.Require().NoError(err)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, opts).
		Connect(s.T().Context(), ct, &mcp.ClientSessionOptions{ProtocolVersion: c.protocol})
	s.Require().NoError(err)
	defer func() { _ = cs.Close() }()

	ctx, cancel := context.WithTimeout(s.T().Context(), 5*time.Second)
	defer cancel()
	params := &mcp.CallToolParams{Name: name, Arguments: args}
	params.SetProgressToken("covers-1")
	result, err := cs.CallTool(ctx, params)
	s.Require().NoError(err)
	return result
}

// protocols are the newest protocol, where the client calls again with the
// answer, and the one before, where the server asks in the middle of a call.
var protocols = map[string]string{"newest protocol": "", "2025-11-25": "2025-11-25"}

func twoCovers() map[string]any {
	return map[string]any{"covers": []any{
		map[string]any{"itemId": "li_1", "style": "moody watercolour"},
		map[string]any{"itemId": "li_1", "style": "pop art", "title": "Холли"},
	}}
}

func (s *CoverArtWiringSuite) TestGenerateCovers_AcceptedForm() {
	for name, protocol := range protocols {
		s.Run(name, func() {
			g := s.fakeGemini(makesImage)
			s.hollyRoutes()
			s.startArt(g)
			app := &formClient{elicitation: formsOnly, protocol: protocol, action: "accept"}

			result := s.callFrom(app, "generate_covers", twoCovers())

			s.Require().False(result.IsError, resultText(result))
			s.Len(result.Content, 4, "the text, the current cover and the two made")
			s.EqualValues(2, g.requests.Load())
			s.Require().Len(app.forms, 1, "the user is asked once")
			s.Equal("form", app.forms[0].Mode)
			s.Equal(map[string]any{"type": "object", "properties": map[string]any{}}, app.forms[0].RequestedSchema)
			s.Equal(`Make 2 new covers with Nano Banana Pro? This costs about $0.32, billed to your Gemini API key.

1. "Holly": "moody watercolour"
2. "Holly", with the title "Холли": "pop art"`, app.forms[0].Message)
			s.Eventually(func() bool {
				app.mu.Lock()
				defer app.mu.Unlock()
				return len(app.progress) == 3
			}, 5*time.Second, 10*time.Millisecond)
			s.Equal([]string{"0 of 2 covers finished", "1 of 2 covers finished", "2 of 2 covers finished"}, app.progress)
		})
	}
}

// TestPaidTools_NothingIsSpentWithoutAYes is the point of the form.
func (s *CoverArtWiringSuite) TestPaidTools_NothingIsSpentWithoutAYes() {
	calls := map[string]map[string]any{
		"generate_covers": twoCovers(),
		"clean_cover":     {"itemId": "li_1", "instructions": "remove the store label"},
	}
	for name, protocol := range protocols {
		for tool, args := range calls {
			for _, action := range []string{"decline", "cancel"} {
				s.Run(strings.Join([]string{name, tool, action}, " "), func() {
					g := s.fakeGemini(makesImage)
					s.hollyRoutes()
					s.startArt(g)
					app := &formClient{elicitation: formsOnly, protocol: protocol, action: action}

					result := s.callFrom(app, tool, args)

					s.EqualValues(0, g.requests.Load(), "Google is not asked for anything")
					s.Len(app.forms, 1)
					assertToolError(s.T(), notConfirmed(tool), result)
				})
			}
		}
	}
}

func (s *CoverArtWiringSuite) TestCleanCover_AcceptedForm() {
	g := s.fakeGemini(makesImage)
	s.hollyRoutes()
	s.startArt(g)
	app := &formClient{elicitation: formsOnly, action: "accept"}

	result := s.callFrom(app, "clean_cover", map[string]any{
		"itemId": "li_1", "instructions": "remove the store label", "model": "standard",
	})

	s.Require().False(result.IsError, resultText(result))
	s.EqualValues(1, g.requests.Load())
	s.Require().Len(app.forms, 1)
	s.Equal(`Clean a cover with Nano Banana 2.1? This costs about $0.07, billed to your Gemini API key.

Book: "Holly"
Change: "remove the store label"`, app.forms[0].Message)
}

// TestGenerateCovers_AppsWithoutForms: the assistant asks in the chat there,
// as before, so the call goes through.
func (s *CoverArtWiringSuite) TestGenerateCovers_AppsWithoutForms() {
	apps := map[string]*mcp.ElicitationCapabilities{
		"no elicitation":     nil,
		"only web addresses": {URL: &mcp.URLElicitationCapabilities{}},
	}
	for name, elicitation := range apps {
		s.Run(name, func() {
			g := s.fakeGemini(makesImage)
			s.hollyRoutes()
			s.startArt(g)
			app := &formClient{elicitation: elicitation, action: "decline"}

			result := s.callFrom(app, "generate_covers", twoCovers())

			s.Require().False(result.IsError, resultText(result))
			s.EqualValues(2, g.requests.Load())
			s.Empty(app.forms)
		})
	}
}

// TestGenerateCovers_NoFormForACallThatWouldFail: the user is not asked about
// covers that can't be made.
func (s *CoverArtWiringSuite) TestGenerateCovers_NoFormForACallThatWouldFail() {
	g := s.fakeGemini(makesImage)
	s.startArt(g) // no routes: Audiobookshelf knows no book
	app := &formClient{elicitation: formsOnly, action: "accept"}

	result := s.callFrom(app, "generate_covers", twoCovers())

	s.True(result.IsError)
	s.Contains(resultText(result), generateCoversFailure)
	s.Empty(app.forms)
	s.EqualValues(0, g.requests.Load())
}
