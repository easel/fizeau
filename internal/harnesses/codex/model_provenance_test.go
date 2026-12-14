package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/easel/fizeau/internal/harnesses"
	"github.com/easel/fizeau/internal/modelcatalog"
)

func TestCodexRunnerRejectsNonExplicitFastAndForwardsExplicitPin(t *testing.T) {
	cache := harnesses.NewModelDiscoveryCache(func(harnessName, source string) (harnesses.ModelDiscoverySnapshot, error) {
		return harnesses.ModelDiscoverySnapshot{
			CapturedAt: time.Now().UTC(),
			Models:     []string{"gpt-5.4", "grok-4.5-fast"},
			Source:     source,
		}, nil
	})

	r := &Runner{
		Binary:         "/nonexistent/codex-should-not-run",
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
		t.Fatalf("final = %+v, want FastModelRejectedError from codex runner", final)
	}

	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}
	dir := t.TempDir()
	script := `#!/bin/sh
printf '{"type":"output","item":{"type":"agent_message","text":"ok"}}\n'
`
	bin := filepath.Join(dir, "fake-codex")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	r.Binary = bin
	events, err = r.Execute(context.Background(), harnesses.ExecuteRequest{
		Prompt:          "hello",
		Model:           "grok-4.5-fast",
		ModelProvenance: modelcatalog.ModelProvenanceExplicitUserPin,
		WorkDir:         dir,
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
	if final.Status != "success" {
		t.Fatalf("explicit pin final = %+v, want success", final)
	}
	if !strings.Contains(logBuf.String(), "allowing fast variant model via explicit exact user pin") {
		t.Fatalf("expected warning log for explicit pin, got %q", logBuf.String())
	}
}
