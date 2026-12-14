package pi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/easel/fizeau/internal/harnesses"
	"github.com/easel/fizeau/internal/modelcatalog"
)

func TestPiRunnerRejectsNonExplicitFastAndPopulatesDefaultModelFlag(t *testing.T) {
	cache := harnesses.NewModelDiscoveryCache(func(harnessName, source string) (harnesses.ModelDiscoverySnapshot, error) {
		return harnesses.ModelDiscoverySnapshot{
			CapturedAt: time.Now().UTC(),
			Models:     []string{"gemini-2.5-flash", "grok-4.5-fast"},
			Source:     source,
		}, nil
	})

	t.Run("non-explicit fast model rejected before binary execution", func(t *testing.T) {
		r := &Runner{
			Binary:         "/nonexistent/pi-should-not-run",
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
			t.Fatalf("final = %+v, want FastModelRejectedError from pi runner", final)
		}
	})

	t.Run("empty model emits resolved non-fast model flag", func(t *testing.T) {
		args, err := piPortableArgumentsWithDiscovery(cache, defaultBaseArgs, harnesses.ExecuteRequest{
			Prompt: "hello",
		}, "arg")
		if err != nil {
			t.Fatalf("piPortableArgumentsWithDiscovery: %v", err)
		}
		idx := slices.Index(args, "--model")
		if idx < 0 || idx+1 >= len(args) || args[idx+1] == "" {
			t.Fatalf("args = %q, want non-empty --model flag when req.Model is empty", args)
		}
	})

	t.Run("explicit exact fast pin warns and executes", func(t *testing.T) {
		if _, err := exec.LookPath("sh"); err != nil {
			t.Skip("sh not available")
		}
		dir := t.TempDir()
		bin := filepath.Join(dir, "fake-pi")
		if err := os.WriteFile(bin, []byte("#!/bin/sh\nprintf '{\"type\":\"text_end\",\"response\":\"ok\"}\\n'\n"), 0o755); err != nil {
			t.Fatal(err)
		}

		var logBuf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})))
		t.Cleanup(func() { slog.SetDefault(prev) })

		r := &Runner{Binary: bin, DiscoveryCache: cache}
		events, err := r.Execute(context.Background(), harnesses.ExecuteRequest{
			Prompt:          "hello",
			Model:           "grok-4.5-fast",
			ModelProvenance: modelcatalog.ModelProvenanceExplicitUserPin,
			WorkDir:         dir,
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
		if final.Status != "success" {
			t.Fatalf("explicit pin final = %+v, want success", final)
		}
		if !strings.Contains(logBuf.String(), "allowing fast variant model via explicit exact user pin") {
			t.Fatalf("expected warning log for explicit pin, got %q", logBuf.String())
		}
	})
}

func TestPiPortableSettingsRejectsFastDefaultModel(t *testing.T) {
	err := validatePiPortableSettings([]byte(`{"defaultModel":"grok-4.5-fast"}`))
	if !errors.Is(err, harnesses.ErrPortableRuntimeClosureIncomplete) {
		t.Fatalf("error = %v, want ErrPortableRuntimeClosureIncomplete", err)
	}
	var fastErr *modelcatalog.FastModelRejectedError
	if !errors.As(err, &fastErr) {
		t.Fatalf("error = %v, want *modelcatalog.FastModelRejectedError", err)
	}

	if okErr := validatePiPortableSettings([]byte(`{"defaultModel":"gemini-2.5-flash"}`)); okErr != nil {
		t.Fatalf("non-fast defaultModel rejected unexpectedly: %v", okErr)
	}
}
