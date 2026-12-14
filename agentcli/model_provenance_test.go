package agentcli

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/easel/fizeau"
)

func setupCLIChokePointConfig(t *testing.T, configYAML string) (string, *fizeau.ServiceExecuteRequest, *cliExecutionResult, *error) {
	t.Helper()
	isolateCatalogHome(t)
	t.Setenv("FIZEAU_PROVIDER", "")
	t.Setenv("FIZEAU_BASE_URL", "")
	t.Setenv("FIZEAU_API_KEY", "")
	t.Setenv("FIZEAU_MODEL", "")
	t.Setenv("FIZEAU_SKILLS_DIR", "-")

	workDir := t.TempDir()
	writeRunConfigFixture(t, workDir, configYAML)

	var gotReq fizeau.ServiceExecuteRequest
	var gotRes cliExecutionResult
	var gotErr error

	oldExecute := executeViaServiceFn
	t.Cleanup(func() { executeViaServiceFn = oldExecute })
	executeViaServiceFn = func(ctx context.Context, req fizeau.ServiceExecuteRequest, selection providerSelection, logDir string, serviceConfig fizeau.ServiceConfig) (cliExecutionResult, error) {
		gotReq = req
		res, err := oldExecute(ctx, req, selection, logDir, serviceConfig)
		gotRes = res
		gotErr = err
		return res, err
	}

	return workDir, &gotReq, &gotRes, &gotErr
}

func TestCLIProviderAndBackendDefaultsRefuseFastAtChokePoint(t *testing.T) {
	configYAML := `
providers:
  xai:
    type: openai
    base_url: http://127.0.0.1:1/v1
    api_key: test-key
    model: grok-4.5-fast
    context_window: 131072
    include_by_default: true
backends:
  fast_pool:
    strategy: round_robin
    providers:
      - xai
default_backend: fast_pool
`

	t.Run("provider default", func(t *testing.T) {
		workDir, gotReq, gotRes, gotErr := setupCLIChokePointConfig(t, configYAML)
		var stdout, stderr bytes.Buffer
		code := Run(Options{
			Args:   []string{"--work-dir", workDir, "--provider", "xai", "-p", "hello"},
			Stdout: &stdout,
			Stderr: &stderr,
		})
		if code == 0 {
			t.Fatalf("Run exit = %d, want non-zero when provider default resolves fast model", code)
		}
		if *gotErr != nil {
			t.Fatalf("executeViaService error = %v, want terminal failure result", *gotErr)
		}
		if gotReq.ModelProvenance != fizeau.ModelProvenanceConfigDefault {
			t.Fatalf("ModelProvenance = %q, want %q", gotReq.ModelProvenance, fizeau.ModelProvenanceConfigDefault)
		}
		if gotRes.Status != "failed" {
			t.Fatalf("result = %+v, want failed status when provider default resolves fast model", *gotRes)
		}
	})

	t.Run("provider default via fiz harness hits RunNative choke point", func(t *testing.T) {
		workDir, gotReq, gotRes, gotErr := setupCLIChokePointConfig(t, configYAML)
		var stdout, stderr bytes.Buffer
		code := Run(Options{
			Args:   []string{"--work-dir", workDir, "--harness", "fiz", "--provider", "xai", "-p", "hello"},
			Stdout: &stdout,
			Stderr: &stderr,
		})
		if code == 0 {
			t.Fatalf("Run exit = %d, want non-zero when provider default resolves fast model", code)
		}
		if *gotErr != nil {
			t.Fatalf("executeViaService error = %v, want terminal failure result from RunNative choke point", *gotErr)
		}
		if gotReq.ModelProvenance != fizeau.ModelProvenanceConfigDefault {
			t.Fatalf("ModelProvenance = %q, want %q", gotReq.ModelProvenance, fizeau.ModelProvenanceConfigDefault)
		}
		if gotRes.Status != "failed" ||
			!strings.Contains(gotRes.Error, "refusing fast variant model") ||
			!strings.Contains(gotRes.Error, "grok-4.5-fast") ||
			!strings.Contains(gotRes.Error, "provenance=config_default") {
			t.Fatalf("result = %+v, want FastModelRejectedError from RunNative choke point", *gotRes)
		}
	})

	t.Run("backend default", func(t *testing.T) {
		workDir, gotReq, gotRes, gotErr := setupCLIChokePointConfig(t, configYAML)
		var stdout, stderr bytes.Buffer
		code := Run(Options{
			Args:   []string{"--work-dir", workDir, "-p", "hello"},
			Stdout: &stdout,
			Stderr: &stderr,
		})
		if code == 0 {
			t.Fatalf("Run exit = %d, want non-zero when default_backend resolves fast model", code)
		}
		if *gotErr != nil {
			t.Fatalf("executeViaService error = %v, want terminal failure result", *gotErr)
		}
		if gotReq.ModelProvenance != fizeau.ModelProvenanceConfigDefault {
			t.Fatalf("ModelProvenance = %q, want %q", gotReq.ModelProvenance, fizeau.ModelProvenanceConfigDefault)
		}
		if gotRes.Status != "failed" {
			t.Fatalf("result = %+v, want failed status when default_backend resolves fast model", *gotRes)
		}
	})
}

func TestCLIExplicitFastPinWarnsAtChokePoint(t *testing.T) {
	configYAML := `
providers:
  xai:
    type: openai
    base_url: http://127.0.0.1:1/v1
    api_key: test-key
    model: grok-4.5
    context_window: 131072
    include_by_default: true
default: xai
`
	var logBuf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	workDir, gotReq, gotRes, _ := setupCLIChokePointConfig(t, configYAML)
	var stdout, stderr bytes.Buffer
	_ = Run(Options{
		Args:   []string{"--work-dir", workDir, "--provider", "xai", "--model", "grok-4.5-fast", "-p", "hello"},
		Stdout: &stdout,
		Stderr: &stderr,
	})

	if gotReq.Model != "grok-4.5-fast" || gotReq.ModelProvenance != fizeau.ModelProvenanceExplicitUserPin {
		t.Fatalf("request = (%q, %q), want (grok-4.5-fast, explicit_user_pin)", gotReq.Model, gotReq.ModelProvenance)
	}
	if strings.Contains(gotRes.Error, "refusing fast variant model") {
		t.Fatalf("explicit --model pin should not be rejected by fast-model guard: %+v", *gotRes)
	}
	if !strings.Contains(logBuf.String(), "allowing fast variant model via explicit exact user pin") || !strings.Contains(logBuf.String(), "grok-4.5-fast") {
		t.Fatalf("expected slog warning for explicit --model fast pin, got: %q", logBuf.String())
	}
}
