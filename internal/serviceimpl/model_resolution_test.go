package serviceimpl

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/easel/fizeau/internal/modelcatalog"
	"github.com/easel/fizeau/internal/routing"
)

func TestResolveModelConstraintNormalizesAndReportsAmbiguity(t *testing.T) {
	t.Run("normalizes to the concrete model", func(t *testing.T) {
		inputs := modelResolutionInputs("Qwen-3.6-27b-MLX-8bit")
		for _, requested := range []string{"qwen36", "qwen/qwen3.6", "QWEN3.6"} {
			result, err := ResolveModelConstraint(ModelConstraintRequest{Model: requested}, inputs, nil)
			if err != nil {
				t.Fatalf("ResolveModelConstraint(%q): %v", requested, err)
			}
			if result.Model != "Qwen-3.6-27b-MLX-8bit" {
				t.Fatalf("ResolveModelConstraint(%q) model = %q, want concrete model", requested, result.Model)
			}
			if result.Candidates != nil {
				t.Fatalf("ResolveModelConstraint(%q) candidates = %v, want nil on success", requested, result.Candidates)
			}
		}
	})

	t.Run("reports ordered ambiguity and full evidence", func(t *testing.T) {
		inputs := modelResolutionInputs(
			"OtherModel",
			"Qwen3.6-35B-A3B-4bit",
			"Qwen3.6-35B-A3B-nvfp4",
		)
		result, err := ResolveModelConstraint(ModelConstraintRequest{Model: " qwen3.6 "}, inputs, nil)
		if err == nil {
			t.Fatal("ResolveModelConstraint returned nil error, want ambiguity")
		}
		var constraintErr *ModelConstraintError
		if !errors.As(err, &constraintErr) {
			t.Fatalf("error = %T %v, want *ModelConstraintError", err, err)
		}
		if constraintErr.Kind != ModelConstraintErrorAmbiguous {
			t.Fatalf("error kind = %q, want %q", constraintErr.Kind, ModelConstraintErrorAmbiguous)
		}
		if constraintErr.Model != "qwen3.6" {
			t.Fatalf("error model = %q, want trimmed request", constraintErr.Model)
		}
		wantMatches := []string{"Qwen3.6-35B-A3B-4bit", "Qwen3.6-35B-A3B-nvfp4"}
		if !slices.Equal(constraintErr.Candidates, wantMatches) {
			t.Fatalf("error candidates = %v, want matched candidates %v", constraintErr.Candidates, wantMatches)
		}
		wantEvidence := []string{"OtherModel", "Qwen3.6-35B-A3B-4bit", "Qwen3.6-35B-A3B-nvfp4"}
		if !slices.Equal(result.Candidates, wantEvidence) {
			t.Fatalf("result candidates = %v, want full evidence %v", result.Candidates, wantEvidence)
		}
	})
}

