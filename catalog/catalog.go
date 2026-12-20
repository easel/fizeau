// Package catalog loads model metadata, resolves model identities, and estimates token costs.
package catalog

import (
	"github.com/easel/fizeau/internal/modelcatalog"
	"github.com/easel/fizeau/internal/tokenpricing"
)

type Catalog = modelcatalog.Catalog
type LoadOptions = modelcatalog.LoadOptions
type Surface = modelcatalog.Surface
type ResolveOptions = modelcatalog.ResolveOptions
type ResolvedTarget = modelcatalog.ResolvedTarget
type Policy = modelcatalog.Policy
type Provider = modelcatalog.Provider
type BillingModel = modelcatalog.BillingModel
type Metadata = modelcatalog.Metadata
type ModelEntry = modelcatalog.ModelEntry
type ModelProvenance = modelcatalog.ModelProvenance
type ConcreteModelRequest = modelcatalog.ConcreteModelRequest
type ConcreteModelResult = modelcatalog.ConcreteModelResult
type FastModelRejectedError = modelcatalog.FastModelRejectedError
type CalibrationRecord = modelcatalog.CalibrationRecord
type CalibrationTelemetry = modelcatalog.CalibrationTelemetry
type PricingTable = tokenpricing.PricingTable
type ModelPricing = tokenpricing.ModelPricing

const (
	SurfaceAgentOpenAI             = modelcatalog.SurfaceAgentOpenAI
	SurfaceAgentAnthropic          = modelcatalog.SurfaceAgentAnthropic
	SurfaceEmbeddedOpenAI          = modelcatalog.SurfaceEmbeddedOpenAI
	ModelProvenanceExplicitUserPin = modelcatalog.ModelProvenanceExplicitUserPin
	ModelProvenanceConfigDefault   = modelcatalog.ModelProvenanceConfigDefault
	ModelProvenanceRouted          = modelcatalog.ModelProvenanceRouted
	ModelProvenanceFuzzy           = modelcatalog.ModelProvenanceFuzzy
	ModelProvenanceAlias           = modelcatalog.ModelProvenanceAlias
)

// Default loads the embedded catalog.
func Default() (*Catalog, error) { return modelcatalog.Default() }

// EmbeddedManifest returns the embedded models.yaml bytes.
// Callers must not modify the returned slice.
func EmbeddedManifest() []byte { return modelcatalog.EmbeddedManifest() }

// Load loads a catalog according to opts.
func Load(opts LoadOptions) (*Catalog, error) { return modelcatalog.Load(opts) }

// ResolveConcreteModel validates the concrete identity and its provenance.
func ResolveConcreteModel(req ConcreteModelRequest) (ConcreteModelResult, error) {
	return modelcatalog.ResolveConcreteModel(req)
}

// Pricing projects catalog pricing into a table keyed by model ID.
func Pricing(c *Catalog) PricingTable {
	table := make(PricingTable)
	for id, price := range c.PricingFor() {
		table[id] = ModelPricing(price)
	}
	return table
}
