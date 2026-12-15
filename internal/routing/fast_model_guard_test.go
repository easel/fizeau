package routing

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/easel/fizeau/internal/modelcatalog"
)

func TestFastModel_FuzzyMatchNeverMatchesFastSKU(t *testing.T) {
	if got := FuzzyMatch("grok-4.5", []string{"grok-4.5-fast"}); got != "" {
		t.Fatalf("FuzzyMatch(grok-4.5, [grok-4.5-fast]) = %q, want empty", got)
	}
	if got := FuzzyMatch("composer-2.5", []string{"composer-2.5-fast"}); got != "" {
		t.Fatalf("FuzzyMatch(composer-2.5, [composer-2.5-fast]) = %q, want empty", got)
	}
	if got := FuzzyMatch("grok-4.5-fast", []string{"grok-4.5-fast-2026"}); got != "" {
		t.Fatalf("FuzzyMatch(grok-4.5-fast, [grok-4.5-fast-2026]) = %q, want empty", got)
	}
	if got := FuzzyMatch("grok-4.5-fast", []string{"x-ai/grok-4.5-fast"}); got != "x-ai/grok-4.5-fast" {
		t.Fatalf("FuzzyMatch exact canonical fast pin = %q, want x-ai/grok-4.5-fast", got)
	}

	in := Inputs{
		Harnesses: []HarnessEntry{{
			Name:                "fiz",
			Surface:             "embedded-openai",
			CostClass:           "expensive",
			AutoRoutingEligible: true,
			Available:           true,
			ExactPinSupport:     true,
			SupportsTools:       true,
			Providers: []ProviderEntry{{
				Name:               "xai",
				Billing:            modelcatalog.BillingModelPerToken,
				DefaultModel:       "grok-4.5",
				DiscoveredIDs:      []string{"grok-4.5-fast"},
				DiscoveryAttempted: true,
				SupportsTools:      true,
			}},
		}},
		ModelEligibility: func(model string) (ModelEligibility, bool) {
			return ModelEligibility{Power: 9, AutoRoutable: true}, true
		},
	}

	if dec, err := Resolve(Request{Policy: "default", Provider: "xai"}, in); err == nil {
		t.Fatalf("expected error when standard default absent and only Fast SKU discovered, got %#v", dec)
	}
	if dec, err := Resolve(Request{Model: "grok-4.5", Provider: "xai"}, in); err == nil {
		t.Fatalf("expected error when non-fast pin grok-4.5 only has Fast SKU discovered, got %#v", dec)
	}
}

func TestFastModel_ProviderOnlyPinCannotSelectFast(t *testing.T) {
	if got, fr := CheckPowerEligibility(nil, "grok-4.5-fast", Request{Provider: "xai"}); got == "" || fr != FilterReasonExactPinOnly {
		t.Fatalf("CheckPowerEligibility(provider pin, fast) = (%q, %q), want exact_pin_only", got, fr)
	}

	in := Inputs{
		Harnesses: []HarnessEntry{{
			Name:                "fiz",
			Surface:             "embedded-openai",
			CostClass:           "expensive",
			AutoRoutingEligible: true,
			Available:           true,
			ExactPinSupport:     true,
			SupportsTools:       true,
			Providers: []ProviderEntry{{
				Name:          "xai",
				Billing:       modelcatalog.BillingModelPerToken,
				DefaultModel:  "grok-4.5-fast",
				SupportsTools: true,
			}},
		}},
	}

	dec, err := Resolve(Request{Provider: "xai"}, in)
	if err == nil {
		t.Fatalf("expected provider-only pin to reject fast default, got %#v", dec)
	}
	if len(dec.Candidates) == 0 || dec.Candidates[0].FilterReason != FilterReasonExactPinOnly {
		t.Fatalf("expected exact_pin_only filter reason, got %#v", dec.Candidates)
	}
}

