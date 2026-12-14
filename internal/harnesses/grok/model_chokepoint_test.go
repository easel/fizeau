package grok

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/easel/fizeau/internal/harnesses"
	"github.com/easel/fizeau/internal/modelcatalog"
)

func TestGrokFamilyAliasRejectsFastAtChokePoint(t *testing.T) {
	fastOnly := harnesses.ModelDiscoverySnapshot{
		CapturedAt: time.Now().UTC(),
		Models:     []string{"grok-4.5-fast", "grok-4-fast"},
		Source:     harnesses.EmbeddedDiscoverySource,
	}
	r := &Runner{}
	if resolved, err := r.ResolveModelAlias("grok-4", fastOnly); !errors.Is(err, harnesses.ErrAliasNotResolvable) {
		t.Fatalf("ResolveModelAlias(grok-4) = (%q, %v), want ErrAliasNotResolvable when only fast variants exist", resolved, err)
	}

	// Runner-level Execute choke point must also reject an alias-resolved Fast
	// default rather than running a subprocess with grok-4.5-fast.
	cache := harnesses.NewModelDiscoveryCache(func(harnessName, source string) (harnesses.ModelDiscoverySnapshot, error) {
		return harnesses.ModelDiscoverySnapshot{
			CapturedAt: time.Now().UTC(),
			Models:     []string{"grok-4.5-fast"},
			Source:     source,
		}, nil
	})
	runner := &Runner{
		Binary:         "/nonexistent/grok-should-not-run",
		DiscoveryCache: cache,
	}
	events, err := runner.Execute(context.Background(), harnesses.ExecuteRequest{
		Prompt:          "hello",
		Model:           "grok-4.5-fast",
		ModelProvenance: modelcatalog.ModelProvenanceAlias,
		WorkDir:         t.TempDir(),
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	var gotFinal harnesses.FinalData
	for ev := range events {
		if ev.Type == harnesses.EventTypeFinal {
			if err := json.Unmarshal(ev.Data, &gotFinal); err != nil {
				t.Fatalf("unmarshal final: %v", err)
			}
		}
	}
	if gotFinal.Status != "failed" ||
		!strings.Contains(gotFinal.Error, "refusing fast variant model") ||
		!strings.Contains(gotFinal.Error, "grok-4.5-fast") {
		t.Fatalf("runner final = %+v, want FastModelRejectedError at runner choke point", gotFinal)
	}
}

func TestGrokRunnerExplicitFastPinAllowsWithWarning(t *testing.T) {
	var logBuf bytes.Buffer
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prevLogger) })

	res := harnesses.ResolveRunnerModelWithProvenance(nil, "grok", modelcatalog.SurfaceGrok, "grok-4.5-fast", modelcatalog.ModelProvenanceExplicitUserPin, fallbackDefaultModel)
	if res.Error != "" {
		t.Fatalf("ResolveRunnerModelWithProvenance unexpected error: %s", res.Error)
	}
	if res.ResolvedModel != "grok-4.5-fast" {
		t.Fatalf("ResolvedModel = %q, want grok-4.5-fast", res.ResolvedModel)
	}
	if !strings.Contains(logBuf.String(), "allowing fast variant model via explicit exact user pin") || !strings.Contains(logBuf.String(), "grok-4.5-fast") {
		t.Fatalf("expected warning log for explicit fast pin, got: %q", logBuf.String())
	}
}
