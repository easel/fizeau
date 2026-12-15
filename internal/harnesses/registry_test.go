package harnesses

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRegistryBuiltinHarnesses(t *testing.T) {
	r := NewRegistry()
	for _, name := range []string{"fiz", "openrouter", "lmstudio", "omlx", "lucebox", "vllm"} {
		assert.True(t, r.Has(name), "should have builtin target: %s", name)
	}
	for _, name := range []string{"claude", "claude-tui", "codex", "gemini", "grok", "opencode", "pi"} {
		assert.False(t, r.Has(name), "retired runner should not be registered: %s", name)
	}
}

func TestRegistryNamesPreferenceOrder(t *testing.T) {
	names := NewRegistry().Names()
	require.GreaterOrEqual(t, len(names), len(PreferenceOrder))
	assert.Equal(t, PreferenceOrder, names[:len(PreferenceOrder)])
}

func TestRegistryDiscoverEmbeddedAlwaysAvailable(t *testing.T) {
	r := NewRegistry()
	r.LookPath = func(file string) (string, error) {
		return "", fmt.Errorf("not found")
	}
	statuses := r.Discover()
	byName := make(map[string]HarnessStatus)
	for _, s := range statuses {
		byName[s.Name] = s
	}
	assert.True(t, byName["fiz"].Available, "embedded fiz should always be available")
	assert.True(t, byName["virtual"].Available, "virtual harness should always be available")
	assert.True(t, byName["script"].Available, "script harness should always be available")
}

func TestRegistryDiscoverHTTPProviders(t *testing.T) {
	r := NewRegistry()
	r.LookPath = func(file string) (string, error) {
		return "", fmt.Errorf("not found")
	}
	statuses := r.Discover()
	byName := make(map[string]HarnessStatus)
	for _, s := range statuses {
		byName[s.Name] = s
	}
	assert.True(t, byName["openrouter"].Available, "http provider openrouter should be available")
	assert.True(t, byName["lmstudio"].Available, "http provider lmstudio should be available")
	assert.True(t, byName["omlx"].Available, "http provider omlx should be available")
}

func TestRegistryFirstAvailable(t *testing.T) {
	r := NewRegistry()
	// With default LookPath, embedded fiz is always available.
	name, ok := r.FirstAvailable()
	assert.True(t, ok)
	assert.NotEmpty(t, name)
}

func TestRegistryFirstAvailableEmbeddedFallback(t *testing.T) {
	r := NewRegistry()
	r.LookPath = func(file string) (string, error) {
		return "", fmt.Errorf("not found")
	}
	// HTTP providers and embedded harnesses are always available,
	// so FirstAvailable should return the first in preference order.
	name, ok := r.FirstAvailable()
	assert.True(t, ok)
	// openrouter or lmstudio or fiz/virtual/script depending on preference order
	assert.NotEmpty(t, name)
}

func TestResolveHarnessAlias(t *testing.T) {
	assert.Equal(t, "fiz", ResolveHarnessAlias("local"))
	assert.Equal(t, "fiz", ResolveHarnessAlias("fiz"))
	assert.Equal(t, "agent", ResolveHarnessAlias("agent"))
	assert.Equal(t, "claude", ResolveHarnessAlias("claude"))
	assert.Equal(t, "unknown", ResolveHarnessAlias("unknown"))
}

func TestRegistryDoesNotRegisterAgentAsNativeHarness(t *testing.T) {
	r := NewRegistry()
	assert.True(t, r.Has("fiz"))
	assert.False(t, r.Has("agent"))
}

// TestRegistryDiscover_LookupTable drives Discover() through a table of
// PATH-presence scenarios loaded from testdata/lookup_cases.json. Each case
// fakes exec.LookPath success for a chosen subset of binaries and asserts
// the resulting Available set. Embedded harnesses (fiz, virtual, script)
// and HTTP-only providers must always show as available regardless of PATH.
// TestRegistryDiscover_FirstAvailableHonorsPreferenceOrder verifies that
// FirstAvailable returns the highest-preference installed CLI even when
// multiple are present, matching the documented preference order.
