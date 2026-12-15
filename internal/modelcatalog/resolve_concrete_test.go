package modelcatalog

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveConcreteModel_RejectsNonExplicitFastByNameAndCatalogFlag(t *testing.T) {
	cat, err := Load(LoadOptions{
		ManifestPath: writeFixtureManifest(t, `
version: 5
generated_at: 2026-12-14T00:00:00Z
catalog_version: 2026-12-14.test
policies:
  default:
    min_power: 7
    max_power: 8
models:
  flagged-variant:
    family: test
    status: deprecated
    exact_pin_only: true
    fast: true
`),
		RequireExternal: true,
	})
	require.NoError(t, err)

	for _, prov := range []ModelProvenance{
		ModelProvenanceConfigDefault,
		ModelProvenanceRouted,
		ModelProvenanceFuzzy,
		ModelProvenanceAlias,
		"",
	} {
		_, err := ResolveConcreteModel(ConcreteModelRequest{
			CandidateModel:      "grok-4.5-fast",
			CandidateProvenance: prov,
			Catalog:             cat,
		})
		var rejected *FastModelRejectedError
		require.ErrorAs(t, err, &rejected, "provenance=%q must be refused", prov)
		assert.Contains(t, err.Error(), "grok-4.5-fast")
		assert.Contains(t, err.Error(), "explicit exact model pin")

		_, err = ResolveConcreteModel(ConcreteModelRequest{
			CandidateModel:      "flagged-variant",
			CandidateProvenance: prov,
			Catalog:             cat,
		})
		require.ErrorAs(t, err, &rejected, "catalog fast flag provenance=%q must be refused", prov)
		assert.Contains(t, err.Error(), "flagged-variant")
	}
}

func TestResolveConcreteModel_RejectsMismatchedOrMissingRequestedPinEvenIfExplicitProvenance(t *testing.T) {
	_, err := ResolveConcreteModel(ConcreteModelRequest{
		CandidateModel:      "grok-4.5-fast",
		CandidateProvenance: ModelProvenanceExplicitUserPin,
		RequestedModel:      "grok-4.5",
		RequestedProvenance: ModelProvenanceExplicitUserPin,
	})
	var rejected *FastModelRejectedError
	require.True(t, errors.As(err, &rejected))

	// A Fast candidate claiming explicit_user_pin without a requested identity
	// must also be rejected rather than sneaking past exact-pin validation.
	_, err = ResolveConcreteModel(ConcreteModelRequest{
		CandidateModel:      "grok-4.5-fast",
		CandidateProvenance: ModelProvenanceExplicitUserPin,
	})
	require.True(t, errors.As(err, &rejected))

	// Non-explicit RequestedProvenance must also reject even if CandidateProvenance claims explicit.
	_, err = ResolveConcreteModel(ConcreteModelRequest{
		CandidateModel:      "grok-4.5-fast",
		CandidateProvenance: ModelProvenanceExplicitUserPin,
		RequestedModel:      "grok-4.5-fast",
		RequestedProvenance: ModelProvenanceConfigDefault,
	})
	require.True(t, errors.As(err, &rejected))
}

func TestResolveConcreteModel_AllowsExplicitExactPinWithWarning(t *testing.T) {
	var buf bytes.Buffer
	orig := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(orig) })

	res, err := ResolveConcreteModel(ConcreteModelRequest{
		CandidateModel:      "x-ai/grok-4.5-fast",
		CandidateProvenance: ModelProvenanceExplicitUserPin,
		RequestedModel:      "grok-4.5-fast",
		RequestedProvenance: ModelProvenanceExplicitUserPin,
	})
	require.NoError(t, err)
	assert.Equal(t, "x-ai/grok-4.5-fast", res.Model)
	assert.Equal(t, ModelProvenanceExplicitUserPin, res.Provenance)
	assert.True(t, strings.Contains(buf.String(), "level=WARN") && strings.Contains(buf.String(), "grok-4.5-fast"),
		"expected warning log, got %q", buf.String())

	// Same vendor namespace matches; different vendor namespace is rejected.
	res, err = ResolveConcreteModel(ConcreteModelRequest{
		CandidateModel:      "x-ai/grok-4.5-fast",
		CandidateProvenance: ModelProvenanceExplicitUserPin,
		RequestedModel:      "x-ai/grok-4.5-fast",
		RequestedProvenance: ModelProvenanceExplicitUserPin,
	})
	require.NoError(t, err)
	assert.Equal(t, "x-ai/grok-4.5-fast", res.Model)

	_, err = ResolveConcreteModel(ConcreteModelRequest{
		CandidateModel:      "x-ai/grok-4.5-fast",
		CandidateProvenance: ModelProvenanceExplicitUserPin,
		RequestedModel:      "openrouter/grok-4.5-fast",
		RequestedProvenance: ModelProvenanceExplicitUserPin,
	})
	var rejected *FastModelRejectedError
	require.True(t, errors.As(err, &rejected), "differently qualified vendor namespaces must not match")

	_, err = ResolveConcreteModel(ConcreteModelRequest{
		CandidateModel:      "grok-4.5-fast",
		CandidateProvenance: ModelProvenanceExplicitUserPin,
		RequestedModel:      "x-ai/grok-4.5-fast",
		RequestedProvenance: ModelProvenanceExplicitUserPin,
	})
	require.True(t, errors.As(err, &rejected), "qualified pin must not match unqualified candidate")
}
