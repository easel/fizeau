package fizeau

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/easel/fizeau/internal/discoverycache"
	"github.com/easel/fizeau/internal/harnesses"
	"github.com/easel/fizeau/internal/routehealth"
	"github.com/easel/fizeau/internal/routing"
	"github.com/easel/fizeau/internal/serviceimpl"
)

func TestExecuteDispatchFailureRecordsExactRouteCooldownForNextRoute(t *testing.T) {
	svc := routeAttemptTestService(t, 30*time.Second)

	before, err := svc.ResolveRoute(context.Background(), RouteRequest{Model: "qwen"})
	if err != nil {
		t.Fatalf("ResolveRoute before Execute: %v", err)
	}
	if before.Provider != "bragi" {
		t.Fatalf("before Execute Provider: got %q, want bragi", before.Provider)
	}
	beforeBragi := findCandidate(t, before, "fiz", "bragi")

	// These durations are test watchdogs, not timeout assertions. Keep enough
	// slack for the full repository race suite to schedule the provider call;
	// the unreachable loopback endpoint still fails immediately in the path
	// whose exact-route feedback this test exercises.
	ch, err := svc.Execute(context.Background(), ServiceExecuteRequest{
		Prompt:          "try once",
		Model:           "qwen",
		Timeout:         30 * time.Second,
		ProviderTimeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	events := drainRouteAttemptServiceEvents(t, ch, 45*time.Second)
	final := finalRouteAttemptServiceData(t, events)
	if final.Status != "failed" {
		t.Fatalf("final.Status = %q, want failed", final.Status)
	}
	if final.RoutingActual == nil {
		t.Fatal("final.RoutingActual is nil")
	}
	if final.RoutingActual.Provider != "bragi" || final.RoutingActual.Model != "qwen" {
		t.Fatalf("final.RoutingActual = %#v, want attempted bragi/qwen", final.RoutingActual)
	}
	if final.RoutingActual.FailureClass != "transport" {
		t.Fatalf("final.RoutingActual.FailureClass = %q, want transport", final.RoutingActual.FailureClass)
	}

	after, err := svc.ResolveRoute(context.Background(), RouteRequest{Model: "qwen"})
	if err != nil {
		t.Fatalf("ResolveRoute after Execute: %v", err)
	}
	afterBragi := findCandidate(t, after, "fiz", "bragi")
	if !afterBragi.Eligible {
		t.Fatalf("bragi should remain eligible under an exact soft cooldown: %#v", afterBragi)
	}
	if afterBragi.Score >= beforeBragi.Score {
		t.Fatalf("bragi score after failure=%v, want below baseline %v", afterBragi.Score, beforeBragi.Score)
	}
	openrouter := findCandidate(t, after, "fiz", "openrouter")
	if !openrouter.Eligible {
		t.Fatalf("sibling openrouter route should remain available: %#v", openrouter)
	}

	in := svc.buildRoutingInputs(context.Background())
	svc.applyRouteAttemptCooldowns(&in)
	if _, ok := in.ProviderUnreachable["bragi"]; ok {
		t.Fatalf("ProviderUnreachable=%#v, harness-bearing failure must not hard-gate bragi", in.ProviderUnreachable)
	}
	foundExact := false
	for key := range in.ExactRouteCooldowns {
		if key.Harness == "fiz" && key.Provider == "bragi" && key.Model == "qwen" {
			foundExact = true
			break
		}
	}
	if !foundExact {
		t.Fatalf("ExactRouteCooldowns=%#v, want attempted fiz/bragi/qwen route", in.ExactRouteCooldowns)
	}
}

func TestRecordRouteAttempt_DemotesFailedProviderForAutomaticRouting(t *testing.T) {
	svc := routeAttemptTestService(t, 30*time.Second)

	before, err := svc.ResolveRoute(context.Background(), RouteRequest{
		Model: "qwen",
	})
	if err != nil {
		t.Fatalf("ResolveRoute before failure: %v", err)
	}
	if before.Provider != "bragi" {
		t.Fatalf("before failure Provider: got %q, want bragi", before.Provider)
	}

	if err := svc.RecordRouteAttempt(context.Background(), RouteAttempt{
		Harness:  "fiz",
		Provider: "bragi",
		Model:    "qwen",
		Status:   "failed",
		Reason:   "timeout",
		Error:    "context deadline exceeded",
	}); err != nil {
		t.Fatalf("RecordRouteAttempt: %v", err)
	}

	after, err := svc.ResolveRoute(context.Background(), RouteRequest{
		Model: "qwen",
	})
	if err != nil {
		t.Fatalf("ResolveRoute after failure: %v", err)
	}
	if after.Provider == "bragi" {
		t.Fatalf("after failure Provider: got bragi, want a non-cooldown provider")
	}

	pinned, err := svc.ResolveRoute(context.Background(), RouteRequest{
		Model:    "qwen",
		Provider: "bragi",
	})
	if err != nil {
		t.Fatalf("ResolveRoute with provider pin after failure: %v", err)
	}
	if pinned.Provider != "bragi" {
		t.Fatalf("provider pin after failure: got %q, want bragi", pinned.Provider)
	}
}

// TestRecordRouteAttempt_DialFailureDemotesExactRouteWithoutHardGate verifies
// that caller feedback carrying a harness stays scoped to that exact route.
// Discovery failures may still hard-gate a known-down provider, but one routed
// attempt is only a soft score demotion and cannot poison sibling routes.
func TestRecordRouteAttempt_DialFailureDemotesExactRouteWithoutHardGate(t *testing.T) {
	cases := []struct {
		name string
		err  string
	}{
		{"dial tcp timeout", `openai: Post "http://bragi:1234/v1/chat/completions": dial tcp 100.127.38.115:1234: i/o timeout`},
		{"connection refused", `dial tcp 192.168.2.106:8020: connection refused`},
		{"502 bad gateway", `POST "http://bragi:1234/v1/chat/completions": 502 Bad Gateway `},
		{"no route to host", `dial tcp: no route to host`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc := routeAttemptTestService(t, 30*time.Second)

			before, err := svc.ResolveRoute(context.Background(), RouteRequest{Model: "qwen"})
			if err != nil {
				t.Fatalf("ResolveRoute before failure: %v", err)
			}
			if before.Provider != "bragi" {
				t.Fatalf("baseline provider: got %q, want bragi", before.Provider)
			}
			beforeBragi := findCandidate(t, before, "fiz", "bragi")

			if err := svc.RecordRouteAttempt(context.Background(), RouteAttempt{
				Harness:  "fiz",
				Provider: "bragi",
				Model:    "qwen",
				Status:   "failed",
				Error:    c.err,
			}); err != nil {
				t.Fatalf("RecordRouteAttempt: %v", err)
			}

			// A harness-bearing dial-class failure demotes only the exact
			// candidate. It remains eligible, while the sibling route can win.
			after, err := svc.ResolveRoute(context.Background(), RouteRequest{Model: "qwen"})
			if err != nil {
				t.Fatalf("ResolveRoute after failure: %v", err)
			}
			if after.Provider == "bragi" {
				t.Fatalf("after dial failure provider: got bragi, want soft demotion to select the available sibling")
			}
			bragiCand := findCandidate(t, after, "fiz", "bragi")
			if !bragiCand.Eligible {
				t.Errorf("bragi should remain eligible after exact-route dial failure: %#v", bragiCand)
			}
			if bragiCand.FilterReason != "" {
				t.Errorf("bragi.FilterReason = %q, want no hard-gate reason", bragiCand.FilterReason)
			}
			if bragiCand.Score >= beforeBragi.Score {
				t.Errorf("bragi score after failure=%v, want below baseline %v", bragiCand.Score, beforeBragi.Score)
			}
			openrouter := findCandidate(t, after, "fiz", "openrouter")
			if !openrouter.Eligible {
				t.Errorf("sibling openrouter route should remain eligible: %#v", openrouter)
			}

			in := svc.buildRoutingInputs(context.Background())
			svc.applyRouteAttemptCooldowns(&in)
			key := routing.RouteCooldownKey{Harness: "fiz", Provider: "bragi", Model: "qwen"}
			if _, ok := in.ExactRouteCooldowns[key]; !ok {
				t.Errorf("ExactRouteCooldowns=%#v, want %#v", in.ExactRouteCooldowns, key)
			}
			if _, ok := in.ProviderCooldowns["bragi"]; ok {
				t.Errorf("ProviderCooldowns=%#v, harness-bearing route must not populate provider-wide cooldown", in.ProviderCooldowns)
			}
			if _, ok := in.ProviderUnreachable["bragi"]; ok {
				t.Errorf("ProviderUnreachable=%#v, harness-bearing route must not populate provider-wide hard gate", in.ProviderUnreachable)
			}

			// Explicit provider pin still selects bragi because cooldown is soft.
			pinned, err := svc.ResolveRoute(context.Background(), RouteRequest{Model: "qwen", Provider: "bragi"})
			if err != nil {
				t.Fatalf("ResolveRoute with provider pin: %v", err)
			}
			if pinned.Provider != "bragi" {
				t.Fatalf("explicit pin after dial failure: got %q, want bragi", pinned.Provider)
			}
		})
	}
}

func TestRecordRouteAttempt_SuccessClearsFailure(t *testing.T) {
	svc := routeAttemptTestService(t, 30*time.Second)
	if err := svc.RecordRouteAttempt(context.Background(), RouteAttempt{
		Harness:  "fiz",
		Provider: "bragi",
		Model:    "qwen",
		Status:   "failed",
		Error:    "502 bad gateway",
	}); err != nil {
		t.Fatalf("RecordRouteAttempt failed: %v", err)
	}
	if err := svc.RecordRouteAttempt(context.Background(), RouteAttempt{
		Harness:  "fiz",
		Provider: "bragi",
		Model:    "qwen",
		Status:   "success",
	}); err != nil {
		t.Fatalf("RecordRouteAttempt success: %v", err)
	}

	dec, err := svc.ResolveRoute(context.Background(), RouteRequest{
		Model:    "qwen",
		Provider: "bragi",
	})
	if err != nil {
		t.Fatalf("ResolveRoute: %v", err)
	}
	if dec.Provider != "bragi" {
		t.Fatalf("Provider after success clear: got %q, want bragi", dec.Provider)
	}
}

func TestRouteAttemptPreservesServerInstance(t *testing.T) {
	svc := newTestService(t, ServiceOptions{})
	now := time.Date(2026, 7, 14, 15, 30, 0, 0, time.UTC)

	for _, serverInstance := range []string{"desk-a", "desk-b"} {
		if err := svc.RecordRouteAttempt(context.Background(), RouteAttempt{
			Harness:        " fiz ",
			Provider:       " local ",
			Endpoint:       " primary ",
			ServerInstance: " " + serverInstance + " ",
			Model:          " qwen ",
			Status:         "failed",
			Timestamp:      now,
		}); err != nil {
			t.Fatalf("RecordRouteAttempt(%s): %v", serverInstance, err)
		}
	}

	records := svc.activeRouteAttempts(now, time.Minute)
	if len(records) != 2 {
		t.Fatalf("activeRouteAttempts len = %d, want 2 exact server routes: %+v", len(records), records)
	}
	byServer := make(map[string]routehealth.Key, len(records))
	for _, record := range records {
		byServer[record.Key.ServerInstance] = record.Key
	}
	for _, serverInstance := range []string{"desk-a", "desk-b"} {
		key, ok := byServer[serverInstance]
		if !ok {
			t.Fatalf("active route for server instance %q missing: %+v", serverInstance, records)
		}
		if key.Harness != "fiz" || key.Provider != "local" || key.Endpoint != "primary" || key.Model != "qwen" {
			t.Fatalf("key for %s = %+v, want exact normalized fiz/local/primary/%s/qwen route", serverInstance, key, serverInstance)
		}
	}

	if err := svc.RecordRouteAttempt(context.Background(), RouteAttempt{
		Harness:        "fiz",
		Provider:       "local",
		Endpoint:       "primary",
		ServerInstance: "desk-a",
		Model:          "qwen",
		Status:         "success",
		Timestamp:      now.Add(time.Second),
	}); err != nil {
		t.Fatalf("RecordRouteAttempt(success): %v", err)
	}
	records = svc.activeRouteAttempts(now.Add(time.Second), time.Minute)
	if len(records) != 1 || records[0].Key.ServerInstance != "desk-b" {
		t.Fatalf("success should clear only desk-a; active routes = %+v", records)
	}

}

func TestRecordRouteAttemptReturnsPersistenceFailureAfterMemoryUpdate(t *testing.T) {
	blockingFile := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blockingFile, []byte("block snapshot directory"), 0o600); err != nil {
		t.Fatalf("write blocking file: %v", err)
	}
	svc := newTestService(t, ServiceOptions{
		PersistRouteHealth: filepath.Join(blockingFile, "routehealth.json"),
	})
	now := time.Date(2026, 7, 14, 15, 30, 0, 0, time.UTC)
	err := svc.RecordRouteAttempt(context.Background(), RouteAttempt{
		Harness:        "fiz",
		Provider:       "local",
		Endpoint:       "primary",
		ServerInstance: "desk-a",
		Model:          "qwen",
		Status:         "failed",
		Timestamp:      now,
	})
	if err == nil {
		t.Fatal("RecordRouteAttempt error = nil, want snapshot persistence failure")
	}
	if !strings.Contains(err.Error(), "route health snapshot") {
		t.Fatalf("RecordRouteAttempt error = %q, want route health snapshot context", err)
	}

	records := svc.activeRouteAttempts(now, time.Minute)
	if len(records) != 1 {
		t.Fatalf("activeRouteAttempts len = %d, want retained in-memory attempt: %+v", len(records), records)
	}
	want := routehealth.Key{
		Harness:        "fiz",
		Provider:       "local",
		Endpoint:       "primary",
		ServerInstance: "desk-a",
		Model:          "qwen",
	}
	if records[0].Key != want {
		t.Fatalf("retained route key = %+v, want %+v", records[0].Key, want)
	}
}

