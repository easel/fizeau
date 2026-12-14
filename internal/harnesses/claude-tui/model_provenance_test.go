package claudetui_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/easel/fizeau/internal/harnesses"
	claudetui "github.com/easel/fizeau/internal/harnesses/claude-tui"
	"github.com/easel/fizeau/internal/modelcatalog"
	"github.com/easel/fizeau/internal/pty/session"
)

func TestClaudeTUIRunnerProvenanceAndDefaultModelFlag(t *testing.T) {
	cache := harnesses.NewModelDiscoveryCache(func(harnessName, source string) (harnesses.ModelDiscoverySnapshot, error) {
		return harnesses.ModelDiscoverySnapshot{
			CapturedAt: time.Now().UTC(),
			Models:     []string{"claude-sonnet-4-6", "grok-4.5-fast"},
			Source:     source,
		}, nil
	})

	t.Run("non-explicit fast model rejected before binary resolution", func(t *testing.T) {
		h := &claudetui.Harness{
			Binary:         "/nonexistent/claude-tui-should-not-run",
			DiscoveryCache: cache,
		}
		events, err := h.Execute(context.Background(), harnesses.ExecuteRequest{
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
		if final.Status != "error" || !strings.Contains(final.Error, "refusing fast variant model") {
			t.Fatalf("final = %+v, want FastModelRejectedError from claude-tui runner", final)
		}
	})

	t.Run("empty model emits resolved non-fast model flag", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		command := filepath.Join(t.TempDir(), "claude")
		if err := os.WriteFile(command, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		var gotArgs []string
		restore := harnesses.RegisterPTYSessionStarterForTest("claude-tui", command, func(
			_ context.Context, _ string, args []string, _ string, _ []string, _ session.Size, _ ...session.Option,
		) (*session.Session, error) {
			gotArgs = append([]string(nil), args...)
			return nil, errors.New("stop before pty launch")
		})
		t.Cleanup(restore)

		h := &claudetui.Harness{Binary: command, DiscoveryCache: cache}
		events, err := h.Execute(context.Background(), harnesses.ExecuteRequest{
			Prompt:  "hello",
			WorkDir: t.TempDir(),
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		for range events {
		}
		idx := slices.Index(gotArgs, "--model")
		if idx < 0 || idx+1 >= len(gotArgs) || gotArgs[idx+1] == "" {
			t.Fatalf("args = %q, want non-empty --model flag when req.Model is empty", gotArgs)
		}
	})

	t.Run("explicit exact fast pin warns and forwards model flag", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		command := filepath.Join(t.TempDir(), "claude")
		if err := os.WriteFile(command, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		var gotArgs []string
		restore := harnesses.RegisterPTYSessionStarterForTest("claude-tui", command, func(
			_ context.Context, _ string, args []string, _ string, _ []string, _ session.Size, _ ...session.Option,
		) (*session.Session, error) {
			gotArgs = append([]string(nil), args...)
			return nil, errors.New("stop before pty launch")
		})
		t.Cleanup(restore)

		var logBuf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})))
		t.Cleanup(func() { slog.SetDefault(prev) })

		h := &claudetui.Harness{Binary: command, DiscoveryCache: cache}
		events, err := h.Execute(context.Background(), harnesses.ExecuteRequest{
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
		idx := slices.Index(gotArgs, "--model")
		if idx < 0 || idx+1 >= len(gotArgs) || gotArgs[idx+1] != "grok-4.5-fast" {
			t.Fatalf("args = %q, want --model grok-4.5-fast", gotArgs)
		}
		if !strings.Contains(logBuf.String(), "allowing fast variant model via explicit exact user pin") {
			t.Fatalf("expected warning log for explicit pin, got %q", logBuf.String())
		}
	})
}
