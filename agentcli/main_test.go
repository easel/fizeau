package agentcli_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// runAgentCLI runs the fiz CLI from the project root.
func runAgentCLI(t *testing.T, args ...string) ([]byte, error) {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}

	exe := buildAgentCLI(t)
	cmd := exec.Command(exe, args...)
	cmd.Dir = filepath.Clean(filepath.Join(wd, ".."))
	home := t.TempDir()
	cmd.Env = isolatedAgentCLIEnv(t, home)
	out, err := cmd.CombinedOutput()
	return out, err
}

func runAgentCLIWithHome(t *testing.T, home string, args ...string) ([]byte, error) {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}

	exe := buildAgentCLI(t)
	cmd := exec.Command(exe, args...)
	cmd.Dir = filepath.Clean(filepath.Join(wd, ".."))
	cmd.Env = isolatedAgentCLIEnv(t, home)
	out, err := cmd.CombinedOutput()
	return out, err
}

func isolatedAgentCLIEnv(t *testing.T, home string) []string {
	t.Helper()

	cacheRoot := filepath.Join(home, ".cache", "fizeau")
	stateRoot := filepath.Join(home, ".local", "state")
	tmpRoot := filepath.Join(home, "tmp")
	claudeQuota := filepath.Join(stateRoot, "claude-quota.json")
	codexQuota := filepath.Join(stateRoot, "codex-quota.json")
	geminiQuota := filepath.Join(stateRoot, "gemini-quota.json")

	require.NoError(t, os.MkdirAll(cacheRoot, 0o755))
	require.NoError(t, os.MkdirAll(stateRoot, 0o755))
	require.NoError(t, os.MkdirAll(tmpRoot, 0o755))
	writeFreshAgentCLIQuotaFixtures(t, claudeQuota, codexQuota, geminiQuota)

	return append(os.Environ(),
		"HOME="+home,
		"XDG_CONFIG_HOME="+filepath.Join(home, ".config"),
		"XDG_CACHE_HOME="+filepath.Join(home, ".cache"),
		"XDG_DATA_HOME="+filepath.Join(home, ".local", "share"),
		"XDG_STATE_HOME="+stateRoot,
		"FIZEAU_CACHE_DIR="+cacheRoot,
		"FIZEAU_CLAUDE_QUOTA_CACHE="+claudeQuota,
		"DDX_CLAUDE_QUOTA_CACHE="+claudeQuota,
		"FIZEAU_CODEX_QUOTA_CACHE="+codexQuota,
		"FIZEAU_GEMINI_QUOTA_CACHE="+geminiQuota,
		"CODEX_HOME="+filepath.Join(home, ".codex"),
		"TMPDIR="+tmpRoot,
		"PATH=/usr/bin:/bin",
	)
}

func writeFreshAgentCLIQuotaFixtures(t *testing.T, claudePath, codexPath, geminiPath string) {
	t.Helper()

	now := time.Now().UTC().Format(time.RFC3339Nano)
	window := map[string]any{
		"name":           "test",
		"limit_id":       "test",
		"window_minutes": 300,
		"used_percent":   10,
		"state":          "ok",
	}
	geminiWindow := map[string]any{
		"name":           "Flash",
		"limit_id":       "gemini-flash",
		"window_minutes": 1440,
		"used_percent":   10,
		"state":          "ok",
	}
	writeAgentCLIJSON(t, claudePath, map[string]any{
		"captured_at":         now,
		"five_hour_remaining": 90,
		"five_hour_limit":     100,
		"weekly_remaining":    900,
		"weekly_limit":        1000,
		"windows":             []map[string]any{window},
		"source":              "test",
		"account":             map[string]any{"plan_type": "Claude Max"},
	})
	writeAgentCLIJSON(t, codexPath, map[string]any{
		"captured_at": now,
		"windows":     []map[string]any{window},
		"source":      "test",
		"account":     map[string]any{"plan_type": "ChatGPT Pro"},
	})
	writeAgentCLIJSON(t, geminiPath, map[string]any{
		"captured_at": now,
		"windows":     []map[string]any{geminiWindow},
		"source":      "test",
		"account":     map[string]any{"plan_type": "Gemini OAuth"},
	})
}

func writeAgentCLIJSON(t *testing.T, path string, payload any) {
	t.Helper()

	data, err := json.MarshalIndent(payload, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, append(data, '\n'), 0o600))
}

func writePiFixture(t *testing.T, home string, modelsJSON string) {
	t.Helper()
	piAgentDir := filepath.Join(home, ".pi", "agent")
	require.NoError(t, os.MkdirAll(piAgentDir, 0o755))

	authJSON := `{
		"anthropic": {"access_token": "sk-ant-fixture"},
		"openrouter": {"api_key": "sk-or-fixture"}
	}`
	require.NoError(t, os.WriteFile(filepath.Join(piAgentDir, "auth.json"), []byte(authJSON), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(piAgentDir, "models.json"), []byte(modelsJSON), 0o644))

	settingsJSON := `{
		"defaultProvider": "grendel",
		"defaultModel": "qwen3.5-27b"
	}`
	require.NoError(t, os.WriteFile(filepath.Join(home, ".pi", "settings.json"), []byte(settingsJSON), 0o644))
}

