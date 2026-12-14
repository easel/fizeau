package gemini

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/easel/fizeau/internal/harnesses"
	"github.com/easel/fizeau/internal/modelcatalog"
)

func TestGeminiRunnerRejectsNonExplicitFastAndPopulatesDefaultModelFlag(t *testing.T) {
	cache := harnesses.NewModelDiscoveryCache(func(harnessName, source string) (harnesses.ModelDiscoverySnapshot, error) {
		return harnesses.ModelDiscoverySnapshot{
			CapturedAt: time.Now().UTC(),
			Models:     []string{"gemini-2.5-flash", "grok-4.5-fast"},
			Source:     source,
		}, nil
	})

	t.Run("non-explicit fast model rejected before binary execution", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		r := &Runner{
			Binary:         "/nonexistent/gemini-should-not-run",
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
			t.Fatalf("final = %+v, want FastModelRejectedError from gemini runner", final)
		}
	})

	t.Run("empty model emits resolved non-fast model flag", func(t *testing.T) {
		args, err := geminiPortableArgumentsWithDiscovery(cache, []string{"--output-format", "stream-json"}, harnesses.ExecuteRequest{
			Prompt: "hello",
		}, "arg")
		if err != nil {
			t.Fatalf("geminiPortableArgumentsWithDiscovery: %v", err)
		}
		idx := slices.Index(args, "-m")
		if idx < 0 || idx+1 >= len(args) || args[idx+1] == "" {
			t.Fatalf("args = %q, want non-empty -m flag when req.Model is empty", args)
		}
	})

	t.Run("explicit exact fast pin warns and executes", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		capture := newGeminiScriptCapture(t)

		var logBuf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})))
		t.Cleanup(func() { slog.SetDefault(prev) })

		r := &Runner{Binary: capture.binary, DiscoveryCache: cache}
		events, err := r.Execute(context.Background(), harnesses.ExecuteRequest{
			Prompt:          "hello",
			Model:           "grok-4.5-fast",
			ModelProvenance: modelcatalog.ModelProvenanceExplicitUserPin,
			WorkDir:         t.TempDir(),
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		for range events {
		}
		captured := capture.read(t)
		idx := slices.Index(captured.Args, "-m")
		if idx < 0 || idx+1 >= len(captured.Args) || captured.Args[idx+1] != "grok-4.5-fast" {
			t.Fatalf("captured args = %q, want -m grok-4.5-fast", captured.Args)
		}
		if !strings.Contains(logBuf.String(), "allowing fast variant model via explicit exact user pin") {
			t.Fatalf("expected warning log for explicit pin, got %q", logBuf.String())
		}
	})
}