func TestResolveModelConstraintPreservesConcretePrecedenceAndPinScope(t *testing.T) {
	t.Run("concrete match wins before defaults", func(t *testing.T) {
		inputs := routing.Inputs{Harnesses: []routing.HarnessEntry{{
			Name:         "fiz",
			DefaultModel: "Qwen3.6-default",
			Providers: []routing.ProviderEntry{{
				Name:          "live",
				DefaultModel:  "Qwen3.6-provider-default",
				DiscoveredIDs: []string{"Qwen3.6-concrete"},
			}},
		}}}
		result, err := ResolveModelConstraint(ModelConstraintRequest{Model: "qwen3.6"}, inputs, nil)
		if err != nil {
			t.Fatalf("ResolveModelConstraint: %v", err)
		}
		if result.Model != "Qwen3.6-concrete" {
			t.Fatalf("model = %q, want concrete candidate", result.Model)
		}
	})

	t.Run("local alias and endpoint-qualified provider select one provider", func(t *testing.T) {
		inputs := routing.Inputs{Harnesses: []routing.HarnessEntry{
			{
				Name: "fiz",
				Providers: []routing.ProviderEntry{
					{Name: "first", DiscoveredIDs: []string{"Qwen3.6-first"}},
					{Name: "second", DiscoveredIDs: []string{"Qwen3.6-second"}},
				},
			},
			{Name: "claude", Providers: []routing.ProviderEntry{{Name: "second", DiscoveredIDs: []string{"Qwen3.6-wrong-harness"}}}},
		}}
		result, err := ResolveModelConstraint(ModelConstraintRequest{
			Harness:  "local",
			Provider: "second@blue",
			Model:    "qwen3.6",
		}, inputs, nil)
		if err != nil {
			t.Fatalf("ResolveModelConstraint: %v", err)
		}
		if result.Model != "Qwen3.6-second" {
			t.Fatalf("model = %q, want pinned provider model", result.Model)
		}
	})

	t.Run("provider pin excludes the harness default", func(t *testing.T) {
		inputs := routing.Inputs{Harnesses: []routing.HarnessEntry{{
			Name:         "fiz",
			DefaultModel: "Qwen3.6-harness-default",
			Providers: []routing.ProviderEntry{{
				Name:         "live",
				DefaultModel: "Qwen3.6-provider-default",
			}},
		}}}
		result, err := ResolveModelConstraint(ModelConstraintRequest{Provider: "live", Model: "qwen3.6"}, inputs, nil)
		if err != nil {
			t.Fatalf("ResolveModelConstraint: %v", err)
		}
		if result.Model != "Qwen3.6-provider-default" {
			t.Fatalf("model = %q, want provider default", result.Model)
		}
	})

	t.Run("exact duplicate candidates do not create ambiguity", func(t *testing.T) {
		inputs := routing.Inputs{Harnesses: []routing.HarnessEntry{{
			Name: "fiz",
			Providers: []routing.ProviderEntry{
				{Name: "first", DiscoveredIDs: []string{"Qwen3.6-shared"}},
				{Name: "second", DiscoveredIDs: []string{"Qwen3.6-shared"}},
			},
		}}}
		result, err := ResolveModelConstraint(ModelConstraintRequest{Model: "qwen3.6"}, inputs, nil)
		if err != nil {
			t.Fatalf("ResolveModelConstraint: %v", err)
		}
		if result.Model != "Qwen3.6-shared" {
			t.Fatalf("model = %q, want de-duplicated candidate", result.Model)
		}
	})
}

func TestResolveModelConstraintPrefersExactProviderQualifiedIdentity(t *testing.T) {
	inputs := modelResolutionInputs(
		"openai/gpt-5.6-sol",
		"openai/gpt-5.6-terra",
		"openai/gpt-5.6-terra-pro",
		"openai/gpt-5.6-luna",
	)

	for _, want := range []string{
		"openai/gpt-5.6-sol",
		"openai/gpt-5.6-terra",
		"openai/gpt-5.6-terra-pro",
		"openai/gpt-5.6-luna",
	} {
		t.Run(want, func(t *testing.T) {
			result, err := ResolveModelConstraint(ModelConstraintRequest{Model: want}, inputs, nil)
			if err != nil {
				t.Fatalf("ResolveModelConstraint(%q): %v", want, err)
			}
			if result.Model != want {
				t.Fatalf("model = %q, want exact provider-qualified ID %q", result.Model, want)
			}
		})
	}

	t.Run("bare alias remains deterministically ambiguous", func(t *testing.T) {
		_, err := ResolveModelConstraint(ModelConstraintRequest{Model: "gpt-5.6-terra"}, inputs, nil)
		var constraintErr *ModelConstraintError
		if !errors.As(err, &constraintErr) {
			t.Fatalf("error = %T %v, want *ModelConstraintError", err, err)
		}
		if constraintErr.Kind != ModelConstraintErrorAmbiguous {
			t.Fatalf("error kind = %q, want %q", constraintErr.Kind, ModelConstraintErrorAmbiguous)
		}
		wantCandidates := []string{"openai/gpt-5.6-terra", "openai/gpt-5.6-terra-pro"}
		if !slices.Equal(constraintErr.Candidates, wantCandidates) {
			t.Fatalf("candidates = %v, want %v", constraintErr.Candidates, wantCandidates)
		}
	})
}