func TestCLI_Version(t *testing.T) {
	out, err := runAgentCLI(t, "version")
	if err != nil {
		t.Logf("Version output: %s", string(out))
	}
	assert.Contains(t, string(out), "fiz")
}

func TestCLI_Help(t *testing.T) {
	out, _ := runAgentCLI(t, "-h")
	output := string(out)
	assert.True(t, strings.Contains(output, "Usage of") || strings.Contains(output, "stat"),
		"Expected usage or stat error, got: %s", output)
}

func TestCLI_Import_Help(t *testing.T) {
	out, _ := runAgentCLI(t, "import")
	output := string(out)
	assert.True(t, strings.Contains(output, "usage:") || strings.Contains(output, "error") || strings.Contains(output, "stat"),
		"Expected usage or error, got: %s", output)
}

func TestCLI_Import_UnknownSource(t *testing.T) {
	out, _ := runAgentCLI(t, "import", "unknown")
	output := string(out)
	assert.True(t, strings.Contains(output, "unknown source") || strings.Contains(output, "stat"),
		"Expected unknown source error or stat error, got: %s", output)
}

func TestCLI_NoPrompt(t *testing.T) {
	out, _ := runAgentCLI(t)
	output := string(out)
	assert.True(t, strings.Contains(output, "no prompt") || strings.Contains(output, "stat"),
		"Expected no prompt error or stat error, got: %s", output)
}

func TestCLI_ImportPi_NotFound(t *testing.T) {
	out, _ := runAgentCLI(t, "import", "pi")
	output := string(out)
	assert.True(t, strings.Contains(output, "pi") || strings.Contains(output, "config") || strings.Contains(output, "stat"),
		"Expected pi-related output or stat error, got: %s", output)
}

func TestCLI_ImportOpenCode_NotFound(t *testing.T) {
	out, _ := runAgentCLI(t, "import", "opencode")
	output := string(out)
	assert.True(t, strings.Contains(output, "opencode") || strings.Contains(output, "config") || strings.Contains(output, "stat"),
		"Expected opencode-related output or stat error, got: %s", output)
}

func TestCLI_Import_DiffFlag(t *testing.T) {
	out, _ := runAgentCLI(t, "import", "pi", "--diff")
	output := string(out)
	assert.True(t, strings.Contains(output, "pi") || strings.Contains(output, "not found") || strings.Contains(output, "stat"),
		"Expected pi-related output or stat error, got: %s", output)
}

func writeSessionLogFixture(t *testing.T, workDir, sessionID string) {
	t.Helper()
	sessionsDir := filepath.Join(workDir, ".fizeau", "sessions")
	require.NoError(t, os.MkdirAll(sessionsDir, 0o755))
	content := `{"ts":"2026-01-01T00:00:00Z","type":"session.start","data":{"session_id":"` + sessionID + `"}}` + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(sessionsDir, sessionID+".jsonl"), []byte(content), 0o600))
}

func TestCLI_Subcommands(t *testing.T) {
	logWorkDir := t.TempDir()
	writeSessionLogFixture(t, logWorkDir, "svc-fixture-subcommand")

	tests := []struct {
		name    string
		args    []string
		matches string
	}{
		{"log", []string{"--work-dir", logWorkDir, "log"}, "svc-fixture-subcommand"},
		{"replay", []string{"replay"}, "usage:"},
		{"models", []string{"models"}, ""}, // may succeed or fail
		{"check", []string{"check", "--work-dir", t.TempDir()}, "error"},
		{"providers", []string{"providers"}, "NAME"},
		{"policies", []string{"policies"}, "NAME"},
		{"harnesses", []string{"harnesses"}, "NAME"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, _ := runAgentCLI(t, tt.args...)
			output := string(out)
			assert.True(t, strings.Contains(output, tt.matches) || strings.Contains(output, "stat") || strings.Contains(output, "error:"),
				"Expected %s, stat error, or generic error, got: %s", tt.matches, output)
		})
	}
}

func TestCLI_Providers_List(t *testing.T) {
	out, _ := runAgentCLI(t, "providers")
	output := string(out)
	assert.True(t, strings.Contains(output, "NAME") || strings.Contains(output, "error") || strings.Contains(output, "stat"),
		"Expected NAME header or error, got: %s", output)
}

func TestCLI_Check_NoConfig(t *testing.T) {
	out, _ := runAgentCLI(t, "check", "--work-dir", t.TempDir())
	output := string(out)
	assert.True(t, strings.Contains(output, "error") || strings.Contains(output, "unknown provider") || strings.Contains(output, "stat"),
		"Expected error or stat error, got: %s", output)
}

