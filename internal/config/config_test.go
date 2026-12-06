package config

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func skipOnWindows(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX paths and permission bits do not apply on Windows")
	}
}

func TestPath_UsesXDGConfigHome(t *testing.T) {
	skipOnWindows(t)
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)

	p, err := Path()

	require.NoError(t, err)
	assert.Equal(t, filepath.Join(xdg, "audiobookshelf-mcp", "config.json"), p)
}

func TestPath_DefaultsToHomeDotConfig(t *testing.T) {
	skipOnWindows(t)
	t.Setenv("XDG_CONFIG_HOME", "")
	home := t.TempDir()
	t.Setenv("HOME", home)

	p, err := Path()

	require.NoError(t, err)
	assert.Equal(t, filepath.Join(home, ".config", "audiobookshelf-mcp", "config.json"), p)
}

func TestSaveLoad_RoundTripWithPrivatePermissions(t *testing.T) {
	skipOnWindows(t)
	dir := filepath.Join(t.TempDir(), "sub")
	path := filepath.Join(dir, "config.json")
	in := Config{URL: "https://abs.example", Token: "tok", Toolsets: []string{"all"}}

	require.NoError(t, Save(path, in))

	got, err := Load(path)
	require.NoError(t, err)
	assert.Equal(t, in, got)

	fi, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, fs.FileMode(0o600), fi.Mode().Perm())
	di, err := os.Stat(dir)
	require.NoError(t, err)
	assert.Equal(t, fs.FileMode(0o700), di.Mode().Perm())
}

func TestSave_TightensExistingFilePermissions(t *testing.T) {
	skipOnWindows(t)
	path := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(path, []byte("{}"), 0o600))
	require.NoError(t, os.Chmod(path, 0o644)) //nolint:gosec // G302: deliberately loose mode, to prove Save tightens it

	require.NoError(t, Save(path, Config{URL: "u", Token: "t"}))

	fi, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, fs.FileMode(0o600), fi.Mode().Perm())
}

func TestSave_LeavesNoTempFilesBehind(t *testing.T) {
	dir := t.TempDir()

	require.NoError(t, Save(filepath.Join(dir, "config.json"), Config{URL: "u", Token: "t"}))

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "config.json", entries[0].Name())
}

func TestSave_WritesIndentedJSONWithTrailingNewline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")

	require.NoError(t, Save(path, Config{URL: "u", Token: "t"}))

	raw, err := os.ReadFile(path) //nolint:gosec // G304: path is under t.TempDir()
	require.NoError(t, err)
	want := `{
  "url": "u",
  "token": "t"
}
`
	assert.Equal(t, want, string(raw))
}

func TestLoad_MissingFile(t *testing.T) {
	got, err := Load(filepath.Join(t.TempDir(), "nope.json"))

	require.NoError(t, err)
	assert.Equal(t, Config{}, got)
}

func TestLoad_InvalidJSONNamesThePath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(path, []byte("{"), 0o600))

	_, err := Load(path)

	require.Error(t, err)
	assert.Contains(t, err.Error(), path)
}

func TestWithEnv(t *testing.T) {
	file := Config{URL: "https://file", Token: "file-tok", Toolsets: []string{"all"}}
	env := map[string]string{"AUDIOBOOKSHELF_TOKEN": "env-tok", "AUDIOBOOKSHELF_TOOLSETS": " chapters, metadata ,"}

	got := file.WithEnv(func(k string) string { return env[k] })

	assert.Equal(t, Config{URL: "https://file", Token: "env-tok", Toolsets: []string{"chapters", "metadata"}}, got)
}

func TestWithEnv_URLOverridesFile(t *testing.T) {
	file := Config{URL: "https://file", Token: "file-tok"}
	env := map[string]string{"AUDIOBOOKSHELF_URL": "https://env"}

	got := file.WithEnv(func(k string) string { return env[k] })

	assert.Equal(t, Config{URL: "https://env", Token: "file-tok"}, got)
}

func TestWithEnv_EmptyEnvKeepsFileValues(t *testing.T) {
	file := Config{URL: "https://file", Token: "file-tok", Toolsets: []string{"all"}}

	got := file.WithEnv(func(string) string { return "" })

	assert.Equal(t, file, got)
}

