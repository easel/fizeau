package fizeau

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/easel/fizeau/internal/discoverycache"
	"github.com/easel/fizeau/internal/harnesses"
	"github.com/easel/fizeau/internal/routehealth"
)

func TestWrappedFailureObservationUsesTwoStageReachabilityGate(t *testing.T) {
	for _, tc := range []struct {
		name     string
		class    string
		error    string
		wantGate bool
	}{
		{name: "availability without reachability diagnostic stays soft", class: "availability", error: "binary not found"},
		{name: "protocol without reachability diagnostic stays soft", class: "protocol", error: "bad response framing"},
		{name: "transport without reachability diagnostic stays soft", class: "transport", error: "transport adapter rejected the request"},
		{name: "credential network-looking diagnostic stays soft", class: "credential_invalid", error: "credential refresh failed after connection reset"},
		{name: "quota HTTP-looking diagnostic stays soft", class: "quota_exhausted", error: "HTTP 503 while reading quota exhaustion evidence"},
		{name: "dispatch class plus reachability diagnostic hard gates", class: "transport", error: "dial tcp 192.0.2.1:443: i/o timeout", wantGate: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &service{providerProbe: routehealth.NewProbeStore()}
			err := svc.observeRouteAttemptFromFinal(harnesses.FinalData{
				Status: "failed",
				Error:  tc.error,
				RoutingActual: &harnesses.RoutingActual{
					Harness:        "claude",
					Provider:       "vendor@primary",
					ServerInstance: "server-a",
					Model:          "model-a",
					FailureClass:   tc.class,
				},
			})
			if err != nil {
				t.Fatalf("observeRouteAttemptFromFinal: %v", err)
			}
			records := svc.activeRouteAttempts(time.Now().UTC(), time.Minute)
			if len(records) != 1 {
				t.Fatalf("typed class %q recorded attempts = %+v, want one", tc.class, records)
			}
			wantKey := (routehealth.Key{Harness: "claude", Provider: "vendor", Endpoint: "primary", ServerInstance: "server-a", Model: "model-a"})
			if records[0].Key != wantKey || records[0].Reason != tc.class {
				t.Fatalf("record = %+v, want exact key %+v and class %q", records[0], wantKey, tc.class)
			}
			probe, probed := svc.providerProbe.LastProbe("vendor", "primary")
			if probed != tc.wantGate {
				t.Fatalf("probe hard gate present = %v, want %v; probe=%+v", probed, tc.wantGate, probe)
			}
			if probed && probe.LastProbeSuccess {
				t.Fatalf("hard-gate probe unexpectedly successful: %+v", probe)
			}
		})
	}
}

