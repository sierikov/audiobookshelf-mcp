package tools

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type manifestTool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// TestManifestToolsMatchServer keeps the tool list in manifest.json, which
// registries and marketplaces display, in sync with the tools the server registers.
func TestManifestToolsMatchServer(t *testing.T) {
	data, err := os.ReadFile("../../manifest.json")
	require.NoError(t, err)

	var manifest struct {
		Tools []manifestTool `json:"tools"`
	}
	require.NoError(t, json.Unmarshal(data, &manifest))

	declared := make(map[string]string, len(manifest.Tools))
	for _, mt := range manifest.Tools {
		declared[mt.Name] = mt.Description
	}

	// The made-cover tools are there only when the server has a Gemini key, and
	// the manifest lists every tool a user may get.
	tools := AllTools(Services{CoverArt: NewMockCoverArtService(t)})

	serverNames := make([]string, 0, len(tools))
	for _, st := range tools {
		serverNames = append(serverNames, st.Tool.Name)
	}
	manifestNames := make([]string, 0, len(manifest.Tools))
	for _, mt := range manifest.Tools {
		manifestNames = append(manifestNames, mt.Name)
	}
	require.ElementsMatch(t, serverNames, manifestNames, "manifest.json tools differ from registered tools")

	for _, st := range tools {
		assert.True(t, strings.HasPrefix(declared[st.Tool.Name], st.Tool.Description),
			"manifest description for %s should start with %q, got %q", st.Tool.Name, st.Tool.Description, declared[st.Tool.Name])
	}
}

// geminiKeyEnv is the variable the server reads its Gemini API key from.
const geminiKeyEnv = "AUDIOBOOKSHELF_MCP_GEMINI_API_KEY"

// TestManifestLetsTheUserSetTheGeminiKey keeps an extension install able to
// turn the made-cover tools on: an optional, secret field whose value reaches
// the server through its environment, the way the token's does. Its default is
// empty, so a field left blank reaches the server as no key rather than as the
// unfilled ${user_config.gemini_api_key} placeholder.
func TestManifestLetsTheUserSetTheGeminiKey(t *testing.T) {
	data, err := os.ReadFile("../../manifest.json")
	require.NoError(t, err)

	var manifest struct {
		Server struct {
			MCPConfig struct {
				Env map[string]string `json:"env"`
			} `json:"mcp_config"`
		} `json:"server"`
		UserConfig map[string]map[string]any `json:"user_config"`
	}
	require.NoError(t, json.Unmarshal(data, &manifest))

	assert.Equal(t, map[string]any{
		"type":        "string",
		"title":       "Gemini API key (optional, paid)",
		"description": "For making new covers with Google's Nano Banana models, about $0.07 to $0.16 a cover. Leave empty to keep made covers off.",
		"default":     "",
		"sensitive":   true,
		"required":    false,
	}, manifest.UserConfig["gemini_api_key"])
	assert.Equal(t, "${user_config.gemini_api_key}", manifest.Server.MCPConfig.Env[geminiKeyEnv])
	// The token's field is the model: its shape is the one the host knows.
	assert.Equal(t, "${user_config.audiobookshelf_token}", manifest.Server.MCPConfig.Env["AUDIOBOOKSHELF_TOKEN"])
}

// TestManifestUserConfigHasDefaults checks that every user_config field an
// environment variable refers to is required or has a default. Without one, a
// host may pass the literal placeholder; the server treats that as unset, but
// a default keeps hosts from sending it at all.
func TestManifestUserConfigHasDefaults(t *testing.T) {
	data, err := os.ReadFile("../../manifest.json")
	require.NoError(t, err)

	var manifest struct {
		Server struct {
			MCPConfig struct {
				Env map[string]string `json:"env"`
			} `json:"mcp_config"`
		} `json:"server"`
		UserConfig map[string]struct {
			Required bool    `json:"required"`
			Default  *string `json:"default"`
		} `json:"user_config"`
	}
	require.NoError(t, json.Unmarshal(data, &manifest))
	require.NotEmpty(t, manifest.Server.MCPConfig.Env)

	for name, value := range manifest.Server.MCPConfig.Env {
		key, ok := strings.CutPrefix(value, "${user_config.")
		if !ok {
			continue // a fixed value, not one the user fills in
		}
		key, ok = strings.CutSuffix(key, "}")
		require.True(t, ok, "%s is not a user_config placeholder: %s", name, value)
		entry, found := manifest.UserConfig[key]
		require.True(t, found, "%s refers to unknown user_config %q", name, key)
		assert.True(t, entry.Required || entry.Default != nil, "user_config %q (for %s) is optional without a default", key, name)
	}
}

// TestServerJSONListsTheGeminiKey keeps a registry install able to set the key.
func TestServerJSONListsTheGeminiKey(t *testing.T) {
	data, err := os.ReadFile("../../server.json")
	require.NoError(t, err)

	var server struct {
		Packages []struct {
			RegistryType         string `json:"registryType"`
			EnvironmentVariables []struct {
				Name        string `json:"name"`
				Description string `json:"description"`
				IsRequired  *bool  `json:"isRequired"`
				IsSecret    *bool  `json:"isSecret"`
			} `json:"environmentVariables"`
		} `json:"packages"`
	}
	require.NoError(t, json.Unmarshal(data, &server))

	found := false
	for _, pkg := range server.Packages {
		if pkg.RegistryType != "npm" {
			continue
		}
		for _, v := range pkg.EnvironmentVariables {
			if v.Name != geminiKeyEnv {
				continue
			}
			found = true
			require.NotNil(t, v.IsRequired)
			require.NotNil(t, v.IsSecret)
			assert.False(t, *v.IsRequired)
			assert.True(t, *v.IsSecret)
			assert.Equal(t, "Optional: Gemini API key for making new covers (paid, about $0.07 to $0.16 a cover); not needed after running setup", v.Description)
		}
	}
	assert.True(t, found, "server.json lists %s for the npm package", geminiKeyEnv)
}
