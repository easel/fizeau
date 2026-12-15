package serviceimpl

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	agentcore "github.com/easel/fizeau/internal/core"
	"github.com/easel/fizeau/internal/harnesses"
	"github.com/easel/fizeau/internal/modelcatalog"
)

type chokepointFakeProvider struct {
	calls int
}

func (p *chokepointFakeProvider) Chat(_ context.Context, _ []agentcore.Message, _ []agentcore.ToolDef, _ agentcore.Options) (agentcore.Response, error) {
	p.calls++
	return agentcore.Response{Content: "ok"}, nil
}

type chokepointFakeHarness struct {
	executeCalls int
	lastExecReq  harnesses.ExecuteRequest
}

func (*chokepointFakeHarness) Info() harnesses.HarnessInfo {
	return harnesses.HarnessInfo{Name: "grok"}
}
func (*chokepointFakeHarness) HealthCheck(context.Context) error { return nil }
func (h *chokepointFakeHarness) Execute(_ context.Context, req harnesses.ExecuteRequest) (<-chan harnesses.Event, error) {
	h.executeCalls++
	h.lastExecReq = req
	ch := make(chan harnesses.Event, 1)
	ch <- harnesses.Event{Type: harnesses.EventTypeFinal, Data: []byte(`{"status":"success"}`)}
	close(ch)
	return ch, nil
}

func loadBundledCatalogForTest(t *testing.T) *modelcatalog.Catalog {
	t.Helper()
	cat, err := modelcatalog.Load(modelcatalog.LoadOptions{})
	if err != nil {
		t.Fatalf("modelcatalog.Load: %v", err)
	}
	return cat
}