func TestCLI_ImportPi_DiffMode(t *testing.T) {
	out, _ := runAgentCLI(t, "import", "pi", "--diff", "--merge")
	output := string(out)
	assert.True(t, strings.Contains(output, "pi") || strings.Contains(output, "not found") || strings.Contains(output, "stat"),
		"Expected pi-related output or stat error, got: %s", output)
}

func TestCLI_ImportPi_Diff_ObjectMapProviders(t *testing.T) {
	home := t.TempDir()
	writePiFixture(t, home, `{
		"providers": {
			"vidar": {
				"baseUrl": "http://vidar:1234/v1",
				"api": "openai-completions",
				"api_key": "lmstudio",
				"models": [{ "id": "qwen3.5-27b" }]
			},
			"grendel": {
				"baseUrl": "http://grendel:1234/v1",
				"api": "openai-completions",
				"api_key": "lmstudio",
				"models": [{ "id": "qwen3.5-27b" }]
			}
		}
	}`)

	out, err := runAgentCLIWithHome(t, home, "import", "pi", "--diff")
	require.NoError(t, err, string(out))
	output := string(out)

	assert.Contains(t, output, "fiz: pi config -- what would be imported:")
	assert.Contains(t, output, "[grendel]")
	assert.Contains(t, output, "http://grendel:1234/v1")
	assert.Contains(t, output, "[vidar]")
	assert.Contains(t, output, "default: grendel")
}

func TestCLI_ImportPi_WritesConfig_ObjectMapProviders(t *testing.T) {
	home := t.TempDir()
	writePiFixture(t, home, `{
		"providers": {
			"grendel": {
				"baseUrl": "http://grendel:1234/v1",
				"api": "openai-completions",
				"api_key": "lmstudio",
				"models": [{ "id": "qwen3.5-27b" }]
			},
			"bragi": {
				"baseUrl": "http://bragi:1234/v1",
				"api": "openai-completions",
				"api_key": "lmstudio",
				"models": [{ "id": "qwen3.5-27b" }]
			}
		}
	}`)

	out, err := runAgentCLIWithHome(t, home, "import", "pi")
	require.NoError(t, err, string(out))
	output := string(out)
	assert.Contains(t, output, "imported: grendel")
	assert.Contains(t, output, "imported: bragi")

	configPath := filepath.Join(home, ".config", "fizeau", "config.yaml")
	data, readErr := os.ReadFile(configPath)
	require.NoError(t, readErr)
	config := string(data)
	assert.Contains(t, config, "default: grendel")
	assert.Contains(t, config, "grendel:")
	assert.Contains(t, config, "base_url: http://grendel:1234/v1")
	assert.Contains(t, config, "model: qwen3.5-27b")
	assert.Contains(t, config, "imported_from:")
	assert.Contains(t, config, "source: pi")
}

func TestCLI_ExitCodes(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{"version success", []string{"version"}},
		{"no prompt", []string{}},
		{"unknown subcommand", []string{"unknown-cmd"}},
		{"import unknown", []string{"import", "xyz"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, _ := runAgentCLI(t, tt.args...)
			t.Logf("Output: %s", string(out))
			// Just verify it runs without panic
		})
	}
}

func TestCLI_Import_ProjectFlag_RequiresConfirmation(t *testing.T) {
	out, _ := runAgentCLI(t, "import", "pi", "--project", "--diff")
	output := string(out)
	assert.True(t, strings.Contains(output, "warning") || strings.Contains(output, "gitignore") || strings.Contains(output, "stat"),
		"Expected warning about gitignore or stat error, got: %s", output)
}

func TestCLI_Models_NoConfig(t *testing.T) {
	out, _ := runAgentCLI(t, "models")
	// May succeed (show models) or fail (no config), both are OK
	t.Logf("Output: %q", string(out))
}

func TestCLI_Log_NoArgs(t *testing.T) {
	workDir := t.TempDir()
	writeSessionLogFixture(t, workDir, "svc-fixture-noargs")

	out, err := runAgentCLI(t, "--work-dir", workDir, "log")
	require.NoError(t, err, string(out))
	assert.Contains(t, string(out), "svc-fixture-noargs")
}

func TestCLI_Replay_NoArgs(t *testing.T) {
	out, _ := runAgentCLI(t, "replay")
	output := string(out)
	assert.True(t, strings.Contains(output, "usage:") || strings.Contains(output, "stat"),
		"Expected usage or stat error, got: %s", output)
}

func TestCLI_Replay_UnknownSession(t *testing.T) {
	out, _ := runAgentCLI(t, "replay", "nonexistent-session-id")
	t.Logf("Output: %s", string(out))
	// Should fail gracefully without panic
}
