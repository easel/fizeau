package fizeau_test

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	fizeau "github.com/easel/fizeau"
)

type fastGuardTestServiceConfig struct {
	defaultName string
	entries     map[string]fizeau.ServiceProviderEntry
	workDir     string
	logDir      string
}

func (c *fastGuardTestServiceConfig) ProviderNames() []string {
	out := make([]string, 0, len(c.entries))
	if c.defaultName != "" {
		if _, ok := c.entries[c.defaultName]; ok {
			out = append(out, c.defaultName)
		}
	}
	for name := range c.entries {
		if name != c.defaultName {
			out = append(out, name)
		}
	}
	return out
}

func (c *fastGuardTestServiceConfig) DefaultProviderName() string { return c.defaultName }

func (c *fastGuardTestServiceConfig) Provider(name string) (fizeau.ServiceProviderEntry, bool) {
	e, ok := c.entries[name]
	return e, ok
}

func (c *fastGuardTestServiceConfig) HealthCooldown() time.Duration { return 0 }
func (c *fastGuardTestServiceConfig) WorkDir() string               { return c.workDir }
func (c *fastGuardTestServiceConfig) SessionLogDir() string         { return c.logDir }

func newFastGuardTestService(t *testing.T, defaultModel string) fizeau.FizeauService {
	t.Helper()
	cfg := &fastGuardTestServiceConfig{
		defaultName: "xai",
		workDir:     t.TempDir(),
		logDir:      t.TempDir(),
		entries: map[string]fizeau.ServiceProviderEntry{
			"xai": {
				Type:                "openai",
				BaseURL:             "http://127.0.0.1:1/v1",
				APIKey:              "test-key",
				Model:               defaultModel,
				IncludeByDefault:    true,
				IncludeByDefaultSet: true,
			},
		},
	}
	svc, err := fizeau.New(fizeau.ServiceOptions{
		ServiceConfig:       cfg,
		QuotaRefreshContext: canceledPublicRefreshContext(),
	})
	if err != nil {
		t.Fatalf("fizeau.New: %v", err)
	}
	return svc
}

func executeAndDrainPublic(t *testing.T, svc fizeau.FizeauService, req fizeau.ServiceExecuteRequest) *fizeau.DrainExecuteResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ch, err := svc.Execute(ctx, req)
	if err != nil {
		t.Fatalf("Execute synchronous error: %v", err)
	}
	res, err := fizeau.DrainExecute(ctx, ch)
	if err != nil {
		t.Fatalf("DrainExecute: %v", err)
	}
	return res
}

func TestExecuteChokePointBareFizAndLibraryCaller(t *testing.T) {
	svc := newFastGuardTestService(t, "grok-4.5-fast")

	t.Run("bare fiz default", func(t *testing.T) {
		res := executeAndDrainPublic(t, svc, fizeau.ServiceExecuteRequest{
			Prompt:  "hello",
			Harness: "fiz",
		})
		if res.FinalStatus != "failed" ||
			!strings.Contains(res.TerminalError, "refusing fast variant model") ||
			!strings.Contains(res.TerminalError, "grok-4.5-fast") {
			t.Fatalf("result = %#v, want FastModelRejectedError for bare fiz default", res)
		}
	})

	t.Run("library caller non-explicit fast model rejected at choke point", func(t *testing.T) {
		res := executeAndDrainPublic(t, svc, fizeau.ServiceExecuteRequest{
			Prompt:          "hello",
			Provider:        "xai",
			Model:           "grok-4.5-fast",
			ModelProvenance: fizeau.ModelProvenanceConfigDefault,
		})
		if res.FinalStatus != "failed" ||
			!strings.Contains(res.TerminalError, "refusing fast variant model") ||
			!strings.Contains(res.TerminalError, "grok-4.5-fast") ||
			!strings.Contains(res.TerminalError, "provenance=config_default") {
			t.Fatalf("result = %#v, want FastModelRejectedError for library caller non-explicit fast model", res)
		}
	})

	t.Run("library caller explicit model pin warns", func(t *testing.T) {
		var logBuf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})))
		t.Cleanup(func() { slog.SetDefault(prev) })

		res := executeAndDrainPublic(t, svc, fizeau.ServiceExecuteRequest{
			Prompt:   "hello",
			Provider: "xai",
			Model:    "grok-4.5-fast",
		})
		if strings.Contains(res.TerminalError, "refusing fast variant model") {
			t.Fatalf("explicit library pin should not be refused at fast guard: %#v", res)
		}
		if !strings.Contains(logBuf.String(), "allowing fast variant model via explicit exact user pin") || !strings.Contains(logBuf.String(), "grok-4.5-fast") {
			t.Fatalf("expected slog warning for explicit library pin, got: %q", logBuf.String())
		}
	})
}

func TestExecuteChokePointFuzzyMatchFastRefused(t *testing.T) {
	svc := newFastGuardTestService(t, "grok-4.5-fast")
	res := executeAndDrainPublic(t, svc, fizeau.ServiceExecuteRequest{
		Prompt:   "hello",
		Provider: "xai",
		Model:    "grok-4.5-fas",
	})
	if res.FinalStatus != "failed" ||
		!strings.Contains(res.TerminalError, "refusing fast variant model") ||
		!strings.Contains(res.TerminalError, "grok-4.5-fast") ||
		!strings.Contains(res.TerminalError, "provenance=fuzzy") {
		t.Fatalf("result = %#v, want FastModelRejectedError for fuzzy match", res)
	}
}

func TestExecuteChokePointExplicitHarnessExactModel(t *testing.T) {
	svc := newFastGuardTestService(t, "grok-4.5")

	t.Run("non-explicit provenance refused", func(t *testing.T) {
		res := executeAndDrainPublic(t, svc, fizeau.ServiceExecuteRequest{
			Prompt:          "hello",
			Harness:         "opencode",
			Provider:        "xai",
			Model:           "grok-4.5-fast",
			ModelProvenance: fizeau.ModelProvenanceConfigDefault,
		})
		if res.FinalStatus != "failed" ||
			!strings.Contains(res.TerminalError, "refusing fast variant model") ||
			!strings.Contains(res.TerminalError, "grok-4.5-fast") {
			t.Fatalf("result = %#v, want FastModelRejectedError for explicit harness with config_default provenance", res)
		}
	})

	t.Run("explicit exact pin logs warning", func(t *testing.T) {
		var logBuf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})))
		t.Cleanup(func() { slog.SetDefault(prev) })

		res := executeAndDrainPublic(t, svc, fizeau.ServiceExecuteRequest{
			Prompt:   "hello",
			Harness:  "opencode",
			Provider: "xai",
			Model:    "grok-4.5-fast",
		})
		if strings.Contains(res.TerminalError, "refusing fast variant model") {
			t.Fatalf("explicit harness + exact pin should not be refused: %#v", res)
		}
		if !strings.Contains(logBuf.String(), "allowing fast variant model via explicit exact user pin") || !strings.Contains(logBuf.String(), "grok-4.5-fast") {
			t.Fatalf("expected slog warning for explicit harness+model fast pin, got: %q", logBuf.String())
		}
	})
}
