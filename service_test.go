package fizeau_test

import (
	"context"
	"path/filepath"
	"testing"

	fizeau "github.com/easel/fizeau"
)

func TestListHarnesses_shape(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(fakeHome, ".config"))
	svc, err := fizeau.New(fizeau.ServiceOptions{ServiceConfig: &stubServiceConfig{}, QuotaRefreshContext: canceledPublicRefreshContext()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	list, err := svc.ListHarnesses(context.Background())
	if err != nil {
		t.Fatalf("ListHarnesses: %v", err)
	}

	if len(list) == 0 {
		t.Fatal("expected at least one harness")
	}

	// Index by name for targeted assertions.
	byName := make(map[string]fizeau.HarnessInfo, len(list))
	for _, h := range list {
		if h.Name == "" {
			t.Errorf("harness with empty Name found")
		}
		byName[h.Name] = h
	}

	// All builtins must appear.
	expected := []string{
		"fiz", "virtual", "script", "openrouter", "lmstudio", "omlx",
	}
	for _, name := range expected {
		if _, ok := byName[name]; !ok {
			t.Errorf("missing harness %q", name)
		}
	}

	t.Run("fiz_native", func(t *testing.T) {
		h := byName["fiz"]
		if h.Type != "native" {
			t.Errorf("fiz Type: want native, got %q", h.Type)
		}
		if h.Billing != fizeau.BillingModelFixed {
			t.Errorf("fiz Billing: want fixed, got %q", h.Billing)
		}
		if !h.AutoRoutingEligible {
			t.Errorf("fiz AutoRoutingEligible: want true")
		}
		if h.CostClass != "local" {
			t.Errorf("fiz CostClass: want local, got %q", h.CostClass)
		}
		if !h.Available {
			t.Errorf("fiz Available: want true (embedded)")
		}
		if h.DefaultModel != "" {
			t.Errorf("agent DefaultModel: want empty, got %q", h.DefaultModel)
		}
		assertContains(t, h.SupportedPermissions, "safe", "agent permissions")
		assertContains(t, h.SupportedPermissions, "unrestricted", "agent permissions")
		assertContains(t, h.SupportedReasoning, "low", "agent reasoning")
		assertContains(t, h.SupportedReasoning, "medium", "agent reasoning")
		assertContains(t, h.SupportedReasoning, "high", "agent reasoning")
	})

	t.Run("openrouter_native", func(t *testing.T) {
		h := byName["openrouter"]
		if h.Type != "native" {
			t.Errorf("openrouter Type: want native, got %q", h.Type)
		}
		if h.CostClass != "medium" {
			t.Errorf("openrouter CostClass: want medium, got %q", h.CostClass)
		}
		if h.Billing != fizeau.BillingModelPerToken {
			t.Errorf("openrouter Billing: want per_token, got %q", h.Billing)
		}
	})

	t.Run("lmstudio_local", func(t *testing.T) {
		h := byName["lmstudio"]
		if h.CostClass != "local" {
			t.Errorf("lmstudio CostClass: want local, got %q", h.CostClass)
		}
		if h.Billing != fizeau.BillingModelFixed {
			t.Errorf("lmstudio Billing: want fixed, got %q", h.Billing)
		}
	})

	t.Run("omlx_local", func(t *testing.T) {
		h := byName["omlx"]
		if h.Type != "native" {
			t.Errorf("omlx Type: want native, got %q", h.Type)
		}
		if h.CostClass != "local" {
			t.Errorf("omlx CostClass: want local, got %q", h.CostClass)
		}
		if h.Billing != fizeau.BillingModelFixed {
			t.Errorf("omlx Billing: want fixed, got %q", h.Billing)
		}
	})

	t.Run("capability_matrix_all_harnesses", func(t *testing.T) {
		expected := map[string]fizeau.HarnessCapabilityMatrix{
			"fiz": {
				ExecutePrompt:   capStatus(fizeau.HarnessCapabilityRequired),
				ModelDiscovery:  capStatus(fizeau.HarnessCapabilityOptional),
				ModelPinning:    capStatus(fizeau.HarnessCapabilityOptional),
				WorkdirContext:  capStatus(fizeau.HarnessCapabilityOptional),
				ReasoningLevels: capStatus(fizeau.HarnessCapabilityOptional),
				PermissionModes: capStatus(fizeau.HarnessCapabilityOptional),
				ProgressEvents:  capStatus(fizeau.HarnessCapabilityRequired),
				UsageCapture:    capStatus(fizeau.HarnessCapabilityOptional),
				FinalText:       capStatus(fizeau.HarnessCapabilityOptional),
				ToolEvents:      capStatus(fizeau.HarnessCapabilityOptional),
				QuotaStatus:     capStatus(fizeau.HarnessCapabilityNotApplicable),
				RecordReplay:    capStatus(fizeau.HarnessCapabilityUnsupported),
			},
			"virtual": {
				ExecutePrompt:   capStatus(fizeau.HarnessCapabilityRequired),
				ModelDiscovery:  capStatus(fizeau.HarnessCapabilityNotApplicable),
				ModelPinning:    capStatus(fizeau.HarnessCapabilityNotApplicable),
				WorkdirContext:  capStatus(fizeau.HarnessCapabilityNotApplicable),
				ReasoningLevels: capStatus(fizeau.HarnessCapabilityNotApplicable),
				PermissionModes: capStatus(fizeau.HarnessCapabilityNotApplicable),
				ProgressEvents:  capStatus(fizeau.HarnessCapabilityRequired),
				UsageCapture:    capStatus(fizeau.HarnessCapabilityOptional),
				FinalText:       capStatus(fizeau.HarnessCapabilityOptional),
				ToolEvents:      capStatus(fizeau.HarnessCapabilityNotApplicable),
				QuotaStatus:     capStatus(fizeau.HarnessCapabilityNotApplicable),
				RecordReplay:    capStatus(fizeau.HarnessCapabilityRequired),
			},
			"script": {
				ExecutePrompt:   capStatus(fizeau.HarnessCapabilityRequired),
				ModelDiscovery:  capStatus(fizeau.HarnessCapabilityNotApplicable),
				ModelPinning:    capStatus(fizeau.HarnessCapabilityNotApplicable),
				WorkdirContext:  capStatus(fizeau.HarnessCapabilityNotApplicable),
				ReasoningLevels: capStatus(fizeau.HarnessCapabilityNotApplicable),
				PermissionModes: capStatus(fizeau.HarnessCapabilityNotApplicable),
				ProgressEvents:  capStatus(fizeau.HarnessCapabilityRequired),
				UsageCapture:    capStatus(fizeau.HarnessCapabilityOptional),
				FinalText:       capStatus(fizeau.HarnessCapabilityOptional),
				ToolEvents:      capStatus(fizeau.HarnessCapabilityNotApplicable),
				QuotaStatus:     capStatus(fizeau.HarnessCapabilityNotApplicable),
				RecordReplay:    capStatus(fizeau.HarnessCapabilityRequired),
			},
			"openrouter": {
				ExecutePrompt:   capStatus(fizeau.HarnessCapabilityRequired),
				ModelDiscovery:  capStatus(fizeau.HarnessCapabilityOptional),
				ModelPinning:    capStatus(fizeau.HarnessCapabilityUnsupported),
				WorkdirContext:  capStatus(fizeau.HarnessCapabilityUnsupported),
				ReasoningLevels: capStatus(fizeau.HarnessCapabilityUnsupported),
				PermissionModes: capStatus(fizeau.HarnessCapabilityUnsupported),
				ProgressEvents:  capStatus(fizeau.HarnessCapabilityRequired),
				UsageCapture:    capStatus(fizeau.HarnessCapabilityOptional),
				FinalText:       capStatus(fizeau.HarnessCapabilityOptional),
				ToolEvents:      capStatus(fizeau.HarnessCapabilityUnsupported),
				QuotaStatus:     capStatus(fizeau.HarnessCapabilityUnsupported),
				RecordReplay:    capStatus(fizeau.HarnessCapabilityUnsupported),
			},
			"lmstudio": {
				ExecutePrompt:   capStatus(fizeau.HarnessCapabilityRequired),
				ModelDiscovery:  capStatus(fizeau.HarnessCapabilityOptional),
				ModelPinning:    capStatus(fizeau.HarnessCapabilityUnsupported),
				WorkdirContext:  capStatus(fizeau.HarnessCapabilityUnsupported),
				ReasoningLevels: capStatus(fizeau.HarnessCapabilityUnsupported),
				PermissionModes: capStatus(fizeau.HarnessCapabilityUnsupported),
				ProgressEvents:  capStatus(fizeau.HarnessCapabilityRequired),
				UsageCapture:    capStatus(fizeau.HarnessCapabilityOptional),
				FinalText:       capStatus(fizeau.HarnessCapabilityOptional),
				ToolEvents:      capStatus(fizeau.HarnessCapabilityUnsupported),
				QuotaStatus:     capStatus(fizeau.HarnessCapabilityNotApplicable),
				RecordReplay:    capStatus(fizeau.HarnessCapabilityUnsupported),
			},
			"omlx": {
				ExecutePrompt:   capStatus(fizeau.HarnessCapabilityRequired),
				ModelDiscovery:  capStatus(fizeau.HarnessCapabilityOptional),
				ModelPinning:    capStatus(fizeau.HarnessCapabilityUnsupported),
				WorkdirContext:  capStatus(fizeau.HarnessCapabilityUnsupported),
				ReasoningLevels: capStatus(fizeau.HarnessCapabilityUnsupported),
				PermissionModes: capStatus(fizeau.HarnessCapabilityUnsupported),
				ProgressEvents:  capStatus(fizeau.HarnessCapabilityRequired),
				UsageCapture:    capStatus(fizeau.HarnessCapabilityOptional),
				FinalText:       capStatus(fizeau.HarnessCapabilityOptional),
				ToolEvents:      capStatus(fizeau.HarnessCapabilityUnsupported),
				QuotaStatus:     capStatus(fizeau.HarnessCapabilityNotApplicable),
				RecordReplay:    capStatus(fizeau.HarnessCapabilityUnsupported),
			},
		}

		for name, want := range expected {
			got := byName[name].CapabilityMatrix
			assertCapabilityMatrix(t, name, got, want)
		}
	})
}

func assertContains(t *testing.T, slice []string, want, context string) {
	t.Helper()
	for _, s := range slice {
		if s == want {
			return
		}
	}
	t.Errorf("%s: want %q in %v", context, want, slice)
}

func capStatus(status fizeau.HarnessCapabilityStatus) fizeau.HarnessCapability {
	return fizeau.HarnessCapability{Status: status}
}

func assertCapabilityMatrix(t *testing.T, name string, got, want fizeau.HarnessCapabilityMatrix) {
	t.Helper()
	assertCapability(t, name, "ExecutePrompt", got.ExecutePrompt, want.ExecutePrompt)
	assertCapability(t, name, "ModelDiscovery", got.ModelDiscovery, want.ModelDiscovery)
	assertCapability(t, name, "ModelPinning", got.ModelPinning, want.ModelPinning)
	assertCapability(t, name, "WorkdirContext", got.WorkdirContext, want.WorkdirContext)
	assertCapability(t, name, "ReasoningLevels", got.ReasoningLevels, want.ReasoningLevels)
	assertCapability(t, name, "PermissionModes", got.PermissionModes, want.PermissionModes)
	assertCapability(t, name, "ProgressEvents", got.ProgressEvents, want.ProgressEvents)
	assertCapability(t, name, "UsageCapture", got.UsageCapture, want.UsageCapture)
	assertCapability(t, name, "FinalText", got.FinalText, want.FinalText)
	assertCapability(t, name, "ToolEvents", got.ToolEvents, want.ToolEvents)
	assertCapability(t, name, "QuotaStatus", got.QuotaStatus, want.QuotaStatus)
	assertCapability(t, name, "RecordReplay", got.RecordReplay, want.RecordReplay)
}

func assertCapability(t *testing.T, harness, field string, got, want fizeau.HarnessCapability) {
	t.Helper()
	if got.Status != want.Status {
		t.Errorf("%s.%s Status: got %q, want %q", harness, field, got.Status, want.Status)
	}
	if got.Detail == "" {
		t.Errorf("%s.%s Detail: should explain the capability status", harness, field)
	}
}