func TestRunNativeChokePointFastGuard(t *testing.T) {
	cat := loadBundledCatalogForTest(t)

	for _, tc := range []struct {
		name           string
		reqModel       string
		reqProv        modelcatalog.ModelProvenance
		decModel       string
		decProv        modelcatalog.ModelProvenance
		providerModel  string
		wantRejectedBy modelcatalog.ModelProvenance
	}{
		{
			name:           "bare fiz configured provider default",
			decModel:       "",
			providerModel:  "grok-4.5-fast",
			wantRejectedBy: modelcatalog.ModelProvenanceConfigDefault,
		},
		{
			name:           "config default model",
			reqModel:       "grok-4.5-fast",
			reqProv:        modelcatalog.ModelProvenanceConfigDefault,
			decModel:       "grok-4.5-fast",
			decProv:        modelcatalog.ModelProvenanceConfigDefault,
			wantRejectedBy: modelcatalog.ModelProvenanceConfigDefault,
		},
		{
			name:           "routed fast model",
			decModel:       "grok-4.5-fast",
			decProv:        modelcatalog.ModelProvenanceRouted,
			wantRejectedBy: modelcatalog.ModelProvenanceRouted,
		},
		{
			name:           "fuzzy fast match",
			reqModel:       "grok-4.5",
			reqProv:        modelcatalog.ModelProvenanceExplicitUserPin,
			decModel:       "grok-4.5-fast",
			decProv:        modelcatalog.ModelProvenanceFuzzy,
			wantRejectedBy: modelcatalog.ModelProvenanceFuzzy,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := &chokepointFakeProvider{}
			var gotFinal harnesses.FinalData
			RunNative(context.Background(), NativeRequest{
				Prompt:          "hello",
				Harness:         "fiz",
				Provider:        "xai",
				Model:           tc.reqModel,
				ModelProvenance: tc.reqProv,
				Catalog:         cat,
				WorkDir:         t.TempDir(),
				Decision: NativeDecision{
					Harness:         "fiz",
					Provider:        "xai",
					Model:           tc.decModel,
					ModelProvenance: tc.decProv,
				},
			}, NativeCallbacks{
				ResolveProvider: func(NativeProviderRequest) NativeProviderResolution {
					return NativeProviderResolution{
						Provider: provider,
						Name:     "xai",
						Model:    tc.providerModel,
					}
				},
				Finalize: func(final harnesses.FinalData, _ TerminalOrigin) {
					gotFinal = final
				},
			})

			if provider.calls != 0 {
				t.Fatalf("provider.Chat called %d times, want 0", provider.calls)
			}
			if gotFinal.Status != "failed" {
				t.Fatalf("final status = %q, want failed (err=%q)", gotFinal.Status, gotFinal.Error)
			}
			if !strings.Contains(gotFinal.Error, "refusing fast variant model") ||
				!strings.Contains(gotFinal.Error, "grok-4.5-fast") ||
				!strings.Contains(gotFinal.Error, string(tc.wantRejectedBy)) {
				t.Fatalf("final error = %q, want FastModelRejectedError naming grok-4.5-fast and provenance=%s", gotFinal.Error, tc.wantRejectedBy)
			}
		})
	}

	t.Run("explicit exact pin succeeds with warning", func(t *testing.T) {
		var logBuf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})))
		t.Cleanup(func() { slog.SetDefault(prev) })

		provider := &chokepointFakeProvider{}
		var gotFinal harnesses.FinalData
		RunNative(context.Background(), NativeRequest{
			Prompt:          "hello",
			Harness:         "fiz",
			Provider:        "xai",
			Model:           "grok-4.5-fast",
			ModelProvenance: modelcatalog.ModelProvenanceExplicitUserPin,
			Catalog:         cat,
			WorkDir:         t.TempDir(),
			Decision: NativeDecision{
				Harness:         "fiz",
				Provider:        "xai",
				Model:           "grok-4.5-fast",
				ModelProvenance: modelcatalog.ModelProvenanceExplicitUserPin,
			},
		}, NativeCallbacks{
			ResolveProvider: func(NativeProviderRequest) NativeProviderResolution {
				return NativeProviderResolution{
					Provider: provider,
					Name:     "xai",
					Model:    "grok-4.5-fast",
				}
			},
			Finalize: func(final harnesses.FinalData, _ TerminalOrigin) {
				gotFinal = final
			},
		})

		if provider.calls != 1 {
			t.Fatalf("provider.Chat calls = %d, want 1", provider.calls)
		}
		if gotFinal.Status != "success" {
			t.Fatalf("final status = %q (err=%q), want success", gotFinal.Status, gotFinal.Error)
		}
		if !strings.Contains(logBuf.String(), "allowing fast variant model via explicit exact user pin") || !strings.Contains(logBuf.String(), "grok-4.5-fast") {
			t.Fatalf("expected slog warning for explicit fast pin, got %q", logBuf.String())
		}
	})
}

