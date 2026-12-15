package serviceimpl

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/easel/fizeau/internal/harnesses"
	"github.com/easel/fizeau/internal/modelcatalog"
)

func TestResolveExecuteRouteProjectsExplicitDecision(t *testing.T) {
	cat := loadRoutingInputsTestCatalog(t)
	input := executeRouteTestInput(cat)
	input.Providers = map[string]ProviderEntry{
		"local": {
			Type:           "lmstudio",
			BaseURL:        "http://default.invalid/v1",
			ServerInstance: "default-instance",
			Endpoints: []ProviderEndpoint{
				{Name: "west", BaseURL: "http://west.invalid/v1", ServerInstance: "west-instance"},
			},
		},
	}
	input.ProviderNames = []string{"local"}
	input.HasServiceConfig = true
	input.Request = ExecuteRouteRequest{
		Harness:  "local",
		Provider: "local@west",
		Model:    "priced-model",
	}

	got, failure := ResolveExecuteRoute(context.Background(), input)
	if failure != nil {
		t.Fatalf("ResolveExecuteRoute failure: %v", failure)
	}
	if got.Harness != "fiz" {
		t.Fatalf("Harness = %q, want canonical fiz", got.Harness)
	}
	if got.Provider != "local@west" || got.Endpoint != "west" {
		t.Fatalf("provider projection = %q endpoint=%q, want local@west/west", got.Provider, got.Endpoint)
	}
	if got.ServerInstance != "west-instance" {
		t.Fatalf("ServerInstance = %q, want west-instance", got.ServerInstance)
	}
	if got.Model != "priced-model" || got.Power != 8 {
		t.Fatalf("model projection = %q power=%d, want priced-model/8", got.Model, got.Power)
	}
	if got.Reason != "explicit" {
		t.Fatalf("Reason = %q, want explicit", got.Reason)
	}
}

func TestResolveExecuteRoutePreservesExplicitValidationFailures(t *testing.T) {
	cat := loadRoutingInputsTestCatalog(t)
	now := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	base := executeRouteTestInput(cat)
	base.Now = func() time.Time { return now }
	base.Providers = map[string]ProviderEntry{"local": {Type: "lmstudio"}}
	base.ProviderNames = []string{"local"}
	base.HasServiceConfig = true

	tests := []struct {
		name       string
		request    ExecuteRouteRequest
		mutate     func(*ExecuteRouteInput)
		kind       ExecuteRouteFailureKind
		message    string
		assertMore func(*testing.T, *ExecuteRouteFailure)
	}{
		{
			name:    "unknown harness",
			request: ExecuteRouteRequest{Harness: "missing"},
			kind:    ExecuteRouteFailureUnknownHarness,
			message: `unknown harness "missing"`,
		},
		{
			name:    "unknown provider",
			request: ExecuteRouteRequest{Harness: "fiz", Provider: "missing@west", Model: "gpt-5.4"},
			kind:    ExecuteRouteFailureUnknownProvider,
			message: `unknown provider "missing@west"; known providers: local`,
			assertMore: func(t *testing.T, failure *ExecuteRouteFailure) {
				t.Helper()
				if failure.Provider != "missing@west" || !slices.Equal(failure.KnownProviders, []string{"local"}) {
					t.Fatalf("provider projection = %#v", failure)
				}
			},
		},
		{
			name:    "unsupported reasoning",
			request: ExecuteRouteRequest{Harness: "fiz", Model: "gpt-5.4", Reasoning: "extreme"},
			kind:    ExecuteRouteFailureUnsupportedReasoning,
			message: `unsupported reasoning "extreme" for harness "fiz": reasoning: unsupported value "extreme"`,
			assertMore: func(t *testing.T, failure *ExecuteRouteFailure) {
				t.Helper()
				if failure.Cause == nil || failure.Reasoning != "extreme" {
					t.Fatalf("reasoning projection = %#v", failure)
				}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			input := base
			input.Request = tc.request
			if tc.mutate != nil {
				tc.mutate(&input)
			}
			_, failure := ResolveExecuteRoute(context.Background(), input)
			if failure == nil {
				t.Fatal("ResolveExecuteRoute succeeded, want failure")
			}
			if failure.Kind != tc.kind {
				t.Fatalf("Kind = %q, want %q (%#v)", failure.Kind, tc.kind, failure)
			}
			if failure.Error() != tc.message {
				t.Fatalf("Error = %q, want %q", failure.Error(), tc.message)
			}
			if tc.assertMore != nil {
				tc.assertMore(t, failure)
			}
		})
	}
}

func TestResolveExecuteRouteEmptyModelUsesEngineAndValidatesDecision(t *testing.T) {
	cat := loadRoutingInputsTestCatalog(t)

	t.Run("unpinned request delegates directly", func(t *testing.T) {
		input := executeRouteTestInput(cat)
		calls := 0
		input.ResolveWithEngine = func(context.Context) (ExecuteRouteDecision, error) {
			calls++
			return ExecuteRouteDecision{Harness: "fiz", Provider: "local", Model: "priced-model", Power: 8}, nil
		}
		got, failure := ResolveExecuteRoute(context.Background(), input)
		if failure != nil {
			t.Fatalf("ResolveExecuteRoute failure: %v", failure)
		}
		if calls != 1 || got.Harness != "fiz" || got.Model != "priced-model" {
			t.Fatalf("engine calls=%d decision=%#v", calls, got)
		}
	})

}

func TestResolveExecuteRoutePreservesEngineErrorIdentity(t *testing.T) {
	sentinel := errors.New("route failed")

	t.Run("ordinary engine error keeps cause under historical wrapper", func(t *testing.T) {
		input := executeRouteTestInput(nil)
		input.ResolveWithEngine = func(context.Context) (ExecuteRouteDecision, error) {
			return ExecuteRouteDecision{}, sentinel
		}
		_, failure := ResolveExecuteRoute(context.Background(), input)
		if failure == nil || failure.Kind != ExecuteRouteFailureEngine {
			t.Fatalf("failure = %#v, want engine failure", failure)
		}
		if failure.EngineErrorPassthrough || failure.Error() != "ResolveRoute: route failed" || !errors.Is(failure, sentinel) {
			t.Fatalf("engine failure projection = %#v", failure)
		}
	})

	t.Run("explicit engine error is marked for direct passthrough", func(t *testing.T) {
		input := executeRouteTestInput(nil)
		input.ResolveWithEngine = func(context.Context) (ExecuteRouteDecision, error) {
			return ExecuteRouteDecision{}, sentinel
		}
		input.PreserveEngineError = func(err error) bool { return errors.Is(err, sentinel) }
		_, failure := ResolveExecuteRoute(context.Background(), input)
		if failure == nil || !failure.EngineErrorPassthrough || failure.Error() != sentinel.Error() || failure.Cause != sentinel {
			t.Fatalf("passthrough projection = %#v", failure)
		}
	})
}

func executeRouteTestInput(cat *modelcatalog.Catalog) ExecuteRouteInput {
	return ExecuteRouteInput{
		Harnesses: harnesses.NewRegistry(),
		Catalog:   cat,
		DiscoverModels: func(string, harnesses.HarnessConfig) []string {
			return nil
		},
		ResolveModelAlias: func(harness, model string) string {
			return ResolveSubprocessModelAlias(harness, model)
		},
		QuotaForHarness: func(string, time.Time) (ExecuteRouteQuota, bool) {
			return ExecuteRouteQuota{OK: true, Present: true, Fresh: true}, true
		},
	}
}