// A host that ignores a user_config default passes the placeholder itself.
// It must not become a token, a URL, a toolset or a paid key.
func TestWithEnv_UnexpandedPlaceholdersCountAsUnset(t *testing.T) {
	file := Config{URL: "https://file", Token: "file-tok", Toolsets: []string{"all"}, GeminiKey: "from-file"}
	env := map[string]string{ //nolint:gosec // G101: MCPB placeholder strings, not credentials
		"AUDIOBOOKSHELF_URL":                "${user_config.audiobookshelf_url}",
		"AUDIOBOOKSHELF_TOKEN":              "${user_config.audiobookshelf_token}",
		"AUDIOBOOKSHELF_TOOLSETS":           " ${user_config.audiobookshelf_toolsets}\n",
		"AUDIOBOOKSHELF_MCP_GEMINI_API_KEY": "${user_config.gemini_api_key}",
	}

	assert.Equal(t, file, file.WithEnv(func(k string) string { return env[k] }))
	assert.Equal(t, Config{}, Config{}.WithEnv(func(k string) string { return env[k] }))
}

// Only a whole placeholder is unset: a value that merely contains one, or
// starts like one, is the user's.
func TestWithEnv_KeepsValuesThatOnlyLookLikePlaceholders(t *testing.T) {
	env := map[string]string{ //nolint:gosec // G101: MCPB placeholder strings, not credentials
		"AUDIOBOOKSHELF_URL":   "https://x/${user_config.audiobookshelf_url}",
		"AUDIOBOOKSHELF_TOKEN": "${user_config.audiobookshelf_token",
	}

	got := Config{}.WithEnv(func(k string) string { return env[k] })

	assert.Equal(t, "https://x/${user_config.audiobookshelf_url}", got.URL)
	assert.Equal(t, "${user_config.audiobookshelf_token", got.Token)
}

func TestWithEnv_TrimsSpaceAroundValues(t *testing.T) {
	env := map[string]string{
		"AUDIOBOOKSHELF_URL":                " https://env\n",
		"AUDIOBOOKSHELF_TOKEN":              "env-tok\n",
		"AUDIOBOOKSHELF_MCP_GEMINI_API_KEY": " \t ",
	}

	got := Config{GeminiKey: "from-file"}.WithEnv(func(k string) string { return env[k] })

	assert.Equal(t, Config{URL: "https://env", Token: "env-tok", GeminiKey: "from-file"}, got)
}

func TestWithEnv_GeminiKey(t *testing.T) {
	t.Run("the server's own variable sets it", func(t *testing.T) {
		env := map[string]string{"AUDIOBOOKSHELF_MCP_GEMINI_API_KEY": "x"}

		got := Config{}.WithEnv(func(k string) string { return env[k] })

		assert.Equal(t, "x", got.GeminiKey)
	})
	t.Run("it replaces the saved key", func(t *testing.T) {
		env := map[string]string{"AUDIOBOOKSHELF_MCP_GEMINI_API_KEY": "from-env"}

		got := Config{GeminiKey: "from-file"}.WithEnv(func(k string) string { return env[k] })

		assert.Equal(t, "from-env", got.GeminiKey)
	})
	t.Run("an empty variable keeps the saved key", func(t *testing.T) {
		got := Config{GeminiKey: "from-file"}.WithEnv(func(string) string { return "" })

		assert.Equal(t, "from-file", got.GeminiKey)
	})
	t.Run("GEMINI_API_KEY is never read", func(t *testing.T) {
		env := map[string]string{"GEMINI_API_KEY": "y"}

		got := Config{}.WithEnv(func(k string) string { return env[k] })

		assert.Empty(t, got.GeminiKey)
		// Nor does it replace a key that is saved.
		got = Config{GeminiKey: "from-file"}.WithEnv(func(k string) string { return env[k] })
		assert.Equal(t, "from-file", got.GeminiKey)
	})
}

func TestSaveLoad_GeminiKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	in := Config{URL: "u", Token: "t", GeminiKey: "gem"}

	require.NoError(t, Save(path, in))

	got, err := Load(path)
	require.NoError(t, err)
	assert.Equal(t, in, got)
	raw, err := os.ReadFile(path) //nolint:gosec // G304: path is under t.TempDir()
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"geminiApiKey": "gem"`)
}

func TestWithEnv_OnlyEmptyToolsetEntriesMeansDefaults(t *testing.T) {
	file := Config{Toolsets: []string{"all"}}
	env := map[string]string{"AUDIOBOOKSHELF_TOOLSETS": " , ,"}

	got := file.WithEnv(func(k string) string { return env[k] })

	assert.Empty(t, got.Toolsets)
}

func TestSplitList(t *testing.T) {
	tests := []struct {
		in   string
		want []string
	}{
		{"", nil},
		{" , ,", nil},
		{"all", []string{"all"}},
		{" chapters , ,metadata,", []string{"chapters", "metadata"}},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			assert.Equal(t, tt.want, SplitList(tt.in))
		})
	}
}