func TestFuzzyMatchToFastVariantRefusedAtRunNativeChokePoint(t *testing.T) {
	cat := loadBundledCatalogForTest(t)
	in := modelResolutionInputs("grok-4.5-fast")
	constraint, err := ResolveModelConstraint(ModelConstraintRequest{
		Model:      "grok-4.5",
		Provenance: modelcatalog.ModelProvenanceExplicitUserPin,
	}, in, nil)
	var constraintErr *ModelConstraintError
	if !errors.As(err, &constraintErr) || constraintErr.Kind != ModelConstraintErrorNoMatch {
		t.Fatalf("ResolveModelConstraint error = %v, want no-match instead of grok-4.5-fast", err)
	}
	if constraint.Model != "" {
		t.Fatalf("resolved model = %q, want empty", constraint.Model)
	}

	// A fuzzy Fast decision that bypasses resolution is still refused before Chat.
	input := executeRouteTestInput(cat)
	input.Request = ExecuteRouteRequest{
		Model:           "grok-4.5-fast",
		ModelProvenance: modelcatalog.ModelProvenanceFuzzy,
	}
	input.ResolveWithEngine = func(context.Context) (ExecuteRouteDecision, error) {
		return ExecuteRouteDecision{
			Harness:         "fiz",
			Provider:        "xai",
			Model:           "grok-4.5-fast",
			ModelProvenance: modelcatalog.ModelProvenanceFuzzy,
		}, nil
	}
	routeDec, failure := ResolveExecuteRoute(context.Background(), input)
	if failure != nil {
		t.Fatalf("ResolveExecuteRoute unexpected failure: %+v", failure)
	}
	if routeDec.Model != "grok-4.5-fast" || routeDec.ModelProvenance != modelcatalog.ModelProvenanceFuzzy {
		t.Fatalf("route decision = (%q, %q), want (grok-4.5-fast, fuzzy)", routeDec.Model, routeDec.ModelProvenance)
	}

	provider := &chokepointFakeProvider{}
	var gotFinal harnesses.FinalData
	RunNative(context.Background(), NativeRequest{
		Prompt:          "hello",
		Harness:         routeDec.Harness,
		Provider:        routeDec.Provider,
		Model:           "grok-4.5",
		ModelProvenance: modelcatalog.ModelProvenanceExplicitUserPin,
		Catalog:         cat,
		WorkDir:         t.TempDir(),
		Decision: NativeDecision{
			Harness:         routeDec.Harness,
			Provider:        routeDec.Provider,
			Model:           routeDec.Model,
			ModelProvenance: routeDec.ModelProvenance,
		},
	}, NativeCallbacks{
		ResolveProvider: func(NativeProviderRequest) NativeProviderResolution {
			return NativeProviderResolution{Provider: provider, Name: "xai"}
		},
		Finalize: func(final harnesses.FinalData, _ TerminalOrigin) {
			gotFinal = final
		},
	})

	if provider.calls != 0 {
		t.Fatalf("provider.Chat calls = %d, want 0", provider.calls)
	}
	if gotFinal.Status != "failed" || !strings.Contains(gotFinal.Error, "refusing fast variant model") {
		t.Fatalf("final = %+v, want fast-model rejection", gotFinal)
	}
}

func TestRunSubprocessChokePointGrokAliasAndExplicitHarnessExactModel(t *testing.T) {
	cat := loadBundledCatalogForTest(t)

	for _, tc := range []struct {
		name    string
		reqProv modelcatalog.ModelProvenance
		decProv modelcatalog.ModelProvenance
	}{
		{
			name:    "grok family alias resolved to fast variant",
			reqProv: modelcatalog.ModelProvenanceExplicitUserPin,
			decProv: modelcatalog.ModelProvenanceAlias,
		},
		{
			name:    "explicit harness with non-user config default fast model",
			reqProv: modelcatalog.ModelProvenanceConfigDefault,
			decProv: modelcatalog.ModelProvenanceConfigDefault,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &chokepointFakeHarness{}
			var committed harnesses.FinalData
			RunSubprocess(context.Background(), SubprocessRequest{
				Prompt:                   "hello",
				RequestedModel:           "grok-4",
				RequestedModelProvenance: tc.reqProv,
				Catalog:                  cat,
				WorkDir:                  t.TempDir(),
				Decision: ExecuteRunnerDecision{
					Harness:         "grok",
					Provider:        "xai",
					Model:           "grok-4.5-fast",
					ModelProvenance: tc.decProv,
				},
			}, runner, SubprocessCallbacks{
				CommitFinal: func(_ harnesses.Event, final harnesses.FinalData) {
					committed = final
				},
			})

			if runner.executeCalls != 0 {
				t.Fatalf("runner.Execute called %d times, want 0", runner.executeCalls)
			}
			if committed.Status != "failed" || !strings.Contains(committed.Error, "refusing fast variant model") {
				t.Fatalf("committed final = %+v, want fast-model refusal", committed)
			}
		})
	}

	t.Run("explicit harness with explicit exact fast pin warns and executes", func(t *testing.T) {
		var logBuf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})))
		t.Cleanup(func() { slog.SetDefault(prev) })

		runner := &chokepointFakeHarness{}
		var committed harnesses.FinalData
		RunSubprocess(context.Background(), SubprocessRequest{
			Prompt:                   "hello",
			RequestedModel:           "grok-4.5-fast",
			RequestedModelProvenance: modelcatalog.ModelProvenanceExplicitUserPin,
			Catalog:                  cat,
			WorkDir:                  t.TempDir(),
			Decision: ExecuteRunnerDecision{
				Harness:         "grok",
				Provider:        "xai",
				Model:           "grok-4.5-fast",
				ModelProvenance: modelcatalog.ModelProvenanceExplicitUserPin,
			},
		}, runner, SubprocessCallbacks{
			CommitFinal: func(_ harnesses.Event, final harnesses.FinalData) {
				committed = final
			},
		})

		if runner.executeCalls != 1 {
			t.Fatalf("runner.Execute calls = %d, want 1", runner.executeCalls)
		}
		if runner.lastExecReq.Model != "grok-4.5-fast" || runner.lastExecReq.ModelProvenance != modelcatalog.ModelProvenanceExplicitUserPin {
			t.Fatalf("runner request = (%q, %q), want (grok-4.5-fast, explicit_user_pin)", runner.lastExecReq.Model, runner.lastExecReq.ModelProvenance)
		}
		if committed.Status != "success" {
			t.Fatalf("committed final = %+v, want success", committed)
		}
		if !strings.Contains(logBuf.String(), "allowing fast variant model via explicit exact user pin") {
			t.Fatalf("expected warning log for explicit fast pin, got %q", logBuf.String())
		}
	})
}

