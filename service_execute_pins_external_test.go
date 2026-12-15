package fizeau_test

import (
	"context"
	"strings"
	"testing"
	"time"

	fizeau "github.com/easel/fizeau"
)

func TestExecuteUnknownHarnessPublicFailure(t *testing.T) {
	result := executeUnknownHarnessPublicFailure(t, "does-not-exist")
	if result.FinalStatus != "failed" || !strings.Contains(result.TerminalError, `unknown harness "does-not-exist"`) {
		t.Fatalf("result = %#v, want unknown-harness final failure", result)
	}
}

func TestExecuteRetiredAgentAliasPublicFailure(t *testing.T) {
	result := executeUnknownHarnessPublicFailure(t, "agent")
	if result.FinalStatus != "failed" || !strings.Contains(result.TerminalError, `unknown harness "agent"`) {
		t.Fatalf("result = %#v, want retired agent alias to remain unknown", result)
	}
}

func TestExecuteUnsupportedReasoningPublicFinalFailure(t *testing.T) {
	svc, err := fizeau.New(fizeau.ServiceOptions{
		ServiceConfig:       &stubServiceConfig{},
		QuotaRefreshContext: canceledPublicRefreshContext(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ch, err := svc.Execute(ctx, fizeau.ServiceExecuteRequest{
		Prompt:    "should not run",
		Harness:   "fiz",
		Reasoning: fizeau.ReasoningMinimal,
	})
	if err != nil {
		t.Fatalf("Execute returned synchronous error: %v", err)
	}
	result, err := fizeau.DrainExecute(ctx, ch)
	if err != nil {
		t.Fatalf("DrainExecute: %v", err)
	}
	if result.FinalStatus != "failed" ||
		!strings.Contains(result.TerminalError, "unsupported reasoning") ||
		!strings.Contains(result.TerminalError, "fiz") {
		t.Fatalf("result = %#v, want unsupported-reasoning final failure for fiz", result)
	}
}

func executeUnknownHarnessPublicFailure(t *testing.T, harness string) *fizeau.DrainExecuteResult {
	t.Helper()
	svc, err := fizeau.New(fizeau.ServiceOptions{
		ServiceConfig:       &stubServiceConfig{},
		QuotaRefreshContext: canceledPublicRefreshContext(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ch, err := svc.Execute(ctx, fizeau.ServiceExecuteRequest{
		Prompt:  "should not run",
		Harness: harness,
		Model:   "model",
	})
	if err != nil {
		t.Fatalf("Execute returned synchronous error: %v", err)
	}
	result, err := fizeau.DrainExecute(ctx, ch)
	if err != nil {
		t.Fatalf("DrainExecute: %v", err)
	}
	return result
}
