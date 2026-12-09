package setup

import (
	"github.com/sierikov/audiobookshelf-mcp/internal/agents"
	"github.com/sierikov/audiobookshelf-mcp/internal/update"
)

// npmPackage is the npm package that carries this server.
const npmPackage = "@sierikov/audiobookshelf-mcp"

// EntryFor returns the command agents should run to start this server, for
// the binary at exe that was installed with m. version is the version of the
// running build, without a leading "v".
//
// An npm install gets an npx command pinned to that version, so the agent
// keeps running the version setup was run with. Anything else runs exe
// itself.
func EntryFor(m update.Method, exe, version string) agents.Entry {
	if m == update.MethodNPM {
		return agents.Entry{Command: "npx", Args: []string{"-y", npmPackage + "@" + version}}
	}
	return agents.Entry{Command: exe}
}