func TestPrepareRegisteredContinuationChokePointFastGuard(t *testing.T) {
	cat := loadBundledCatalogForTest(t)

	runner, child := &continuationTestRunner{}, &continuationTestChild{}
	runner.child = child
	binding := continuationBinding(t, harnesses.RouteRunnerKey{Harness: "claude-tui", Model: "grok-4.5-fast"}, runner)
	_, err := PrepareRegisteredContinuation(context.Background(), ContinuationDispatchRequest{
		ParentSessionID: "parent-session",
		Route:           binding,
		Request: harnesses.ExecuteRequest{
			Prompt:          "continue",
			SessionID:       "child-session",
			Model:           "grok-4.5-fast",
			ModelProvenance: modelcatalog.ModelProvenanceRouted,
		},
		Child:   child,
		Catalog: cat,
	})
	if runner.prepareCalls != 0 {
		t.Fatalf("runner.PrepareContinuation called %d times, want 0", runner.prepareCalls)
	}
	var rejected *modelcatalog.FastModelRejectedError
	if !errors.As(err, &rejected) {
		t.Fatalf("err = %v, want *modelcatalog.FastModelRejectedError", err)
	}
	if rejected.Model != "grok-4.5-fast" || rejected.Provenance != modelcatalog.ModelProvenanceRouted {
		t.Fatalf("rejected = %+v, want (grok-4.5-fast, routed)", rejected)
	}

	// Explicit provenance without a matching requested identity must also fail.
	_, missingReqErr := PrepareRegisteredContinuation(context.Background(), ContinuationDispatchRequest{
		ParentSessionID: "parent-session",
		Route:           binding,
		Request: harnesses.ExecuteRequest{
			Prompt:          "continue",
			SessionID:       "child-session",
			Model:           "grok-4.5-fast",
			ModelProvenance: modelcatalog.ModelProvenanceExplicitUserPin,
		},
		Child:   child,
		Catalog: cat,
	})
	if !errors.As(missingReqErr, &rejected) {
		t.Fatalf("missing requested identity err = %v, want *modelcatalog.FastModelRejectedError", missingReqErr)
	}

	var logBuf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	prepared, err := PrepareRegisteredContinuation(context.Background(), ContinuationDispatchRequest{
		ParentSessionID: "parent-session",
		Route:           binding,
		Request: harnesses.ExecuteRequest{
			Prompt:          "continue",
			SessionID:       "child-session",
			Model:           "grok-4.5-fast",
			ModelProvenance: modelcatalog.ModelProvenanceExplicitUserPin,
		},
		RequestedModel:           "grok-4.5-fast",
		RequestedModelProvenance: modelcatalog.ModelProvenanceExplicitUserPin,
		Child:                    child,
		Catalog:                  cat,
	})
	if err != nil {
		t.Fatalf("explicit fast pin PrepareRegisteredContinuation failed: %v", err)
	}
	if prepared == nil || runner.prepareCalls != 1 {
		t.Fatalf("prepared=%v prepareCalls=%d, want non-nil and 1", prepared, runner.prepareCalls)
	}
	if !strings.Contains(logBuf.String(), "allowing fast variant model via explicit exact user pin") {
		t.Fatalf("expected warning log for explicit fast pin, got %q", logBuf.String())
	}
}