func TestFastModel_ProviderOnlyPinHonoursCatalogFastFlag(t *testing.T) {
	const flagged = "flagged-variant"
	if IsFastModel(flagged) {
		t.Fatal("flagged-variant must not be a name-token Fast id")
	}
	lookup := func(model string) (ModelEligibility, bool) {
		switch model {
		case flagged:
			return ModelEligibility{Power: 8, AutoRoutable: true, Fast: true}, true
		case "pin-only-model":
			return ModelEligibility{Power: 5, ExactPinOnly: true, AutoRoutable: false}, true
		default:
			return ModelEligibility{}, false
		}
	}
	if got, fr := CheckPowerEligibility(lookup, flagged, Request{Provider: "xai"}); got == "" || fr != FilterReasonExactPinOnly {
		t.Fatalf("CheckPowerEligibility(provider pin, catalog fast) = (%q, %q), want exact_pin_only", got, fr)
	}
	if got, fr := CheckPowerEligibility(lookup, flagged, Request{Model: flagged}); got != "" || fr != FilterReasonEligible {
		t.Fatalf("CheckPowerEligibility(exact pin, catalog fast) = (%q, %q), want eligible", got, fr)
	}
	if got, fr := CheckPowerEligibility(lookup, "pin-only-model", Request{Provider: "xai"}); got != "" || fr != FilterReasonEligible {
		t.Fatalf("CheckPowerEligibility(provider pin, exact-pin-only) = (%q, %q), want eligible", got, fr)
	}

	in := Inputs{
		Harnesses: []HarnessEntry{{
			Name:                "fiz",
			Surface:             "embedded-openai",
			CostClass:           "expensive",
			AutoRoutingEligible: true,
			Available:           true,
			ExactPinSupport:     true,
			SupportsTools:       true,
			Providers: []ProviderEntry{{
				Name:          "xai",
				Billing:       modelcatalog.BillingModelPerToken,
				DefaultModel:  flagged,
				SupportsTools: true,
			}},
		}},
		ModelEligibility: lookup,
	}
	dec, err := Resolve(Request{Provider: "xai"}, in)
	if err == nil {
		t.Fatalf("expected provider-only pin to reject catalog-fast default, got %#v", dec)
	}
	if len(dec.Candidates) == 0 || dec.Candidates[0].FilterReason != FilterReasonExactPinOnly {
		t.Fatalf("expected exact_pin_only filter reason, got %#v", dec.Candidates)
	}
	pinned, err := Resolve(Request{Model: flagged, Provider: "xai"}, in)
	if err != nil {
		t.Fatalf("explicit exact pin of catalog-fast model: %v", err)
	}
	if pinned.Model != flagged {
		t.Fatalf("Model = %q, want %s", pinned.Model, flagged)
	}
}

func TestFastModel_BareHarnessPinCannotSelectFast(t *testing.T) {
	lookup := func(model string) (ModelEligibility, bool) {
		return ModelEligibility{Power: 0, ExactPinOnly: true, AutoRoutable: false}, true
	}
	if got, fr := CheckPowerEligibility(lookup, "grok-4.5-fast", Request{Harness: "grok"}); got == "" || fr != FilterReasonExactPinOnly {
		t.Fatalf("CheckPowerEligibility(bare harness pin, fast) = (%q, %q), want exact_pin_only", got, fr)
	}

	in := Inputs{
		Harnesses: []HarnessEntry{{
			Name:                "grok",
			Surface:             "grok",
			CostClass:           "medium",
			IsSubscription:      true,
			AutoRoutingEligible: true,
			Available:           true,
			ExactPinSupport:     true,
			QuotaOK:             true,
			SubscriptionOK:      true,
			SupportsTools:       true,
			DefaultModel:        "grok-4.5-fast",
		}},
		ModelEligibility: lookup,
	}

	dec, err := Resolve(Request{Harness: "grok"}, in)
	if err == nil {
		t.Fatalf("expected bare harness pin to reject fast default, got %#v", dec)
	}
	if len(dec.Candidates) == 0 || dec.Candidates[0].FilterReason != FilterReasonExactPinOnly {
		t.Fatalf("expected exact_pin_only filter reason, got %#v", dec.Candidates)
	}
}

