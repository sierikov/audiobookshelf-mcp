package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/sierikov/audiobookshelf-mcp/internal/service"
)

// confirmKey names the form that asks for the user's yes, among a call's input
// requests and the answers to them.
const confirmKey = "confirm"

// yesNoForm is a form without fields, so all there is to it is to accept or to
// decline. It is JSON because a jsonschema.Schema leaves an empty properties
// out, and MCP requires it.
var yesNoForm = json.RawMessage(`{"type":"object","properties":{}}`)

// errAskFirst stops a paid call that the user has not been asked about yet.
var errAskFirst = errors.New("ask the user first")

// paidCall is a call of a tool that costs money. question is what the form
// asks, and run makes the covers.
type paidCall struct {
	tool     string // the tool's name
	failure  string // the start of its error results
	question func(service.CoverQuote) string
	run      func(service.CoverHooks) (service.CoverArtResult, error)
}

// do runs the call. If the client can show a form, the user is asked first,
// and nothing is spent unless they accept: the first round stops at
// [service.CoverHooks].Confirm, after every check, and answers with the form,
// and the client, or the SDK for one with an older protocol, calls again with
// the user's answer. For any other client the assistant asks in the chat, as
// the tools' descriptions say.
func (c paidCall) do(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	hooks := service.CoverHooks{Progress: coverProgress(ctx, req)}
	var form *mcp.CallToolResult
	if canShowForm(req) {
		answer, answered := req.Params.InputResponses[confirmKey].(*mcp.ElicitResult)
		switch {
		case !answered:
			hooks.Confirm = func(q service.CoverQuote) error {
				form = &mcp.CallToolResult{InputRequests: mcp.InputRequestMap{
					confirmKey: &mcp.ElicitParams{Mode: "form", Message: c.question(q), RequestedSchema: yesNoForm},
				}}
				return errAskFirst
			}
		case answer.Action != "accept":
			return errResult(notConfirmed(c.tool))
		}
	}
	res, err := c.run(hooks)
	switch {
	case form != nil && errors.Is(err, errAskFirst):
		return form, nil
	case err != nil:
		return failure(ctx, c.failure, err)
	}
	return coverArtResult(res)
}

// canShowForm reports whether the client of req can show the user a form. One
// that supports elicitation and names no mode supports forms.
func canShowForm(req *mcp.CallToolRequest) bool {
	if req == nil || req.Params == nil {
		return false
	}
	caps := req.ClientCapabilities()
	return caps != nil && caps.Elicitation != nil && (caps.Elicitation.Form != nil || caps.Elicitation.URL == nil)
}

// notConfirmed is the error for a form of tool that the user declined or
// closed. Some apps have closed forms without showing them.
func notConfirmed(tool string) string {
	return "nothing was made or spent: the user did not accept the form that asks before " + tool + " spends money. " +
		"Don't call it again unless they ask you to. If they saw no form, their app closed it by itself, and updating the app may help."
}

// coverProgress returns a function that tells the client how many covers are
// finished, or nil when the client didn't ask (see [progressSender]).
func coverProgress(ctx context.Context, req *mcp.CallToolRequest) func(done, total int) {
	send := progressSender(ctx, req)
	if send == nil {
		return nil
	}
	return func(done, total int) {
		send(float64(done), float64(total), fmt.Sprintf("%d of %s finished", done, countOf(total, "cover")))
	}
}

// generateQuestion is what the form of generate_covers asks: the covers, by
// book, title text and style, and what they cost. The price comes first, on a
// line with nothing in it that came from elsewhere.
func generateQuestion(q service.CoverQuote, titleText bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Make %s with %s? %s\n", countOf(len(q.Covers), "new cover"), modelName(q.Model), costLine(q))
	for i, c := range q.Covers {
		fmt.Fprintf(&b, "\n%d. %s", i+1, shortQuote(c.Book))
		if c.ShownTitle != "" {
			b.WriteString(", with the title " + shortQuote(c.ShownTitle))
		}
		b.WriteString(": " + shortQuote(c.Style))
	}
	if !titleText {
		b.WriteString("\n\nWithout the title and the author on the cover.")
	}
	return b.String()
}

// cleanQuestion is what the form of clean_cover asks, in the same way.
func cleanQuestion(q service.CoverQuote, instructions string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Clean a cover with %s? %s\n", modelName(q.Model), costLine(q))
	for _, c := range q.Covers {
		b.WriteString("\nBook: " + shortQuote(c.Book))
	}
	b.WriteString("\nChange: " + shortQuote(instructions))
	return b.String()
}

func costLine(q service.CoverQuote) string {
	return fmt.Sprintf("This costs about $%.2f, billed to your Gemini API key.", q.EstimatedUSD)
}

// modelName is the name Google sells m under.
func modelName(m service.CoverModel) string {
	if m == service.CoverModelStandard {
		return "Nano Banana 2.1"
	}
	return "Nano Banana Pro"
}

// countOf is n and thing, in the plural unless n is 1.
func countOf(n int, thing string) string {
	if n == 1 {
		return "1 " + thing
	}
	return strconv.Itoa(n) + " " + thing + "s"
}

// shortQuote is s in quotes on one line, cut to 100 characters, with invisible
// characters escaped, so that no text can pass for another part of the form.
func shortQuote(s string) string {
	const most = 100
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > most {
		return strconv.Quote(string(r[:most])) + "…"
	}
	return strconv.Quote(string(r))
}
