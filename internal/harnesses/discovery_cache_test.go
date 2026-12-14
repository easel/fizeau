package harnesses

import (
	"testing"
	"time"

	"github.com/easel/fizeau/internal/modelcatalog"
)

func TestDiscoveryCacheSharedAcrossRunnerDefaultResolutions(t *testing.T) {
	loads := 0
	cache := NewModelDiscoveryCache(func(harnessName, source string) (ModelDiscoverySnapshot, error) {
		loads++
		if harnessName != "codex" {
			t.Fatalf("harnessName = %q, want codex", harnessName)
		}
		if source != EmbeddedDiscoverySource {
			t.Fatalf("source = %q, want %q", source, EmbeddedDiscoverySource)
		}
		return ModelDiscoverySnapshot{
			CapturedAt: time.Now().UTC(),
			Models:     []string{"gpt-5.5", "gpt-5.4"},
			Source:     source,
		}, nil
	})

	first := resolveRunnerModel(cache, "codex", modelcatalog.SurfaceCodex, "", "", "gpt-5.4")
	second := resolveRunnerModel(cache, "codex", modelcatalog.SurfaceCodex, "", "", "gpt-5.4")

	if first.ResolvedModel != "gpt-5.5" || second.ResolvedModel != "gpt-5.5" {
		t.Fatalf("resolved models: got %q and %q, want gpt-5.5", first.ResolvedModel, second.ResolvedModel)
	}
	if loads != 1 {
		t.Fatalf("snapshot loads = %d, want 1", loads)
	}
}

func TestResolveRunnerModelExplicitPinWins(t *testing.T) {
	cache := NewModelDiscoveryCache(func(harnessName, source string) (ModelDiscoverySnapshot, error) {
		return ModelDiscoverySnapshot{
			CapturedAt: time.Now().UTC(),
			Models:     []string{"gpt-5.5", "gpt-5.4"},
			Source:     source,
		}, nil
	})

	got := resolveRunnerModel(cache, "codex", modelcatalog.SurfaceCodex, "gpt-5.4", modelcatalog.ModelProvenanceExplicitUserPin, "gpt-5.4")
	if !got.ExplicitPin || got.ResolvedModel != "gpt-5.4" {
		t.Fatalf("resolution = %#v, want explicit gpt-5.4", got)
	}
}

func TestResolveRunnerModelWithCacheNeverPromotesToExplicitPin(t *testing.T) {
	cache := NewModelDiscoveryCache(func(harnessName, source string) (ModelDiscoverySnapshot, error) {
		return ModelDiscoverySnapshot{
			CapturedAt: time.Now().UTC(),
			Models:     []string{"grok-4.5", "grok-4.5-fast"},
			Source:     source,
		}, nil
	})

	legacy := ResolveRunnerModelWithCache(cache, "grok", modelcatalog.SurfaceGrok, "grok-4.5-fast", "grok-4.5")
	if legacy.Error == "" || legacy.ResolvedModel != "" || legacy.ExplicitPin {
		t.Fatalf("legacy wrapper unexpectedly allowed or promoted fast model: %#v", legacy)
	}

	emptyProv := ResolveRunnerModelWithProvenance(cache, "grok", modelcatalog.SurfaceGrok, "grok-4.5-fast", "", "grok-4.5")
	if emptyProv.Error == "" || emptyProv.ResolvedModel != "" || emptyProv.ExplicitPin {
		t.Fatalf("empty provenance unexpectedly allowed or promoted fast model: %#v", emptyProv)
	}

	explicit := ResolveRunnerModelWithProvenance(cache, "grok", modelcatalog.SurfaceGrok, "grok-4.5-fast", modelcatalog.ModelProvenanceExplicitUserPin, "grok-4.5")
	if explicit.Error != "" || !explicit.ExplicitPin || explicit.ResolvedModel != "grok-4.5-fast" {
		t.Fatalf("explicit pin = %#v, want resolved grok-4.5-fast without error", explicit)
	}
}