func TestFastModel_DefaultsAndAutoRoutingCannotSelectFast(t *testing.T) {
	in := Inputs{
		Harnesses: []HarnessEntry{{
			Name:                "grok",
			Surface:             "grok",
			CostClass:           "medium",
			IsSubscription:      true,
			AutoRoutingEligible: true,
			Available:           true,
			ExactPinSupport:     true,
			QuotaOK:             true,
			SubscriptionOK:      true,
			SupportsTools:       true,
			DefaultModel:        "grok-4.5-fast",
			SupportedModels:     []string{"grok-4.5-fast", "grok-4.5"},
			AutoRoutingModels:   []string{"grok-4.5-fast", "grok-4.5"},
		}},
		ModelEligibility: func(model string) (ModelEligibility, bool) {
			if model == "grok-4.5" {
				return ModelEligibility{Power: 9, AutoRoutable: true}, true
			}
			return ModelEligibility{Power: 0, ExactPinOnly: true, AutoRoutable: false}, true
		},
	}

	dec, err := Resolve(Request{Policy: "smart"}, in)
	if err != nil {
		t.Fatalf("Resolve(smart): %v", err)
	}
	if dec.Model != "grok-4.5" {
		t.Fatalf("Model = %q, want grok-4.5 (fast variant must be skipped)", dec.Model)
	}

	foundRejectedFast := false
	for _, c := range dec.Candidates {
		if c.Model == "grok-4.5-fast" {
			foundRejectedFast = true
			if c.Eligible || c.FilterReason != FilterReasonExactPinOnly {
				t.Fatalf("grok-4.5-fast candidate = %#v, want ineligible exact_pin_only", c)
			}
		}
	}
	if !foundRejectedFast {
		t.Fatal("expected grok-4.5-fast candidate in trace")
	}
}

func TestFastModel_ExplicitExactPinAllowedWithWarning(t *testing.T) {
	var logBuf bytes.Buffer
	orig := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(orig) })

	in := Inputs{
		Harnesses: []HarnessEntry{{
			Name:                "grok",
			Surface:             "grok",
			CostClass:           "medium",
			IsSubscription:      true,
			AutoRoutingEligible: true,
			Available:           true,
			ExactPinSupport:     true,
			QuotaOK:             true,
			SubscriptionOK:      true,
			SupportsTools:       true,
			DefaultModel:        "grok-4.5",
			SupportedModels:     []string{"grok-4.5", "grok-4.5-fast"},
		}},
		ModelEligibility: func(model string) (ModelEligibility, bool) {
			if model == "grok-4.5-fast" {
				return ModelEligibility{Power: 0, ExactPinOnly: true, AutoRoutable: false}, true
			}
			return ModelEligibility{Power: 9, AutoRoutable: true}, true
		},
	}

	dec, err := Resolve(Request{Model: "grok-4.5-fast"}, in)
	if err != nil {
		t.Fatalf("Resolve(explicit exact fast pin): %v", err)
	}
	if dec.Model != "grok-4.5-fast" {
		t.Fatalf("Model = %q, want grok-4.5-fast", dec.Model)
	}
	logged := logBuf.String()
	if !strings.Contains(logged, "level=WARN") || !strings.Contains(logged, "grok-4.5-fast") {
		t.Fatalf("expected WARN log for explicit fast pin, got %q", logged)
	}
}

func TestFastModel_NonExplicitProvenanceRejectedByResolve(t *testing.T) {
	in := Inputs{
		Harnesses: []HarnessEntry{{
			Name:                "grok",
			Surface:             "grok",
			CostClass:           "medium",
			IsSubscription:      true,
			AutoRoutingEligible: true,
			Available:           true,
			ExactPinSupport:     true,
			QuotaOK:             true,
			SubscriptionOK:      true,
			SupportsTools:       true,
			DefaultModel:        "grok-4.5",
			SupportedModels:     []string{"grok-4.5", "grok-4.5-fast"},
		}},
		ModelEligibility: func(model string) (ModelEligibility, bool) {
			if model == "grok-4.5-fast" {
				return ModelEligibility{Power: 0, ExactPinOnly: true, AutoRoutable: false}, true
			}
			return ModelEligibility{Power: 9, AutoRoutable: true}, true
		},
	}

	for _, prov := range []modelcatalog.ModelProvenance{
		modelcatalog.ModelProvenanceFuzzy,
		modelcatalog.ModelProvenanceConfigDefault,
		modelcatalog.ModelProvenanceRouted,
		modelcatalog.ModelProvenanceAlias,
	} {
		dec, err := Resolve(Request{
			Model:           "grok-4.5-fast",
			ModelProvenance: prov,
		}, in)
		if err == nil {
			t.Fatalf("Resolve(grok-4.5-fast, provenance=%q) unexpectedly selected %+v", prov, dec)
		}
		foundFastExactPinRejection := false
		for _, c := range dec.Candidates {
			if c.Model == "grok-4.5-fast" && !c.Eligible && c.FilterReason == FilterReasonExactPinOnly {
				foundFastExactPinRejection = true
			}
		}
		if !foundFastExactPinRejection {
			t.Fatalf("provenance=%q expected grok-4.5-fast rejected with FilterReasonExactPinOnly, candidates=%+v", prov, dec.Candidates)
		}
	}
}