func TestResolveModelConstraintProjectsSubscriptionTUIPickerEvidence(t *testing.T) {
	advertised := []string{
		"gpt-5.6-terra",
		"gpt-5.6-terra-pro",
		"gpt-5.6-sol",
		"gpt-5.6-luna",
	}
	inputs := routing.Inputs{Harnesses: []routing.HarnessEntry{{
		Name:              "codex",
		Surface:           "codex",
		IsSubscription:    true,
		SupportedModels:   append([]string(nil), advertised...),
		AutoRoutingModels: append([]string(nil), advertised...),
	}}}

	for _, want := range advertised {
		result, err := ResolveModelConstraint(ModelConstraintRequest{Harness: "codex", Model: want}, inputs, nil)
		if err != nil {
			t.Fatalf("ResolveModelConstraint(%q): %v", want, err)
		}
		if result.Model != want {
			t.Fatalf("ResolveModelConstraint(%q) = %q, want live picker identity", want, result.Model)
		}
	}

	// A provider pin asks for endpoint-specific evidence. The same live TUI
	// picker evidence must not be mislabeled as an endpoint advertisement.
	_, err := ResolveModelConstraint(ModelConstraintRequest{
		Harness:  "codex",
		Provider: "codex@missing-endpoint",
		Model:    "gpt-5.6-terra-pro",
	}, inputs, nil)
	var constraintErr *ModelConstraintError
	if !errors.As(err, &constraintErr) || constraintErr.Kind != ModelConstraintErrorNoMatch {
		t.Fatalf("provider-pinned resolution error = %T %v, want no endpoint evidence", err, err)
	}

	omitted := routing.Inputs{Harnesses: []routing.HarnessEntry{{
		Name:            "codex",
		Surface:         "codex",
		IsSubscription:  true,
		SupportedModels: []string{"gpt-5.6-terra", "gpt-5.6-sol", "gpt-5.6-luna"},
	}}}
	_, err = ResolveModelConstraint(ModelConstraintRequest{Harness: "codex", Model: "gpt-5.6-terra-pro"}, omitted, nil)
	if !errors.As(err, &constraintErr) || constraintErr.Kind != ModelConstraintErrorNoMatch {
		t.Fatalf("omitted picker model error = %T %v, want no-match", err, err)
	}
}

func TestResolveModelConstraintKeepsFastVariantsOutOfFuzzyResolution(t *testing.T) {
	t.Run("standard pin prefers the non-fast sibling", func(t *testing.T) {
		inputs := modelResolutionInputs("x-ai/grok-4.5", "x-ai/grok-4.5-fast")
		result, err := ResolveModelConstraint(ModelConstraintRequest{
			Model:      "grok-4.5",
			Provenance: modelcatalog.ModelProvenanceExplicitUserPin,
		}, inputs, nil)
		if err != nil {
			t.Fatalf("ResolveModelConstraint: %v", err)
		}
		if result.Model != "x-ai/grok-4.5" {
			t.Fatalf("model = %q, want the standard discovery id", result.Model)
		}
		if result.Provenance != modelcatalog.ModelProvenanceExplicitUserPin {
			t.Fatalf("provenance = %q, want explicit user pin", result.Provenance)
		}
	})

	t.Run("standard name does not substitute a fast-only discovery id", func(t *testing.T) {
		inputs := modelResolutionInputs("x-ai/grok-4.5-fast")
		result, err := ResolveModelConstraint(ModelConstraintRequest{Model: "grok-4.5"}, inputs, nil)
		var constraintErr *ModelConstraintError
		if !errors.As(err, &constraintErr) || constraintErr.Kind != ModelConstraintErrorNoMatch {
			t.Fatalf("error = %T %v, want no-match", err, err)
		}
		if result.Model != "" {
			t.Fatalf("model = %q, want no resolved model", result.Model)
		}
	})

	t.Run("exact fast pin keeps explicit provenance through a vendor prefix", func(t *testing.T) {
		inputs := modelResolutionInputs("x-ai/grok-4.5-fast")
		result, err := ResolveModelConstraint(ModelConstraintRequest{
			Model:      "grok-4.5-fast",
			Provenance: modelcatalog.ModelProvenanceExplicitUserPin,
		}, inputs, nil)
		if err != nil {
			t.Fatalf("ResolveModelConstraint: %v", err)
		}
		if result.Model != "x-ai/grok-4.5-fast" {
			t.Fatalf("model = %q, want the pinned fast id", result.Model)
		}
		if result.Provenance != modelcatalog.ModelProvenanceExplicitUserPin {
			t.Fatalf("provenance = %q, want explicit user pin", result.Provenance)
		}
	})
}