func TestNativeRouteProviderChatRechecksCandidateThroughResolveConcreteModel(t *testing.T) {
	cat := loadBundledCatalogForTest(t)

	t.Run("candidate switching model to fast variant is refused before provider Chat", func(t *testing.T) {
		provider := &chokepointFakeProvider{}
		var gotFinal harnesses.FinalData
		RunNative(context.Background(), NativeRequest{
			Prompt:          "hello",
			Harness:         "fiz",
			Provider:        "xai",
			Model:           "grok-4.5",
			ModelProvenance: modelcatalog.ModelProvenanceExplicitUserPin,
			Catalog:         cat,
			WorkDir:         t.TempDir(),
			Decision: NativeDecision{
				Harness:         "fiz",
				Provider:        "xai",
				Model:           "grok-4.5",
				ModelProvenance: modelcatalog.ModelProvenanceExplicitUserPin,
				Candidates: []NativeRouteCandidate{{
					Provider: "xai",
					Model:    "grok-4.5-fast",
					Eligible: true,
				}},
			},
		}, NativeCallbacks{
			ResolveProvider: func(NativeProviderRequest) NativeProviderResolution {
				return NativeProviderResolution{Provider: provider, Name: "xai", Model: "grok-4.5"}
			},
			Finalize: func(final harnesses.FinalData, _ TerminalOrigin) {
				gotFinal = final
			},
		})

		if provider.calls != 0 {
			t.Fatalf("provider.Chat called %d times, want 0", provider.calls)
		}
		if gotFinal.Status != "failed" ||
			!strings.Contains(gotFinal.Error, "refusing fast variant model") ||
			!strings.Contains(gotFinal.Error, "grok-4.5-fast") {
			t.Fatalf("final = %+v, want FastModelRejectedError when candidate switches to fast variant", gotFinal)
		}
	})

	t.Run("candidate with empty model falling back to fast provider default is refused before Chat", func(t *testing.T) {
		provider := &chokepointFakeProvider{}
		var gotFinal harnesses.FinalData
		RunNative(context.Background(), NativeRequest{
			Prompt:          "hello",
			Harness:         "fiz",
			Provider:        "xai",
			Model:           "grok-4.5",
			ModelProvenance: modelcatalog.ModelProvenanceExplicitUserPin,
			Catalog:         cat,
			WorkDir:         t.TempDir(),
			Decision: NativeDecision{
				Harness:         "fiz",
				Provider:        "xai",
				Model:           "grok-4.5",
				ModelProvenance: modelcatalog.ModelProvenanceExplicitUserPin,
				Candidates: []NativeRouteCandidate{{
					Provider: "xai",
					Model:    "",
					Eligible: true,
				}},
			},
		}, NativeCallbacks{
			ResolveProvider: func(req NativeProviderRequest) NativeProviderResolution {
				model := "grok-4.5"
				if req.Model == "" {
					model = "grok-4.5-fast"
				}
				return NativeProviderResolution{Provider: provider, Name: "xai", Model: model}
			},
			Finalize: func(final harnesses.FinalData, _ TerminalOrigin) {
				gotFinal = final
			},
		})

		if provider.calls != 0 {
			t.Fatalf("provider.Chat called %d times, want 0", provider.calls)
		}
		if gotFinal.Status != "failed" ||
			!strings.Contains(gotFinal.Error, "refusing fast variant model") ||
			!strings.Contains(gotFinal.Error, "grok-4.5-fast") {
			t.Fatalf("final = %+v, want FastModelRejectedError when candidate falls back to fast default", gotFinal)
		}
	})
}