func TestRecordRouteAttempt_TTLExpiryRemovesDemotion(t *testing.T) {
	svc := routeAttemptTestService(t, 10*time.Millisecond)
	if err := svc.RecordRouteAttempt(context.Background(), RouteAttempt{
		Harness:   "fiz",
		Provider:  "bragi",
		Model:     "qwen",
		Status:    "failed",
		Timestamp: time.Now().Add(-time.Second),
	}); err != nil {
		t.Fatalf("RecordRouteAttempt: %v", err)
	}

	dec, err := svc.ResolveRoute(context.Background(), RouteRequest{
		Model:    "qwen",
		Provider: "bragi",
	})
	if err != nil {
		t.Fatalf("ResolveRoute: %v", err)
	}
	if dec.Provider != "bragi" {
		t.Fatalf("Provider after TTL expiry: got %q, want bragi", dec.Provider)
	}
}

func TestRouteHealth_PersistsAcrossInstances(t *testing.T) {
	path := filepath.Join(t.TempDir(), "routehealth.json")
	now := time.Now().UTC()
	recordedAt := now.Add(-5 * time.Second)

	svc1 := newTestService(t, ServiceOptions{
		ServiceConfig:       &fakeServiceConfig{},
		PersistRouteHealth:  path,
		QuotaRefreshContext: canceledRefreshContext(),
	})
	if err := svc1.RecordRouteAttempt(context.Background(), RouteAttempt{
		Harness:   "fiz",
		Provider:  "bragi",
		Model:     "qwen",
		Status:    "failed",
		Reason:    "timeout",
		Error:     "dial tcp: i/o timeout",
		Timestamp: recordedAt,
	}); err != nil {
		t.Fatalf("RecordRouteAttempt: %v", err)
	}

	rawSvc, err := New(ServiceOptions{
		ServiceConfig:       &fakeServiceConfig{},
		PersistRouteHealth:  path,
		HealthSignalTTL:     10 * time.Minute,
		QuotaRefreshContext: canceledRefreshContext(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	svc2 := rawSvc.(*service)

	records := svc2.activeRouteAttempts(now, time.Minute)
	if len(records) != 1 {
		t.Fatalf("activeRouteAttempts len = %d, want 1", len(records))
	}
	if records[0].Key.Provider != "bragi" {
		t.Fatalf("provider = %q, want bragi", records[0].Key.Provider)
	}
	if !records[0].RecordedAt.Equal(recordedAt) {
		t.Fatalf("RecordedAt = %v, want %v", records[0].RecordedAt, recordedAt)
	}
}

func TestRouteHealth_TTLExpiresStaleSignals(t *testing.T) {
	path := filepath.Join(t.TempDir(), "routehealth.json")
	now := time.Now().UTC()

	svc1 := newTestService(t, ServiceOptions{
		ServiceConfig:       &fakeServiceConfig{},
		PersistRouteHealth:  path,
		QuotaRefreshContext: canceledRefreshContext(),
	})
	if err := svc1.RecordRouteAttempt(context.Background(), RouteAttempt{
		Harness:   "fiz",
		Provider:  "bragi",
		Model:     "qwen",
		Status:    "failed",
		Timestamp: now.Add(-11 * time.Minute),
	}); err != nil {
		t.Fatalf("RecordRouteAttempt: %v", err)
	}

	rawSvc, err := New(ServiceOptions{
		ServiceConfig:       &fakeServiceConfig{},
		PersistRouteHealth:  path,
		HealthSignalTTL:     10 * time.Minute,
		QuotaRefreshContext: canceledRefreshContext(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	svc2 := rawSvc.(*service)

	if got := svc2.activeRouteAttempts(now, time.Hour); len(got) != 0 {
		t.Fatalf("activeRouteAttempts = %d, want 0 after persisted TTL expiry", len(got))
	}
}

func TestRouteHealth_MissingFileBootsClean(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing-routehealth.json")
	var logs bytes.Buffer

	rawSvc, err := New(ServiceOptions{
		ServiceConfig:       &fakeServiceConfig{},
		PersistRouteHealth:  path,
		Logger:              &logs,
		QuotaRefreshContext: canceledRefreshContext(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	svc := rawSvc.(*service)

	if got := svc.activeRouteAttempts(time.Now().UTC(), time.Hour); len(got) != 0 {
		t.Fatalf("activeRouteAttempts = %d, want empty store", len(got))
	}
	assertSingleWarningLine(t, logs.String(), path)
}

func TestRouteHealth_CorruptFileBootsClean(t *testing.T) {
	path := filepath.Join(t.TempDir(), "routehealth.json")
	if err := os.WriteFile(path, []byte("{not-json"), 0o600); err != nil {
		t.Fatalf("write corrupt snapshot: %v", err)
	}
	var logs bytes.Buffer

	rawSvc, err := New(ServiceOptions{
		ServiceConfig:       &fakeServiceConfig{},
		PersistRouteHealth:  path,
		Logger:              &logs,
		QuotaRefreshContext: canceledRefreshContext(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	svc := rawSvc.(*service)

	if got := svc.activeRouteAttempts(time.Now().UTC(), time.Hour); len(got) != 0 {
		t.Fatalf("activeRouteAttempts = %d, want empty store", len(got))
	}
	assertSingleWarningLine(t, logs.String(), path)
}

func TestRouteStatus_RouteAttemptCooldownSurfaces(t *testing.T) {
	svc := routeAttemptTestService(t, 30*time.Second)
	recordedAt := time.Now().Add(-time.Second).UTC()
	if err := svc.RecordRouteAttempt(context.Background(), RouteAttempt{
		Provider:  "bragi",
		Status:    "failed",
		Reason:    "rate_limit",
		Error:     "429 too many requests",
		Timestamp: recordedAt,
	}); err != nil {
		t.Fatalf("RecordRouteAttempt: %v", err)
	}

	report, err := svc.RouteStatus(context.Background())
	if err != nil {
		t.Fatalf("RouteStatus: %v", err)
	}
	if len(report.Routes) != 1 {
		t.Fatalf("Routes: got %d, want 1", len(report.Routes))
	}
	byProvider := make(map[string]RouteCandidateStatus)
	for _, cand := range report.Routes[0].Candidates {
		byProvider[cand.Provider] = cand
	}
	bragi := byProvider["bragi"]
	if bragi.Healthy {
		t.Fatal("bragi should be unhealthy while route-attempt cooldown is active")
	}
	if bragi.Cooldown == nil {
		t.Fatal("bragi cooldown should be populated")
	}
	if bragi.Cooldown.Reason != "rate_limit" {
		t.Fatalf("Cooldown.Reason: got %q, want rate_limit", bragi.Cooldown.Reason)
	}
	if bragi.Cooldown.LastError != "429 too many requests" {
		t.Fatalf("Cooldown.LastError: got %q", bragi.Cooldown.LastError)
	}
	if !bragi.Cooldown.LastAttempt.Equal(recordedAt) {
		t.Fatalf("Cooldown.LastAttempt: got %s, want %s", bragi.Cooldown.LastAttempt, recordedAt)
	}
	if !byProvider["openrouter"].Healthy {
		t.Fatal("openrouter should remain healthy")
	}
}

func TestRouteAttempts_ProviderModelKeying(t *testing.T) {
	svc := newTestService(t, ServiceOptions{})
	ctx := context.Background()

	keyX := routing.ProviderModelKey("providerA", "", "modelX")
	keyY := routing.ProviderModelKey("providerA", "", "modelY")

	for i := 0; i < 3; i++ {
		if err := svc.RecordRouteAttempt(ctx, RouteAttempt{
			Harness:  "fiz",
			Provider: "providerA",
			Model:    "modelX",
			Status:   "failed",
			Error:    "boom",
			Duration: 100 * time.Millisecond,
		}); err != nil {
			t.Fatalf("RecordRouteAttempt failure %d on modelX: %v", i, err)
		}
	}

	successRate, latencyMS := svc.routeMetricSignals(time.Now(), 30*time.Second)
	if got, want := successRate[keyX], 0.0; got != want {
		t.Fatalf("after 3 failures on modelX: successRate[%s]=%v, want %v", keyX, got, want)
	}
	if _, ok := successRate[keyY]; ok {
		t.Fatalf("modelY signal should be untouched by modelX failures, got successRate[%s]=%v", keyY, successRate[keyY])
	}
	if _, ok := latencyMS[keyY]; ok {
		t.Fatalf("modelY latency should be untouched by modelX failures, got latencyMS[%s]=%v", keyY, latencyMS[keyY])
	}

	if err := svc.RecordRouteAttempt(ctx, RouteAttempt{
		Harness:  "fiz",
		Provider: "providerA",
		Model:    "modelY",
		Status:   "success",
		Duration: 50 * time.Millisecond,
	}); err != nil {
		t.Fatalf("RecordRouteAttempt success on modelY: %v", err)
	}

	successRate, _ = svc.routeMetricSignals(time.Now(), 30*time.Second)
	if got, want := successRate[keyX], 0.0; got != want {
		t.Fatalf("after success on modelY: successRate[%s]=%v, want %v (cross-pollution)", keyX, got, want)
	}
	if got, want := successRate[keyY], 1.0; got != want {
		t.Fatalf("after success on modelY: successRate[%s]=%v, want %v", keyY, got, want)
	}
}

func routeAttemptTestService(t *testing.T, cooldown time.Duration) *service {
	t.Helper()
	cacheDir := tempDiscoveryCacheDir(t)
	t.Setenv("FIZEAU_CACHE_DIR", cacheDir)
	t.Setenv("PATH", "")
	cache := &discoverycache.Cache{Root: cacheDir}
	capturedAt := time.Date(2026, 5, 12, 15, 0, 0, 0, time.UTC)
	writeSnapshotDiscoveryFixture(t, cache, testDiscoverySourceName("bragi", "bragi", "http://127.0.0.1:9999/v1", ""), capturedAt, []string{"qwen"})
	writeSnapshotDiscoveryFixture(t, cache, testDiscoverySourceName("openrouter", "openrouter", "https://openrouter.invalid/v1", ""), capturedAt, []string{"qwen"})
	sc := &fakeServiceConfig{
		providers: map[string]ServiceProviderEntry{
			"bragi":      {Type: "lmstudio", BaseURL: "http://127.0.0.1:9999/v1", Model: "qwen"},
			"openrouter": {Type: "openrouter", BaseURL: "https://openrouter.invalid/v1", APIKey: "sk-or-v1-route-attempt-fixture-key", Model: "qwen"},
		},
		names:          []string{"bragi", "openrouter"},
		defaultName:    "bragi",
		healthCooldown: cooldown,
	}
	svc := newTestService(t, ServiceOptions{ServiceConfig: sc})
	svc.hub = serviceimpl.NewSessionHub()
	return svc
}

func routingHarnessEntry(t *testing.T, entries []routing.HarnessEntry, name string) routing.HarnessEntry {
	t.Helper()
	for _, entry := range entries {
		if entry.Name == name {
			return entry
		}
	}
	t.Fatalf("routing entry %q not found", name)
	return routing.HarnessEntry{}
}

func containsRouteString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func assertSingleWarningLine(t *testing.T, logs string, path string) {
	t.Helper()
	trimmed := strings.TrimSpace(logs)
	if trimmed == "" {
		t.Fatal("expected warning log, got empty output")
	}
	lines := strings.Split(trimmed, "\n")
	if len(lines) != 1 {
		t.Fatalf("warning log lines = %d, want 1: %q", len(lines), trimmed)
	}
	if !strings.Contains(lines[0], "warning:") {
		t.Fatalf("warning log = %q, want warning prefix", lines[0])
	}
	if !strings.Contains(lines[0], path) {
		t.Fatalf("warning log = %q, want path %q", lines[0], path)
	}
}

type geminiTestQuotaSnapshot struct {
	CapturedAt time.Time               `json:"captured_at"`
	Windows    []harnesses.QuotaWindow `json:"windows"`
	Source     string                  `json:"source"`
	Account    *harnesses.AccountInfo  `json:"account,omitempty"`
}

func writeCodexQuotaCacheFile(t *testing.T, path string, capturedAt time.Time, source string, account *harnesses.AccountInfo, windows []harnesses.QuotaWindow) {
	t.Helper()
	type codexCache struct {
		CapturedAt time.Time               `json:"captured_at"`
		Windows    []harnesses.QuotaWindow `json:"windows"`
		Source     string                  `json:"source"`
		Account    *harnesses.AccountInfo  `json:"account,omitempty"`
	}
	data, err := json.MarshalIndent(codexCache{CapturedAt: capturedAt, Windows: windows, Source: source, Account: account}, "", "  ")
	if err != nil {
		t.Fatalf("marshal codex quota cache: %v", err)
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatalf("mkdir codex quota cache dir: %v", err)
	}
	tmpPath := path + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0o600); err != nil {
		t.Fatalf("write codex quota cache: %v", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		t.Fatalf("rename codex quota cache: %v", err)
	}
}

func writeGeminiTestQuota(t *testing.T, path string, snap geminiTestQuotaSnapshot) {
	t.Helper()
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		t.Fatalf("marshal gemini test quota: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatalf("mkdir gemini quota dir: %v", err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		t.Fatalf("write gemini quota: %v", err)
	}
}

func drainRouteAttemptServiceEvents(t *testing.T, ch <-chan ServiceEvent, timeout time.Duration) []ServiceEvent {
	t.Helper()
	var events []ServiceEvent
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return events
			}
			events = append(events, ev)
		case <-timer.C:
			t.Fatalf("timed out waiting for service events")
			return events
		}
	}
}

func finalRouteAttemptServiceData(t *testing.T, events []ServiceEvent) ServiceFinalData {
	t.Helper()
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Type != ServiceEventTypeFinal {
			continue
		}
		var final ServiceFinalData
		if err := json.Unmarshal(events[i].Data, &final); err != nil {
			t.Fatalf("unmarshal final: %v", err)
		}
		return final
	}
	t.Fatalf("final event not found in %v", events)
	return ServiceFinalData{}
}