func TestResolveModelConstraintExcludesCatalogFastFlagFromFuzzyMatch(t *testing.T) {
	cat := loadFastFlagCatalog(t)
	inputs := modelResolutionInputs("prefix/acme-1", "acme-1-turbo")

	result, err := ResolveModelConstraint(ModelConstraintRequest{
		Model:      "acme-1",
		Provenance: modelcatalog.ModelProvenanceExplicitUserPin,
	}, inputs, cat)
	if err != nil {
		t.Fatalf("ResolveModelConstraint: %v", err)
	}
	if result.Model != "prefix/acme-1" {
		t.Fatalf("model = %q, want the standard discovery id", result.Model)
	}
	if result.Provenance != modelcatalog.ModelProvenanceExplicitUserPin {
		t.Fatalf("provenance = %q, want explicit user pin", result.Provenance)
	}

	onlyFast := modelResolutionInputs("acme-1-turbo")
	result, err = ResolveModelConstraint(ModelConstraintRequest{Model: "acme-1"}, onlyFast, cat)
	var constraintErr *ModelConstraintError
	if !errors.As(err, &constraintErr) || constraintErr.Kind != ModelConstraintErrorNoMatch {
		t.Fatalf("fast-only error = %T %v, want no-match", err, err)
	}
	if result.Model != "" {
		t.Fatalf("model = %q, want no resolved model", result.Model)
	}

	pinned, err := ResolveModelConstraint(ModelConstraintRequest{
		Model:      "acme-1-turbo",
		Provenance: modelcatalog.ModelProvenanceExplicitUserPin,
	}, modelResolutionInputs("prefix/acme-1-turbo"), cat)
	if err != nil {
		t.Fatalf("ResolveModelConstraint(exact fast flag): %v", err)
	}
	if pinned.Model != "prefix/acme-1-turbo" {
		t.Fatalf("model = %q, want the exact flagged id", pinned.Model)
	}
	if pinned.Provenance != modelcatalog.ModelProvenanceExplicitUserPin {
		t.Fatalf("provenance = %q, want explicit user pin", pinned.Provenance)
	}
}

func loadFastFlagCatalog(t *testing.T) *modelcatalog.Catalog {
	t.Helper()
	path := filepath.Join(t.TempDir(), "models.yaml")
	const manifest = `version: 5
generated_at: 2026-12-14T00:00:00Z
catalog_version: 2026-12-14.test
policies:
  default:
    min_power: 7
    max_power: 8
models:
  acme-1:
    family: test
    status: active
    power: 7
  acme-1-turbo:
    family: test
    status: deprecated
    exact_pin_only: true
    fast: true
    power: 0
`
	if err := os.WriteFile(path, []byte(manifest), 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	cat, err := modelcatalog.Load(modelcatalog.LoadOptions{ManifestPath: path, RequireExternal: true})
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	return cat
}

func modelResolutionInputs(models ...string) routing.Inputs {
	return routing.Inputs{Harnesses: []routing.HarnessEntry{{
		Name: "fiz",
		Providers: []routing.ProviderEntry{{
			Name:          "live",
			DiscoveredIDs: models,
		}},
	}}}
}