func TestWrappedHTTP5xxObservationGatesOnlyExactEndpoint(t *testing.T) {
	cacheRoot := tempDiscoveryCacheDir(t)
	t.Setenv("FIZEAU_CACHE_DIR", cacheRoot)
	cache := &discoverycache.Cache{Root: cacheRoot}
	const modelID = "shared-model"
	primaryURL := "http://127.0.0.1:18011/v1"
	siblingURL := "http://127.0.0.1:18012/v1"
	capturedAt := time.Now().UTC().Add(-30 * time.Second)
	writeSnapshotDiscoveryFixture(t, cache, testDiscoverySourceName("local", "primary", primaryURL, "server-a"), capturedAt, []string{modelID})
	writeSnapshotDiscoveryFixture(t, cache, testDiscoverySourceName("local", "sibling", siblingURL, "server-b"), capturedAt, []string{modelID})

	catalog := loadRoutingFixtureCatalog(t, `
version: 5
generated_at: 2026-07-14T00:00:00Z
catalog_version: test
policies:
  default:
    min_power: 1
    max_power: 10
    allow_local: true
models:
  shared-model:
    family: shared
    status: active
    power: 6
    context_window: 16384
    surfaces:
      embedded-openai: shared-model
`)
	t.Cleanup(replaceRoutingCatalogForTest(t, catalog))

	svc := newResolveRouteProbeTestService(t, &fakeServiceConfig{
		providers: map[string]ServiceProviderEntry{
			"local": {
				Type: "lmstudio",
				Endpoints: []ServiceProviderEndpoint{
					{Name: "primary", BaseURL: primaryURL, ServerInstance: "server-a"},
					{Name: "sibling", BaseURL: siblingURL, ServerInstance: "server-b"},
				},
				Model:               modelID,
				Billing:             BillingModelFixed,
				IncludeByDefault:    true,
				IncludeByDefaultSet: true,
			},
		},
		names:       []string{"local"},
		defaultName: "local",
	}, func(_ context.Context, provider, _ string) bool {
		t.Fatalf("route hot path invoked aliveness prober for %s", provider)
		return false
	})
	before := time.Now().UTC().Add(-time.Second)
	svc.providerProbe.RecordProbe("local", "primary", true, before)
	svc.providerProbe.RecordProbe("local", "sibling", true, before)

	if err := svc.observeRouteAttemptFromFinal(harnesses.FinalData{
		Status: "failed",
		Error:  "HTTP 502 Bad Gateway",
		RoutingActual: &harnesses.RoutingActual{
			Harness:        "fiz",
			Provider:       "local@primary",
			ServerInstance: "server-a",
			Model:          modelID,
			FailureClass:   "protocol",
		},
	}); err != nil {
		t.Fatalf("observeRouteAttemptFromFinal: %v", err)
	}

	primaryProbe, ok := svc.providerProbe.LastProbe("local", "primary")
	if !ok || primaryProbe.LastProbeSuccess {
		t.Fatalf("primary probe = %+v, ok=%v; want failed 5xx reachability evidence", primaryProbe, ok)
	}
	siblingProbe, ok := svc.providerProbe.LastProbe("local", "sibling")
	if !ok || !siblingProbe.LastProbeSuccess {
		t.Fatalf("sibling probe = %+v, ok=%v; exact feedback must preserve sibling health", siblingProbe, ok)
	}

	decision, err := svc.ResolveRoute(context.Background(), RouteRequest{Model: modelID})
	if err != nil {
		t.Fatalf("ResolveRoute: %v", err)
	}
	if decision == nil || decision.Provider != "local@sibling" {
		t.Fatalf("decision = %#v, want healthy sibling local@sibling", decision)
	}
	var sawPrimary, sawSibling bool
	for _, candidate := range decision.Candidates {
		switch candidate.Provider {
		case "local@primary":
			sawPrimary = true
			if candidate.Eligible || candidate.FilterReason != FilterReasonEndpointUnreachable {
				t.Fatalf("failed primary candidate = %#v, want exact endpoint_unreachable gate", candidate)
			}
		case "local@sibling":
			sawSibling = true
			if !candidate.Eligible {
				t.Fatalf("healthy sibling candidate = %#v, want eligible", candidate)
			}
		}
	}
	if !sawPrimary || !sawSibling {
		t.Fatalf("endpoint candidates missing: primary=%v sibling=%v candidates=%#v", sawPrimary, sawSibling, decision.Candidates)
	}
}

func TestWrappedPersistenceErrorStillAppliesReachabilityFeedback(t *testing.T) {
	blockingFile := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blockingFile, []byte("block snapshot parent"), 0o600); err != nil {
		t.Fatalf("write blocking file: %v", err)
	}
	svc := &service{
		opts:          ServiceOptions{PersistRouteHealth: filepath.Join(blockingFile, "routehealth.json")},
		providerProbe: routehealth.NewProbeStore(),
	}
	err := svc.observeRouteAttemptFromFinal(harnesses.FinalData{
		Status: "failed",
		Error:  "dial tcp 192.0.2.1:443: i/o timeout",
		RoutingActual: &harnesses.RoutingActual{
			Harness:        "fiz",
			Provider:       "vendor@primary",
			ServerInstance: "server-a",
			Model:          "model-a",
			FailureClass:   "transport",
		},
	})
	if err == nil || !strings.Contains(err.Error(), "route health snapshot") {
		t.Fatalf("observation error = %v, want route health snapshot failure", err)
	}
	records := svc.activeRouteAttempts(time.Now().UTC(), time.Minute)
	if len(records) != 1 || records[0].Key.ServerInstance != "server-a" {
		t.Fatalf("persistence failure lost in-memory exact attempt: %+v", records)
	}
	probe, ok := svc.providerProbe.LastProbe("vendor", "primary")
	if !ok || probe.LastProbeSuccess {
		t.Fatalf("persistence failure suppressed reachability hard gate: %+v, ok=%v", probe, ok)
	}
}

