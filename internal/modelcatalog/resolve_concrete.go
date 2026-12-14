package modelcatalog

import (
	"fmt"
	"log/slog"
	"strings"
)

// ModelProvenance records how a model name was chosen so the final concrete
// model resolution choke point can distinguish an explicit user exact pin from
// config defaults, routing, fuzzy matching, or alias expansion.
type ModelProvenance string

const (
	ModelProvenanceExplicitUserPin ModelProvenance = "explicit_user_pin"
	ModelProvenanceConfigDefault   ModelProvenance = "config_default"
	ModelProvenanceRouted          ModelProvenance = "routed"
	ModelProvenanceFuzzy           ModelProvenance = "fuzzy"
	ModelProvenanceAlias           ModelProvenance = "alias"
)

// NormalizeRequestedProvenance returns prov when set, or ModelProvenanceExplicitUserPin
// when a caller directly supplied a non-empty model string without setting
// provenance (e.g. a Go library caller passing ServiceExecuteRequest.Model).
func NormalizeRequestedProvenance(model string, prov ModelProvenance) ModelProvenance {
	if prov != "" {
		return prov
	}
	if strings.TrimSpace(model) != "" {
		return ModelProvenanceExplicitUserPin
	}
	return ""
}

// FastModelRejectedError indicates that a resolved concrete model is a Fast
// variant that was not explicitly pinned by the user.
type FastModelRejectedError struct {
	Model      string
	Provenance ModelProvenance
}

func (e *FastModelRejectedError) Error() string {
	return fmt.Sprintf(
		"refusing fast variant model %q (provenance=%s): fast variants are never auto-selected; pass an explicit exact model pin to use it",
		e.Model, e.Provenance,
	)
}

// ConcreteModelRequest supplies all candidate, fallback, and provenance inputs
// to ResolveConcreteModel right before an execution request is constructed.
type ConcreteModelRequest struct {
	CandidateModel      string
	CandidateProvenance ModelProvenance

	FallbackModel      string
	FallbackProvenance ModelProvenance

	RequestedModel      string
	RequestedProvenance ModelProvenance

	Catalog *Catalog
}

// ConcreteModelResult carries the final concrete model name and its effective provenance.
type ConcreteModelResult struct {
	Model      string
	Provenance ModelProvenance
}

// IsFastModel reports whether model identifies a Fast variant SKU by name
// (containing a "fast" token such as grok-4.5-fast, grok-4.7-500k-fast, or
// composer-2.5-fast).
func IsFastModel(model string) bool {
	s := stripVendorPrefix(model)
	if s == "" {
		return false
	}
	tokens := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9')
	})
	for _, tok := range tokens {
		if tok == "fast" {
			return true
		}
	}
	return false
}

// IsFastModel reports whether id is marked Fast by catalog flag (fast: true)
// or by name token ("fast").
func (c *Catalog) IsFastModel(id string) bool {
	if IsFastModel(id) {
		return true
	}
	if c == nil || strings.TrimSpace(id) == "" {
		return false
	}
	if entry, ok := c.manifest.Models[id]; ok {
		return entry.Fast
	}
	for modelID, entry := range c.manifest.Models {
		if strings.EqualFold(modelID, strings.TrimSpace(id)) {
			return entry.Fast || IsFastModel(modelID)
		}
		for _, concrete := range entry.Surfaces {
			if strings.EqualFold(concrete, strings.TrimSpace(id)) {
				return entry.Fast || IsFastModel(modelID)
			}
		}
	}
	return false
}

// ResolveConcreteModel resolves the final concrete model name and provenance
// just before an execution request is built, enforcing the owner rule:
// any model marked Fast (catalog fast flag or name token "fast") is refused
// unless provenance is ModelProvenanceExplicitUserPin matching that exact
// model, in which case it is allowed with a warning.
func ResolveConcreteModel(req ConcreteModelRequest) (ConcreteModelResult, error) {
	model := strings.TrimSpace(req.CandidateModel)
	prov := req.CandidateProvenance

	if model == "" && strings.TrimSpace(req.FallbackModel) != "" {
		model = strings.TrimSpace(req.FallbackModel)
		prov = req.FallbackProvenance
		if prov == "" {
			prov = ModelProvenanceConfigDefault
		}
	}
	if model == "" && strings.TrimSpace(req.RequestedModel) != "" {
		model = strings.TrimSpace(req.RequestedModel)
		prov = NormalizeRequestedProvenance(model, req.RequestedProvenance)
	}
	if model == "" {
		return ConcreteModelResult{}, nil
	}

	if prov == "" {
		if reqModel := strings.TrimSpace(req.RequestedModel); reqModel != "" && sameExactModelKey(reqModel, model) {
			prov = NormalizeRequestedProvenance(reqModel, req.RequestedProvenance)
		} else {
			prov = ModelProvenanceRouted
		}
	}

	cat := req.Catalog
	if cat == nil {
		cat, _ = Default()
	}

	isFast := IsFastModel(model)
	if !isFast && cat != nil {
		isFast = cat.IsFastModel(model)
	}
	if !isFast {
		return ConcreteModelResult{Model: model, Provenance: prov}, nil
	}

	if !isExplicitExactUserPin(req.RequestedModel, req.RequestedProvenance, model, prov) {
		return ConcreteModelResult{}, &FastModelRejectedError{
			Model:      model,
			Provenance: prov,
		}
	}

	slog.Warn("allowing fast variant model via explicit exact user pin",
		"model", model,
		"provenance", prov,
		"requested_model", strings.TrimSpace(req.RequestedModel),
	)
	return ConcreteModelResult{Model: model, Provenance: prov}, nil
}

func isExplicitExactUserPin(requestedModel string, requestedProv ModelProvenance, resolvedModel string, prov ModelProvenance) bool {
	if prov != ModelProvenanceExplicitUserPin {
		return false
	}
	if requestedProv != "" && requestedProv != ModelProvenanceExplicitUserPin {
		return false
	}
	reqTrimmed := strings.TrimSpace(requestedModel)
	if reqTrimmed == "" {
		return false
	}
	return sameExactModelKey(reqTrimmed, resolvedModel)
}

func sameExactModelKey(requested, resolved string) bool {
	reqKey := strings.ToLower(strings.TrimSpace(requested))
	resKey := strings.ToLower(strings.TrimSpace(resolved))
	if reqKey == "" || resKey == "" {
		return false
	}
	if strings.Contains(reqKey, "/") {
		return reqKey == resKey
	}
	return reqKey == strings.ToLower(stripVendorPrefix(resKey))
}

func stripVendorPrefix(s string) string {
	s = strings.TrimSpace(s)
	if slash := strings.Index(s, "/"); slash > 0 {
		s = s[slash+1:]
	}
	return s
}
