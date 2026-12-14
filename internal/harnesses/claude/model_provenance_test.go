package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	agentcore "github.com/easel/fizeau/internal/core"
	"github.com/easel/fizeau/internal/harnesses"
	"github.com/easel/fizeau/internal/modelcatalog"
)

func TestClaudeRunnerRejectsNonExplicitFastAndForwardsExplicitPin(t *testing.T) {
	cache := harnesses.NewModelDiscoveryCache(func(harnessName, source string) (harnesses.ModelDiscoverySnapshot, error) {
		return harnesses.ModelDiscoverySnapshot{
			CapturedAt: time.Now().UTC(),
			Models:     []string{"claude-sonnet-4-6", "grok-4.5-fast"},
			Source:     source,
		}, nil
	})

	t.Run("subprocess path returns resolver error without executing binary", func(t *testing.T) {
		r := &Runner{
			Binary:         "/nonexistent/claude-should-not-run",
			DiscoveryCache: cache,
		}
		events, err := r.Execute(context.Background(), harnesses.ExecuteRequest{
			Prompt:          "hello",
			Model:           "grok-4.5-fast",
			ModelProvenance: modelcatalog.ModelProvenanceConfigDefault,
			WorkDir:         t.TempDir(),
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		var final harnesses.FinalData
		for ev := range events {
			if ev.Type == harnesses.EventTypeFinal {
				if err := json.Unmarshal(ev.Data, &final); err != nil {
					t.Fatalf("unmarshal final: %v", err)
				}
			}
		}
		if final.Status != "failed" || !strings.Contains(final.Error, "refusing fast variant model") {
			t.Fatalf("final = %+v, want resolver error from claude subprocess runner", final)
		}
	})

	t.Run("native path rejects non-explicit fast model and allows explicit pin with warning", func(t *testing.T) {
		provider := &fakeStreamProvider{
			turns: [][]agentcore.StreamDelta{{
				{Content: "ok", Done: true},
			}},
		}
		r := &Runner{
			NativeMode:     true,
			NativeProvider: provider,
			DiscoveryCache: cache,
		}
		events, err := r.Execute(context.Background(), harnesses.ExecuteRequest{
			Prompt:          "hello",
			Model:           "grok-4.5-fast",
			ModelProvenance: modelcatalog.ModelProvenanceRouted,
			WorkDir:         t.TempDir(),
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		var final harnesses.FinalData
		for ev := range events {
			if ev.Type == harnesses.EventTypeFinal {
				if err := json.Unmarshal(ev.Data, &final); err != nil {
					t.Fatalf("unmarshal final: %v", err)
				}
			}
		}
		if provider.callCount != 0 {
			t.Fatalf("NativeProvider.ChatStream called %d times, want 0", provider.callCount)
		}
		if final.Status != "failed" || !strings.Contains(final.Error, "refusing fast variant model") {
			t.Fatalf("final = %+v, want FastModelRejectedError from claude native runner", final)
		}

		var logBuf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})))
		t.Cleanup(func() { slog.SetDefault(prev) })

		events, err = r.Execute(context.Background(), harnesses.ExecuteRequest{
			Prompt:          "hello",
			Model:           "grok-4.5-fast",
			ModelProvenance: modelcatalog.ModelProvenanceExplicitUserPin,
			WorkDir:         t.TempDir(),
		})
		if err != nil {
			t.Fatalf("Execute explicit pin: %v", err)
		}
		final = harnesses.FinalData{}
		for ev := range events {
			if ev.Type == harnesses.EventTypeFinal {
				if err := json.Unmarshal(ev.Data, &final); err != nil {
					t.Fatalf("unmarshal final: %v", err)
				}
			}
		}
		if final.Status != "success" || provider.callCount != 1 {
			t.Fatalf("explicit pin final=%+v callCount=%d, want success/1", final, provider.callCount)
		}
		if !strings.Contains(logBuf.String(), "allowing fast variant model via explicit exact user pin") {
			t.Fatalf("expected warning log for explicit pin, got %q", logBuf.String())
		}
	})
}