func newProductionWrappedObservationService(t *testing.T, persistPath string) *service {
	t.Helper()
	public, err := New(ServiceOptions{
		ServiceConfig: &fakeServiceConfig{
			providers: map[string]ServiceProviderEntry{
				"vendor": {
					Type:           "anthropic",
					BaseURL:        "https://vendor.invalid",
					ServerInstance: "server-default",
					Endpoints: []ServiceProviderEndpoint{{
						Name:           "primary",
						BaseURL:        "https://vendor-primary.invalid",
						ServerInstance: "server-a",
					}},
					Model: "claude-sonnet-4-6",
				},
			},
			names:          []string{"vendor"},
			defaultName:    "vendor",
			healthCooldown: time.Minute,
			workDir:        t.TempDir(),
		},
		PersistRouteHealth:  persistPath,
		QuotaRefreshContext: canceledRefreshContext(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return public.(*service)
}

func executeWrappedObservationRequest(t *testing.T, svc *service, req ServiceExecuteRequest) (harnesses.FinalData, []ServiceEvent) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	ch, err := svc.Execute(ctx, req)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	var (
		events []ServiceEvent
		finals []harnesses.FinalData
	)
	for {
		select {
		case event, ok := <-ch:
			if !ok {
				if len(finals) != 1 {
					t.Fatalf("final count = %d, want 1; events=%+v", len(finals), events)
				}
				return finals[0], events
			}
			events = append(events, event)
			if event.Type != harnesses.EventTypeFinal {
				continue
			}
			var final harnesses.FinalData
			if err := json.Unmarshal(event.Data, &final); err != nil {
				t.Fatalf("decode final: %v", err)
			}
			finals = append(finals, final)
		case <-ctx.Done():
			t.Fatalf("timed out draining Execute: %v", ctx.Err())
		}
	}
}

func routingDecisionHarness(t *testing.T, events []ServiceEvent) string {
	t.Helper()
	return wrappedRoutingDecision(t, events).Harness
}

func wrappedRoutingDecision(t *testing.T, events []ServiceEvent) ServiceRoutingDecisionData {
	t.Helper()
	for _, event := range events {
		if event.Type != harnesses.EventTypeRoutingDecision {
			continue
		}
		var decision ServiceRoutingDecisionData
		if err := json.Unmarshal(event.Data, &decision); err != nil {
			t.Fatalf("decode routing decision: %v", err)
		}
		return decision
	}
	t.Fatalf("missing routing decision in %+v", events)
	return ServiceRoutingDecisionData{}
}

func wrappedRoutingCandidate(t *testing.T, decision ServiceRoutingDecisionData, harness string) ServiceRoutingDecisionCandidate {
	t.Helper()
	for _, candidate := range decision.Candidates {
		if candidate.Harness == harness {
			return candidate
		}
	}
	t.Fatalf("missing %s candidate in %+v", harness, decision.Candidates)
	return ServiceRoutingDecisionCandidate{}
}

func countWrappedFinalEvents(events []ServiceEvent) int {
	count := 0
	for _, event := range events {
		if event.Type == harnesses.EventTypeFinal {
			count++
		}
	}
	return count
}

func requirePOSIXWrappedHarnessTest(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake wrapped-harness scripts require POSIX shell")
	}
}

func writeWrappedHarnessTestScript(t *testing.T, dir, name, contents string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(contents), 0o755); err != nil {
		t.Fatalf("write fake %s harness: %v", name, err)
	}
	return path
}
