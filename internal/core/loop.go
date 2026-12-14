package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/easel/fizeau/internal/reasoning"
	"github.com/easel/fizeau/telemetry"
)

// Run executes the internal agent loop: send prompt, process tool calls, repeat
// until the model produces a final text response or limits are reached.
func Run(ctx context.Context, req Request) (Result, error) {
	start := time.Now()
	const maxProviderAttempts = 5

	sessionID := fmt.Sprintf("s-%d", start.UnixNano())
	result := Result{
		SessionID:        sessionID,
		SelectedProvider: req.SelectedProvider,
		SelectedRoute:    req.SelectedRoute,
		RequestedModel:   req.RequestedModel,
		ResolvedModel:    req.ResolvedModel,
		Reasoning:        req.Reasoning,
		ReasoningIntent:  req.Reasoning,
		CostCapUSD:       req.CostCapUSD,
		FinalCostSource:  SessionCostSourceUnknown,
	}
	workingContextWindow, contextWindowErr := ResolveWorkingContextWindow(req.SelectedContextWindow, req.CompactionContextWindow)
	if contextWindowErr != nil {
		result.Status = StatusError
		result.Error = contextWindowErr
		return result, result.Error
	}
	capacity := newContextCapacityController(workingContextWindow, req.InitialCapacityAttempts)
	result.CapacityAttempts = capacity.attempts
	if req.MaxTokens < 0 {
		result.Status = StatusError
		result.Error = fmt.Errorf("agent: max_tokens must be non-negative: %d", req.MaxTokens)
		return result, result.Error
	}

	if req.Provider == nil {
		return result, fmt.Errorf("agent: provider is required")
	}
	runtimeTelemetry := req.Telemetry
	if runtimeTelemetry == nil {
		runtimeTelemetry = telemetry.NewNoop()
	}
	defer runtimeTelemetry.Shutdown(context.Background())
	rootCtx, rootSpan := runtimeTelemetry.StartInvokeAgent(ctx, telemetry.InvokeAgentSpan{
		HarnessName:    telemetry.ServiceName,
		SessionID:      sessionID,
		ConversationID: sessionID,
		AgentName:      telemetry.ProductName,
	})
	ctx = rootCtx
	chatMetricsRecorder, _ := runtimeTelemetry.(telemetry.ChatMetricsRecorder)
	sessionCostObserved := false
	sessionCostKnown := true
	sessionCostTotalUSD := 0.0
	sessionCostSource := ""
	sessionCostCurrency := ""
	sessionCostPricingRef := ""
	sessionCostStable := true
	defer func() {
		applyRoutingReport(req.Provider, &result)
		applyRoutingSpanAttributes(rootSpan, result)
		applySessionCostAttributes(rootSpan, sessionCostObserved, sessionCostKnown, sessionCostSource, sessionCostTotalUSD, sessionCostCurrency, sessionCostPricingRef, sessionCostStable)
		if result.Error != nil {
			recordSpanError(rootSpan, result.Error)
		}
		rootSpan.End()
	}()

	// Build tool definitions for the provider
	toolDefs := make([]ToolDef, len(req.Tools))
	toolMap := make(map[string]Tool, len(req.Tools))
	for i, t := range req.Tools {
		toolDefs[i] = ToolDef{
			Name:        t.Name(),
			Description: t.Description(),
			Parameters:  t.Schema(),
		}
		toolMap[t.Name()] = t
	}

	// Build initial conversation
	messages := append([]Message(nil), req.History...)
	messages = append(messages, Message{Role: RoleUser, Content: req.Prompt})
	snapshotMessages := func() {
		result.Messages = append([]Message(nil), messages...)
	}

	// Emit session start
	sessionProvider, sessionModel := sessionStartIdentity(req.Provider)
	chatProviderSystem, chatServerAddress, chatServerPort := chatStartIdentity(req.Provider)
	emitCallback(req.Callback, Event{
		SessionID: sessionID,
		Seq:       0,
		Type:      EventSessionStart,
		Timestamp: time.Now().UTC(),
		Data: mustMarshal(map[string]any{
			"provider":          sessionProvider,
			"model":             sessionModel,
			"selected_provider": req.SelectedProvider,
			"selected_route":    req.SelectedRoute,
			"requested_model":   req.RequestedModel,
			"resolved_model":    req.ResolvedModel,
			"reasoning":         req.Reasoning,
			"reasoning_intent":  req.Reasoning,
			"work_dir":          req.WorkDir,
			"prompt":            req.Prompt,
			"system_prompt":     req.SystemPrompt,
			"max_iterations":    req.MaxIterations,
			"metadata":          req.Metadata,
		}),
	})

	seq := 1
	opts := Options{
		Temperature:       req.Temperature,
		TopP:              req.TopP,
		TopK:              req.TopK,
		MinP:              req.MinP,
		RepetitionPenalty: req.RepetitionPenalty,
		Seed:              req.Seed,
		SamplingSource:    req.SamplingSource,
		MaxTokens:         req.MaxTokens,
		Reasoning:         req.Reasoning,
		CachePolicy:       req.CachePolicy,
	}

	// Tool-call loop detection: abort when the same fingerprint (byte-
	// identical tool name + arguments) repeats consecutively this many
	// times. The detector catches genuinely stuck models that re-emit
	// identical Python snippets, recreate the same TODO id, re-read the
	// same file expecting different output, etc.
	//
	// Tuned to 5 after observing TB-2.1 sweeps: at limit=3 the detector
	// killed ~30% of vidar (oMLX 8-bit Qwen) trials, including cases
	// where the model was stuttering but plausibly recoverable. At
	// limit=5 the model still gets killed when truly stuck (5 byte-
	// identical calls is unmistakable) while cheaper momentary repetitions
	// don't poison the cell. The cost in wasted wall time on confirmed-
	// stuck cells is small (each extra repeat is one llm round-trip).
	const toolCallLoopLimit = 5
	var lastToolCallFingerprint string
	consecutiveToolCallCount := 0
	toolCallLoopPivotCount := 0

	// Per-run cost cap state (FEAT-005 §26-29 / AC-FEAT-005-07). Zero or
	// negative req.CostCapUSD disables the gate. lastTurnKnownCostUSD is the
	// most recent turn's known cost — used as a conservative projection for
	// the next turn so the cap fires *before* the first turn that would
	// exceed the cap, not after. anyUnknownCostObserved is set when at least
	// one turn returned an unknown cost: per spec §28 the cap cannot fire in
	// that case (the run proceeds), but we surface a warning so operators can
	// see why the cap was inert.
	var (
		lastTurnKnownCostUSD   float64
		anyUnknownCostObserved bool
	)

	// Planning turn: one no-tool LLM call before the main loop. Failure is
	// non-fatal — the run continues without a plan.
	if req.PlanningMode {
		planMessages := make([]Message, 0, 2)
		if req.SystemPrompt != "" {
			planMessages = append(planMessages, Message{Role: RoleSystem, Content: req.SystemPrompt})
		}
		planMessages = append(planMessages, Message{Role: RoleUser, Content: planningPromptFor(req.Prompt)})
		planCapacity := capacity.preflight(ContextCapacityCallPlanning, 0, planMessages, nil, opts)
		if planCapacity.Event != nil {
			emitCallback(req.Callback, Event{
				SessionID: sessionID,
				Seq:       seq,
				Type:      EventContextCapacity,
				Timestamp: time.Now().UTC(),
				Data:      mustMarshal(planCapacity.Event),
			})
			seq++
		}
		if planCapacity.Event == nil || planCapacity.Event.Action != ContextCapacityActionPlanningSkipped {
			planOpts := planCapacity.Options
			emitCallback(req.Callback, Event{
				SessionID: sessionID,
				Seq:       seq,
				Type:      EventLLMRequest,
				Timestamp: time.Now().UTC(),
				Data: mustMarshal(map[string]any{
					"planning":           true,
					"attempt_index":      planCapacity.AttemptIndex,
					"messages":           planMessages,
					"tools":              nil,
					"model":              planOpts.Model,
					"temperature":        planOpts.Temperature,
					"top_p":              planOpts.TopP,
					"top_k":              planOpts.TopK,
					"min_p":              planOpts.MinP,
					"repetition_penalty": planOpts.RepetitionPenalty,
					"max_tokens":         planOpts.MaxTokens,
					"seed":               planOpts.Seed,
					"sampling_source":    planOpts.SamplingSource,
					"stop":               planOpts.Stop,
					"reasoning":          planOpts.Reasoning,
					"reasoning_intent":   planOpts.Reasoning,
					"cache_policy":       planOpts.CachePolicy,
				}),
			})
			seq++

			planStart := time.Now()
			planResp, planErr := req.Provider.Chat(ctx, planMessages, nil, planOpts)
			planDuration := time.Since(planStart)

			if planErr != nil {
				slog.Warn("planning call failed, continuing without plan", "error", planErr)
			} else {
				result.Tokens.Add(planResp.Usage)
				emitCallback(req.Callback, Event{
					SessionID: sessionID,
					Seq:       seq,
					Type:      EventLLMResponse,
					Timestamp: time.Now().UTC(),
					Data: mustMarshal(map[string]any{
						"planning":      true,
						"attempt_index": planCapacity.AttemptIndex,
						"content":       planResp.Content,
						"usage":         planResp.Usage,
						"latency_ms":    planDuration.Milliseconds(),
						"model":         planResp.Model,
						"finish_reason": planResp.FinishReason,
					}),
				})
				seq++
				emitCallback(req.Callback, Event{
					SessionID: sessionID,
					Seq:       seq,
					Type:      EventPlanningTurn,
					Timestamp: time.Now().UTC(),
					Data: mustMarshal(map[string]any{
						"plan":  planResp.Content,
						"usage": planResp.Usage,
						"model": planResp.Model,
					}),
				})
				seq++
				messages = append(messages, Message{
					Role:    RoleAssistant,
					Content: "<plan>\n" + planResp.Content + "\n</plan>",
				})
			}
		}
	}

	// runCompaction handles the compaction logic and event emission.
	// midTurn should be true when called after tool results within a turn (as
	// opposed to pre-turn or overflow-triggered compaction), so event consumers
	// can distinguish the trigger source.
	// Returns true if compaction occurred; returns ErrCompactionNoFit when the
	// compactor could not produce an in-budget history.
	//
	// Event emission is suppressed for the pure no-op case (compactor decided
	// nothing to do). Start/End are emitted together only when compaction
	// actually ran or errored — otherwise every iteration would log a useless
	// pair of events.
	runCompaction := func(midTurn bool) (bool, *CompactionResult, error) {
		if req.Compactor == nil {
			return false, nil, nil
		}

		messagesBefore := len(messages)
		history := append([]Message(nil), messages...)
		providerMessages := providerMessagesFor(req.SystemPrompt, history)
		compactionInput := CompactionInput{
			History:                     history,
			ProviderMessages:            providerMessages,
			ExecutedToolCalls:           append([]ToolCallLog(nil), result.ToolCalls...),
			ToolDefinitions:             append([]ToolDef(nil), toolDefs...),
			EstimatedProviderCallTokens: EstimateProviderCallTokens(providerMessages, toolDefs),
		}
		compacted, compResult, compErr := req.Compactor(ctx, compactionInput, req.Provider)

		if compErr == nil && compResult == nil {
			return false, nil, nil
		}

		startData := map[string]any{"messages_before": messagesBefore}
		if midTurn {
			startData["mid_turn"] = true
		}
		emitCallback(req.Callback, Event{
			SessionID: sessionID,
			Seq:       seq,
			Type:      EventCompactionStart,
			Timestamp: time.Now().UTC(),
			Data:      mustMarshal(startData),
		})
		seq++

		var endData map[string]any
		if compErr != nil {
			endData = map[string]any{
				"error":           compErr.Error(),
				"success":         false,
				"no_compaction":   true,
				"messages_before": messagesBefore,
				"messages_after":  messagesBefore,
			}
		} else {
			endData = map[string]any{
				"success":        true,
				"summary":        compResult.Summary,
				"file_ops":       compResult.FileOps,
				"tokens_before":  compResult.TokensBefore,
				"tokens_after":   compResult.TokensAfter,
				"warning":        compResult.Warning,
				"messages_after": len(compacted),
			}
		}
		if midTurn {
			endData["mid_turn"] = true
		}
		emitCallback(req.Callback, Event{
			SessionID: sessionID,
			Seq:       seq,
			Type:      EventCompactionEnd,
			Timestamp: time.Now().UTC(),
			Data:      mustMarshal(endData),
		})
		seq++

		if compErr != nil {
			if errors.Is(compErr, ErrCompactionNoFit) || errors.Is(compErr, ErrCompactionStuck) {
				return false, nil, compErr
			}
			return false, nil, nil
		}

		messages = compacted
		return true, compResult, nil
	}

	for iteration := 0; ; iteration++ {
		// Check iteration limit
		if req.MaxIterations > 0 && iteration >= req.MaxIterations {
			result.Status = StatusIterationLimit
			result.Duration = time.Since(start)
			snapshotMessages()
			emitFinalSessionEnd(req.Callback, sessionID, &seq, req.Provider, &result, req.Metadata)
			return result, nil
		}

		// Per-run cost cap check (FEAT-005 §26-28 / AC-FEAT-005-07). Halt
		// BEFORE issuing the next llm.request when the running known cost plus
		// the projected next turn cost would meet or exceed the cap. Skipped
		// on iteration 0 (no observed turn yet to project from), and skipped
		// when any prior turn reported unknown cost (the cap cannot fire on
		// unknown cost — see spec §28). All arithmetic uses private loop state;
		// Result never exposes an unknown-cost numeric sentinel.
		if req.CostCapUSD > 0 && iteration > 0 && !anyUnknownCostObserved && sessionCostKnown {
			projected := sessionCostTotalUSD + lastTurnKnownCostUSD
			if projected >= req.CostCapUSD {
				slog.Warn("cost cap reached: halting before next llm.request",
					"running_cost_usd", sessionCostTotalUSD,
					"projected_next_cost_usd", lastTurnKnownCostUSD,
					"cap_usd", req.CostCapUSD)
				result.Status = StatusBudgetHalted
				result.Duration = time.Since(start)
				result.Error = fmt.Errorf("agent: cost cap reached: $%.4f running + $%.4f projected >= $%.4f cap", sessionCostTotalUSD, lastTurnKnownCostUSD, req.CostCapUSD)
				snapshotMessages()
				emitFinalSessionEnd(req.Callback, sessionID, &seq, req.Provider, &result, req.Metadata)
				return result, nil
			}
		}

		// Check context cancellation
		if ctx.Err() != nil {
			result.Status = StatusCancelled
			result.Duration = time.Since(start)
			snapshotMessages()
			emitFinalSessionEnd(req.Callback, sessionID, &seq, req.Provider, &result, req.Metadata)
			return result, nil
		}

		// Run compaction before iteration (pre-iteration check)
		if _, _, compErr := runCompaction(false); compErr != nil {
			result.Status = StatusError
			result.Error = compErr
			result.Duration = time.Since(start)
			snapshotMessages()
			emitFinalSessionEnd(req.Callback, sessionID, &seq, req.Provider, &result, req.Metadata)
			return result, compErr
		}

		providerMessages := providerMessagesFor(req.SystemPrompt, messages)

		var resp Response
		var err error
		overflowCompacted := false
	providerRetry:
		for attempt := 1; attempt <= maxProviderAttempts; attempt++ {
			callCapacity := capacity.preflight(ContextCapacityCallMain, iteration+1, providerMessages, toolDefs, opts)
			if callCapacity.Event != nil {
				emitCallback(req.Callback, Event{
					SessionID: sessionID,
					Seq:       seq,
					Type:      EventContextCapacity,
					Timestamp: time.Now().UTC(),
					Data:      mustMarshal(callCapacity.Event),
				})
				seq++
			}
			if callCapacity.Err != nil {
				result.Status = StatusError
				result.Error = callCapacity.Err
				result.Duration = time.Since(start)
				snapshotMessages()
				emitFinalSessionEnd(req.Callback, sessionID, &seq, req.Provider, &result, req.Metadata)
				return result, result.Error
			}
			callOpts := callCapacity.Options
			chatStart := time.Now()
			chatAttrs := telemetry.ChatSpan{
				HarnessName:     telemetry.ServiceName,
				SessionID:       sessionID,
				ConversationID:  sessionID,
				TurnIndex:       iteration + 1,
				AttemptIndex:    callCapacity.AttemptIndex,
				StartTime:       chatStart,
				ProviderName:    sessionProvider,
				ProviderSystem:  chatProviderSystem,
				RequestedModel:  sessionModel,
				ReasoningIntent: string(callOpts.Reasoning),
				ServerAddress:   chatServerAddress,
				ServerPort:      chatServerPort,
			}
			chatCtx, chatSpan := runtimeTelemetry.StartChat(ctx, chatAttrs)
			// Emit LLM request event with full message bodies and tool definitions.
			emitCallback(req.Callback, Event{
				SessionID: sessionID,
				Seq:       seq,
				Type:      EventLLMRequest,
				Timestamp: time.Now().UTC(),
				Data: mustMarshal(map[string]any{
					"attempt_index":      callCapacity.AttemptIndex,
					"messages":           providerMessages,
					"tools":              toolDefs,
					"model":              callOpts.Model,
					"temperature":        callOpts.Temperature,
					"top_p":              callOpts.TopP,
					"top_k":              callOpts.TopK,
					"min_p":              callOpts.MinP,
					"repetition_penalty": callOpts.RepetitionPenalty,
					"max_tokens":         callOpts.MaxTokens,
					"seed":               callOpts.Seed,
					"sampling_source":    callOpts.SamplingSource,
					"stop":               callOpts.Stop,
					"reasoning":          callOpts.Reasoning,
					"reasoning_intent":   callOpts.Reasoning,
					"cache_policy":       callOpts.CachePolicy,
				}),
			})
			seq++

			llmStart := time.Now()
			if sp, ok := req.Provider.(StreamingProvider); ok && !req.NoStream {
				budgetTokens := 0
				if p, err2 := reasoning.ParseString(string(callOpts.Reasoning)); err2 == nil {
					if b, err2 := reasoning.BudgetFor(p, nil, 0); err2 == nil {
						budgetTokens = b
					}
				}
				stallTimeout := req.ReasoningStallTimeout
				if stallTimeout == 0 {
					stallTimeout = DefaultReasoningStallTimeout
				}
				resp, err = consumeStream(chatCtx, sp, providerMessages, toolDefs, callOpts, req.Callback, sessionID, chatStart, &seq, streamThresholds{
					reasoningByteLimit:    req.ReasoningByteLimit,
					reasoningStallTimeout: stallTimeout,
					reasoningBudgetTokens: budgetTokens,
					modelName:             sessionModel,
					promptID:              fmt.Sprintf("%s/i%d/a%d", sessionID, iteration+1, callCapacity.AttemptIndex),
				})
			} else {
				resp, err = req.Provider.Chat(chatCtx, providerMessages, toolDefs, callOpts)
			}
			llmDuration := time.Since(llmStart)

			if resp.Attempt == nil {
				resp.Attempt = &AttemptMetadata{}
			}
			resp.Attempt.AttemptIndex = callCapacity.AttemptIndex
			resp.Attempt.ReasoningIntent = string(req.Reasoning)
			if resp.Attempt.ProviderName == "" {
				resp.Attempt.ProviderName = req.SelectedProvider
			}
			if resp.Attempt.Route == "" {
				resp.Attempt.Route = req.SelectedRoute
			}
			if resp.Attempt.ResolvedModel == "" && req.ResolvedModel != "" {
				resp.Attempt.ResolvedModel = req.ResolvedModel
			}
			if (resp.Attempt.Cost == nil || resp.Attempt.Cost.Source == CostSourceUnknown) &&
				resp.Attempt.ProviderSystem != "" &&
				resp.Attempt.ResolvedModel != "" {
				if configuredCost, ok := runtimeTelemetry.ResolveCost(resp.Attempt.ProviderSystem, resp.Attempt.ResolvedModel); ok {
					amount := configuredCost.Amount
					var cacheReadAmount, cacheWriteAmount *float64
					if amount == nil && (configuredCost.InputPerMTok > 0 || configuredCost.OutputPerMTok > 0 || configuredCost.CacheReadPerM > 0 || configuredCost.CacheWritePerM > 0) {
						cacheReadCost := float64(resp.Usage.CacheRead) / 1_000_000 * configuredCost.CacheReadPerM
						cacheWriteCost := float64(resp.Usage.CacheWrite) / 1_000_000 * configuredCost.CacheWritePerM
						computed := float64(resp.Usage.Input)/1_000_000*configuredCost.InputPerMTok +
							float64(resp.Usage.Output)/1_000_000*configuredCost.OutputPerMTok +
							cacheReadCost + cacheWriteCost
						amount = &computed
						// Preserve the nil-vs-zero distinction: only emit a non-nil
						// CacheReadAmount/CacheWriteAmount pointer when the harness
						// actually reported cache-token usage. nil = not reported by
						// this harness/provider; explicit zero is reserved for the
						// CachePolicy="off" case below.
						if resp.Usage.CacheRead > 0 {
							cacheReadAmount = &cacheReadCost
						}
						if resp.Usage.CacheWrite > 0 {
							cacheWriteAmount = &cacheWriteCost
						}
					}
					if req.CachePolicy == "off" {
						zeroR, zeroW := 0.0, 0.0
						cacheReadAmount = &zeroR
						cacheWriteAmount = &zeroW
					}
					resp.Attempt.Cost = &CostAttribution{
						Source:           CostSourceConfigured,
						Currency:         configuredCost.Currency,
						Amount:           amount,
						CacheReadAmount:  cacheReadAmount,
						CacheWriteAmount: cacheWriteAmount,
						PricingRef:       configuredCost.PricingRef,
					}
				}
			}
			result.ReasoningEmitted = Reasoning(resp.Attempt.ReasoningEmitted)
			chatAttrs.ReasoningEmitted = string(result.ReasoningEmitted)

			// Preserve usage and cost for both successful and failed attempts.
			result.Tokens.Add(resp.Usage)
			if resp.Model != "" {
				result.Model = resp.Model
			}

			iterCost, costKnown := attemptCostUSD(resp.Attempt)
			if costKnown {
				sessionCostObserved = true
				if resp.Attempt != nil && resp.Attempt.Cost != nil {
					if sessionCostSource == "" {
						sessionCostSource = string(resp.Attempt.Cost.Source)
						sessionCostCurrency = resp.Attempt.Cost.Currency
						sessionCostPricingRef = resp.Attempt.Cost.PricingRef
					} else if sessionCostSource != string(resp.Attempt.Cost.Source) || sessionCostCurrency != resp.Attempt.Cost.Currency || sessionCostPricingRef != resp.Attempt.Cost.PricingRef {
						sessionCostStable = false
					}
				}
				sessionCostTotalUSD += iterCost
				if sessionCostKnown {
					setKnownFinalCost(&result, sessionCostTotalUSD, resp.Attempt.Cost.Source)
				}
				// Track this turn's known cost so the next-iteration cap gate
				// can project the upcoming turn conservatively.
				lastTurnKnownCostUSD = iterCost
			} else {
				sessionCostObserved = true
				sessionCostKnown = false
				result.FinalCostUSD = nil
				result.FinalCostSource = SessionCostSourceUnknown
				result.CostUSD = 0
				// Per FEAT-005 §28 / AC-FEAT-005-07: cap cannot fire when any
				// turn returned unknown cost. Surface a one-shot warning the
				// first time so operators know the configured cap is inert.
				if req.CostCapUSD > 0 && !anyUnknownCostObserved {
					slog.Warn("cost cap configured but turn cost is unknown — cap will not fire (FEAT-005 §28)",
						"cap_usd", req.CostCapUSD)
				}
				anyUnknownCostObserved = true
			}

			if chatMetricsRecorder != nil {
				chatMetricsRecorder.RecordChatMetrics(chatCtx, chatAttrs, telemetry.ChatMetrics{
					ResponseModel: resp.Model,
					ResolvedModel: func() string {
						if resp.Attempt != nil {
							return resp.Attempt.ResolvedModel
						}
						return ""
					}(),
					Usage: telemetry.Usage{
						Input:      resp.Usage.Input,
						Output:     resp.Usage.Output,
						CacheRead:  resp.Usage.CacheRead,
						CacheWrite: resp.Usage.CacheWrite,
						Total:      resp.Usage.Total,
					},
					Duration: llmDuration,
					Err:      err,
				})
			}

			if err != nil {
				recordSpanError(chatSpan, err)
				annotateChatSpan(chatSpan, resp)
				chatSpan.End()
				emitCallback(req.Callback, Event{
					SessionID: sessionID,
					Seq:       seq,
					Type:      EventLLMResponse,
					Timestamp: time.Now().UTC(),
					Data: mustMarshal(map[string]any{
						"attempt_index": callCapacity.AttemptIndex,
						"error":         err.Error(),
						"latency_ms":    llmDuration.Milliseconds(),
					}),
				})
				seq++

				if ctx.Err() != nil {
					result.Status = StatusCancelled
					result.Duration = time.Since(start)
					snapshotMessages()
					emitFinalSessionEnd(req.Callback, sessionID, &seq, req.Provider, &result, req.Metadata)
					return result, nil
				}

				// Reasoning loop detection: the model produced only reasoning
				// tokens past the byte or stall threshold. Log a warning and stop
				// looping — this is non-retryable and should not count as an error
				// in benchmark mode.
				if errors.Is(err, ErrReasoningOverflow) || errors.Is(err, ErrReasoningStall) {
					slog.Warn("reasoning loop detected: aborting stream", "err", err)
					result.Status = StatusError
					result.Error = fmt.Errorf("agent: %w", err)
					result.Duration = time.Since(start)
					snapshotMessages()
					emitFinalSessionEnd(req.Callback, sessionID, &seq, req.Provider, &result, req.Metadata)
					return result, result.Error
				}

				// Overflow recovery: when the provider signals a context overflow
				// and we haven't already attempted overflow-compaction this turn,
				// run compaction and retry the provider call once. Only one attempt
				// per turn to prevent infinite loops.
				if IsContextOverflowError(err) && !overflowCompacted && req.Compactor != nil {
					overflowCompacted = true
					compacted, compactionResult, compErr := runCompaction(false)
					if compErr != nil {
						// ErrCompactionNoFit or other fatal compaction error.
						result.Status = StatusError
						result.Error = fmt.Errorf("agent: provider error: %w", providerContextCapacityError(err))
						result.Duration = time.Since(start)
						snapshotMessages()
						emitFinalSessionEnd(req.Callback, sessionID, &seq, req.Provider, &result, req.Metadata)
						return result, result.Error
					}
					if compacted && compactionReducedTokenLoad(compactionResult) {
						// Rebuild providerMessages from the freshly compacted history.
						providerMessages = providerMessagesFor(req.SystemPrompt, messages)
						attempt = 0 // incremented to 1 by the loop header
						continue providerRetry
					}
					// Compactor ran but produced no shorter history — fall through to error.
				}

				if IsContextOverflowError(err) {
					result.Status = StatusError
					result.Error = fmt.Errorf("agent: provider error: %w", providerContextCapacityError(err))
					result.Duration = time.Since(start)
					snapshotMessages()
					emitFinalSessionEnd(req.Callback, sessionID, &seq, req.Provider, &result, req.Metadata)
					return result, result.Error
				}

				// Connect-time failures (dial refused, ETIMEDOUT, host unreachable)
				// are dispatchability failures: the endpoint is down and retrying on
				// the same provider will not help within the backoff window. Fail fast
				// so caller-side routing can avoid this provider on the next attempt.
				if IsDialError(err) {
					result.Status = StatusError
					result.Error = fmt.Errorf("agent: provider error: %w", err)
					result.Duration = time.Since(start)
					snapshotMessages()
					emitFinalSessionEnd(req.Callback, sessionID, &seq, req.Provider, &result, req.Metadata)
					return result, result.Error
				}

				if !IsTransientError(err) {
					result.Status = StatusError
					result.Error = fmt.Errorf("agent: provider error: %w", err)
					result.Duration = time.Since(start)
					snapshotMessages()
					emitFinalSessionEnd(req.Callback, sessionID, &seq, req.Provider, &result, req.Metadata)
					return result, result.Error
				}

				if attempt < maxProviderAttempts {
					delaySeconds := time.Duration(1 << min(attempt-1, 10))
					delay := time.Second * delaySeconds
					slog.Warn("provider error, retrying", "attempt", attempt, "err", err, "delay", delay)
					select {
					case <-ctx.Done():
						result.Status = StatusCancelled
						result.Duration = time.Since(start)
						snapshotMessages()
						emitFinalSessionEnd(req.Callback, sessionID, &seq, req.Provider, &result, req.Metadata)
						return result, nil
					case <-time.After(delay):
					}
					continue
				}

				result.Status = StatusError
				result.Error = fmt.Errorf("agent: provider error: %w", err)
				result.Duration = time.Since(start)
				snapshotMessages()
				emitFinalSessionEnd(req.Callback, sessionID, &seq, req.Provider, &result, req.Metadata)
				return result, result.Error
			}

			// Emit LLM response event with full tool call bodies.
			responseData := map[string]any{
				"attempt_index":     callCapacity.AttemptIndex,
				"content":           resp.Content,
				"tool_calls":        resp.ToolCalls,
				"usage":             resp.Usage,
				"latency_ms":        llmDuration.Milliseconds(),
				"model":             resp.Model,
				"finish_reason":     resp.FinishReason,
				"attempt":           resp.Attempt,
				"reasoning_intent":  req.Reasoning,
				"reasoning_emitted": result.ReasoningEmitted,
			}
			if costKnown {
				responseData["cost_usd"] = iterCost
			}
			emitCallback(req.Callback, Event{
				SessionID: sessionID,
				Seq:       seq,
				Type:      EventLLMResponse,
				Timestamp: time.Now().UTC(),
				Data:      mustMarshal(responseData),
			})
			seq++
			annotateChatSpan(chatSpan, resp)
			chatSpan.End()

			assistantMsg := Message{
				Role:      RoleAssistant,
				Content:   resp.Content,
				ToolCalls: resp.ToolCalls,
			}
			messages = append(messages, assistantMsg)

			break
		}

		// If no tool calls, we're done — the model returned a final response
		if len(resp.ToolCalls) == 0 {
			result.Status = StatusSuccess
			result.Output = resp.Content
			result.Duration = time.Since(start)
			snapshotMessages()
			emitFinalSessionEnd(req.Callback, sessionID, &seq, req.Provider, &result, req.Metadata)
			return result, nil
		}

		// Determine whether all tools in this batch are safe to run concurrently.
		allParallel := true
		for _, tc := range resp.ToolCalls {
			if tool, ok := toolMap[tc.Name]; !ok || !tool.Parallel() {
				allParallel = false
				break
			}
		}

		// toolResult holds the per-call output collected during (possibly parallel) execution.
		type toolResult struct {
			output       string
			toolErr      error
			toolDuration time.Duration
			log          ToolCallLog
			toolSpan     trace.Span
		}
		results := make([]toolResult, len(resp.ToolCalls))

		if allParallel && len(resp.ToolCalls) > 1 {
			// Run all tools concurrently; collect results in index order.
			var wg sync.WaitGroup
			wg.Add(len(resp.ToolCalls))
			for toolExecutionIndex, tc := range resp.ToolCalls {
				toolExecutionIndex, tc := toolExecutionIndex, tc // capture loop vars
				go func() {
					defer wg.Done()
					toolCtx, toolSpan := runtimeTelemetry.StartExecuteTool(ctx, telemetry.ExecuteToolSpan{
						HarnessName:        telemetry.ServiceName,
						SessionID:          sessionID,
						ConversationID:     sessionID,
						TurnIndex:          iteration + 1,
						ToolExecutionIndex: toolExecutionIndex + 1,
						ToolName:           tc.Name,
						ToolType:           "function",
						ToolCallID:         tc.ID,
					})
					tool := toolMap[tc.Name] // safe: allParallel guarantees existence
					toolStart := time.Now()
					output, toolErr := tool.Execute(toolCtx, tc.Arguments)
					toolDuration := time.Since(toolStart)
					log := ToolCallLog{
						Tool:     tc.Name,
						Input:    tc.Arguments,
						Output:   output,
						Duration: toolDuration,
					}
					if toolErr != nil {
						log.Error = toolErr.Error()
						output = fmt.Sprintf("error: %s", toolErr.Error())
						recordSpanError(toolSpan, toolErr)
					}
					results[toolExecutionIndex] = toolResult{
						output:       output,
						toolErr:      toolErr,
						toolDuration: toolDuration,
						log:          log,
						toolSpan:     toolSpan,
					}
				}()
			}
			wg.Wait()
		} else {
			// Execute each tool call sequentially.
			for toolExecutionIndex, tc := range resp.ToolCalls {
				toolCtx, toolSpan := runtimeTelemetry.StartExecuteTool(ctx, telemetry.ExecuteToolSpan{
					HarnessName:        telemetry.ServiceName,
					SessionID:          sessionID,
					ConversationID:     sessionID,
					TurnIndex:          iteration + 1,
					ToolExecutionIndex: toolExecutionIndex + 1,
					ToolName:           tc.Name,
					ToolType:           "function",
					ToolCallID:         tc.ID,
				})
				tool, ok := toolMap[tc.Name]
				if !ok {
					// Unknown tool — return error to the model; no result slot needed.
					unknownErr := fmt.Errorf("unknown tool %q", tc.Name)
					recordSpanError(toolSpan, unknownErr)
					toolSpan.End()
					messages = append(messages, Message{
						Role:       RoleTool,
						Content:    fmt.Sprintf("error: %s", unknownErr.Error()),
						ToolCallID: tc.ID,
					})
					result.ToolCalls = append(result.ToolCalls, ToolCallLog{
						Tool:  tc.Name,
						Input: tc.Arguments,
						Error: unknownErr.Error(),
					})
					results[toolExecutionIndex] = toolResult{} // mark as handled
					continue
				}
				toolStart := time.Now()
				output, toolErr := tool.Execute(toolCtx, tc.Arguments)
				toolDuration := time.Since(toolStart)
				log := ToolCallLog{
					Tool:     tc.Name,
					Input:    tc.Arguments,
					Output:   output,
					Duration: toolDuration,
				}
				if toolErr != nil {
					log.Error = toolErr.Error()
					output = fmt.Sprintf("error: %s", toolErr.Error())
					recordSpanError(toolSpan, toolErr)
				}
				results[toolExecutionIndex] = toolResult{
					output:       output,
					toolErr:      toolErr,
					toolDuration: toolDuration,
					log:          log,
					toolSpan:     toolSpan,
				}
			}
		}

		// Merge results (in order) into messages and logs.
		for i, tc := range resp.ToolCalls {
			r := results[i]
			if r.toolSpan == nil {
				// Already handled inline (unknown tool in sequential path).
				continue
			}
			result.ToolCalls = append(result.ToolCalls, r.log)

			// Emit tool call event
			emitCallback(req.Callback, Event{
				SessionID: sessionID,
				Seq:       seq,
				Type:      EventToolCall,
				Timestamp: time.Now().UTC(),
				Data: mustMarshal(map[string]any{
					"tool":        tc.Name,
					"input":       tc.Arguments,
					"output":      truncateForLog(r.output, 10000),
					"duration_ms": r.toolDuration.Milliseconds(),
					"error":       r.log.Error,
				}),
			})
			seq++
			r.toolSpan.End()

			// Append tool result to conversation
			messages = append(messages, Message{
				Role:       RoleTool,
				Content:    r.output,
				ToolCallID: tc.ID,
			})
		}

		// Mid-iteration compaction check (after tool results)
		// This handles cases where large bash output increases token count.
		if _, _, compErr := runCompaction(true); compErr != nil {
			result.Status = StatusError
			result.Error = compErr
			result.Duration = time.Since(start)
			snapshotMessages()
			emitFinalSessionEnd(req.Callback, sessionID, &seq, req.Provider, &result, req.Metadata)
			return result, compErr
		}

		// Detect identical consecutive tool-call turns and handle via pivot or abort.
		fp := toolCallFingerprint(resp.ToolCalls)
		if fp == lastToolCallFingerprint {
			consecutiveToolCallCount++
		} else {
			consecutiveToolCallCount = 1
			lastToolCallFingerprint = fp
		}
		if consecutiveToolCallCount >= toolCallLoopLimit {
			// Check if we should pivot or abort.
			if req.ToolCallLoopPivotLimit == 0 {
				// Legacy behavior: abort immediately.
				slog.Warn("tool-call loop: identical calls repeated, aborting", "count", consecutiveToolCallCount, "limit", toolCallLoopLimit)
				result.Status = StatusError
				result.Error = ErrToolCallLoop
				result.Duration = time.Since(start)
				snapshotMessages()
				emitFinalSessionEnd(req.Callback, sessionID, &seq, req.Provider, &result, req.Metadata)
				return result, ErrToolCallLoop
			}

			// Pivot logic: check if we have pivot budget.
			if toolCallLoopPivotCount < req.ToolCallLoopPivotLimit {
				// Emit pivot event.
				toolCallLoopPivotCount++
				result.ToolCallLoopPivots = toolCallLoopPivotCount
				emitCallback(req.Callback, Event{
					SessionID: sessionID,
					Seq:       seq,
					Type:      EventToolCallLoopPivot,
					Timestamp: time.Now().UTC(),
					Data: mustMarshal(map[string]any{
						"pivot_count": toolCallLoopPivotCount,
						"pivot_limit": req.ToolCallLoopPivotLimit,
						"fingerprint": fp,
					}),
				})
				seq++

				// Inject pivot message.
				pivotMsg := req.ToolCallLoopPivotMessage
				if pivotMsg == "" {
					pivotMsg = DefaultToolCallLoopPivotMessage
				}
				messages = append(messages, Message{Role: RoleUser, Content: pivotMsg})

				// Reset the loop detector.
				consecutiveToolCallCount = 0
				lastToolCallFingerprint = ""

				slog.Warn("tool-call loop: pivoting", "pivot_count", toolCallLoopPivotCount, "pivot_limit", req.ToolCallLoopPivotLimit)
				continue
			}

			// Pivot budget exhausted: abort.
			slog.Warn("tool-call loop: pivot budget exhausted, aborting", "pivot_count", toolCallLoopPivotCount, "pivot_limit", req.ToolCallLoopPivotLimit)
			result.Status = StatusError
			result.Error = ErrToolCallLoop
			result.Duration = time.Since(start)
			snapshotMessages()
			emitFinalSessionEnd(req.Callback, sessionID, &seq, req.Provider, &result, req.Metadata)
			return result, ErrToolCallLoop
		}
	}
}

func planningPromptFor(prompt string) string {
	return "You are about to begin a coding task. Before using any tools, produce a concise plan.\n\n" +
		"Task:\n" + prompt + "\n\n" +
		"Think through:\n" +
		"(a) Which files or directories you need to read to understand the current state.\n" +
		"(b) What changes are required, and in which files.\n" +
		"(c) What could go wrong, and how you will recover.\n" +
		"(d) How you will verify that your changes are correct.\n\n" +
		"Be concise — 150 words maximum. Do not ask questions. Do not start implementing yet."
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func providerMessagesFor(systemPrompt string, history []Message) []Message {
	capacity := len(history)
	if systemPrompt != "" {
		capacity++
	}
	providerMessages := make([]Message, 0, capacity)
	if systemPrompt != "" {
		providerMessages = append(providerMessages, Message{Role: RoleSystem, Content: systemPrompt})
	}
	providerMessages = append(providerMessages, history...)
	return providerMessages
}

func emitCallback(cb EventCallback, e Event) {
	if cb != nil {
		cb(e)
	}
}

func emitFinalSessionEnd(cb EventCallback, sessionID string, seq *int, provider Provider, result *Result, metadata map[string]string) {
	applyRoutingReport(provider, result)
	emitSessionEnd(cb, sessionID, seq, *result, metadata)
}

func emitSessionEnd(cb EventCallback, sessionID string, seq *int, result Result, metadata map[string]string) {
	errStr := ""
	if result.Error != nil {
		errStr = result.Error.Error()
	}
	data := map[string]any{
		"status":              result.Status,
		"output":              result.Output,
		"tokens":              result.Tokens,
		"duration_ms":         result.Duration.Milliseconds(),
		"model":               result.Model,
		"selected_provider":   result.SelectedProvider,
		"selected_route":      result.SelectedRoute,
		"requested_model":     result.RequestedModel,
		"resolved_model":      result.ResolvedModel,
		"reasoning":           result.Reasoning,
		"reasoning_intent":    result.ReasoningIntent,
		"reasoning_emitted":   result.ReasoningEmitted,
		"resolved_reasoning":  result.ReasoningEmitted,
		"attempted_providers": result.AttemptedProviders,
		"failover_count":      result.FailoverCount,
		"metadata":            metadata,
		"error":               errStr,
	}
	data["cost_source"] = result.FinalCostSource
	if result.FinalCostUSD != nil {
		data["cost_usd"] = *result.FinalCostUSD
	}
	emitCallback(cb, Event{
		SessionID: sessionID,
		Seq:       *seq,
		Type:      EventSessionEnd,
		Timestamp: time.Now().UTC(),
		Data:      mustMarshal(data),
	})
	*seq++
}

// compactionReducedTokenLoad reports whether a completed compaction produced
// authoritative evidence that the next provider call is smaller. Overflow
// recovery may retry the selected route only after that reduction; a compactor
// that merely ran (or returned incomplete accounting) cannot justify another
// identical provider call.
func compactionReducedTokenLoad(result *CompactionResult) bool {
	return result != nil && result.TokensBefore > result.TokensAfter
}

func applyRoutingReport(provider Provider, result *Result) {
	reporter, ok := provider.(RoutingReporter)
	if !ok {
		return
	}
	report := reporter.RoutingReport()
	if report.SelectedProvider != "" {
		result.SelectedProvider = report.SelectedProvider
	}
	if report.SelectedRoute != "" {
		result.SelectedRoute = report.SelectedRoute
	}
	if len(report.AttemptedProviders) > 0 {
		result.AttemptedProviders = append([]string(nil), report.AttemptedProviders...)
	}
	result.FailoverCount = report.FailoverCount
}

func applyRoutingSpanAttributes(span trace.Span, result Result) {
	if span == nil {
		return
	}
	attrs := make([]attribute.KeyValue, 0, 7)
	attrs = appendStringAttr(attrs, telemetry.KeyProviderName, result.SelectedProvider)
	attrs = appendStringAttr(attrs, telemetry.KeyProviderRoute, result.SelectedRoute)
	attrs = appendStringAttr(attrs, telemetry.KeyRequestModel, result.RequestedModel)
	attrs = appendStringAttr(attrs, telemetry.KeyProviderModelResolved, result.ResolvedModel)
	if len(result.AttemptedProviders) > 0 {
		attrs = append(attrs, attribute.String(telemetry.KeyAttemptedProviders, strings.Join(result.AttemptedProviders, ",")))
	}
	attrs = append(attrs, attribute.Int(telemetry.KeyFailoverCount, result.FailoverCount))
	span.SetAttributes(attrs...)
}

func mustMarshal(v any) json.RawMessage {
	data, _ := json.Marshal(v)
	return data
}

type sessionStartIdentityProvider interface {
	SessionStartMetadata() (provider, model string)
}

type chatStartIdentityProvider interface {
	ChatStartMetadata() (providerSystem, serverAddress string, serverPort int)
}

func sessionStartIdentity(provider Provider) (string, string) {
	if provider == nil {
		return "unknown", "unknown"
	}

	metaProvider, ok := provider.(sessionStartIdentityProvider)
	if !ok {
		return "unknown", "unknown"
	}

	providerName, modelName := metaProvider.SessionStartMetadata()
	if providerName == "" {
		providerName = "unknown"
	}
	if modelName == "" {
		modelName = "unknown"
	}
	return providerName, modelName
}

func chatStartIdentity(provider Provider) (string, string, int) {
	if provider == nil {
		return "unknown", "", 0
	}

	metaProvider, ok := provider.(chatStartIdentityProvider)
	if !ok {
		providerSystem, _ := sessionStartIdentity(provider)
		return providerSystem, "", 0
	}

	providerSystem, serverAddress, serverPort := metaProvider.ChatStartMetadata()
	if providerSystem == "" {
		providerSystem = "unknown"
	}
	return providerSystem, serverAddress, serverPort
}

func attemptCostUSD(attempt *AttemptMetadata) (float64, bool) {
	if attempt == nil || attempt.Cost == nil || attempt.Cost.Amount == nil {
		return 0, false
	}
	if *attempt.Cost.Amount < 0 {
		return 0, false
	}

	switch attempt.Cost.Source {
	case CostSourceProviderReported, CostSourceGatewayReported, CostSourceConfigured:
		return *attempt.Cost.Amount, true
	default:
		return 0, false
	}
}

func setKnownFinalCost(result *Result, total float64, source CostSource) {
	if result == nil {
		return
	}
	amount := total
	result.FinalCostUSD = &amount
	result.CostUSD = total
	switch source {
	case CostSourceProviderReported, CostSourceGatewayReported:
		result.FinalCostSource = SessionCostSourceReported
	case CostSourceConfigured:
		if result.FinalCostSource != SessionCostSourceReported {
			result.FinalCostSource = SessionCostSourceConfigured
		}
	default:
		result.FinalCostUSD = nil
		result.FinalCostSource = SessionCostSourceUnknown
		result.CostUSD = 0
	}
}

// toolCallFingerprint returns a string that uniquely identifies a set of tool
// calls by name and arguments, in order. Used to detect identical consecutive turns.
func toolCallFingerprint(calls []ToolCall) string {
	parts := make([]string, len(calls))
	for i, c := range calls {
		parts[i] = c.Name + "\x00" + string(c.Arguments)
	}
	return strings.Join(parts, "\x01")
}

func truncateForLog(s string, maxLen int) string {
	if len(s) > maxLen {
		return s[:maxLen] + "...[truncated]"
	}
	return s
}

func annotateChatSpan(span trace.Span, resp Response) {
	if span == nil {
		return
	}

	attrs := make([]attribute.KeyValue, 0, 16)
	if resp.Attempt != nil {
		attrs = appendStringAttr(attrs, telemetry.KeyProviderName, resp.Attempt.ProviderName)
		attrs = appendStringAttr(attrs, telemetry.KeyProviderSystem, resp.Attempt.ProviderSystem)
		attrs = appendStringAttr(attrs, telemetry.KeyProviderRoute, resp.Attempt.Route)
		attrs = appendStringAttr(attrs, telemetry.KeyRequestModel, resp.Attempt.RequestedModel)
		attrs = appendStringAttr(attrs, telemetry.KeyResponseModel, resp.Attempt.ResponseModel)
		attrs = appendStringAttr(attrs, telemetry.KeyProviderModelResolved, resp.Attempt.ResolvedModel)
		attrs = appendStringAttr(attrs, telemetry.KeyReasoningIntent, string(resp.Attempt.ReasoningIntent))
		attrs = appendStringAttr(attrs, telemetry.KeyReasoningEmitted, string(resp.Attempt.ReasoningEmitted))
		attrs = appendStringAttr(attrs, telemetry.KeyServerAddress, resp.Attempt.ServerAddress)
		attrs = appendIntAttr(attrs, telemetry.KeyServerPort, resp.Attempt.ServerPort)
		attrs = appendChatTiming(attrs, resp.Attempt.Timing)
	}
	if resp.Usage.Input > 0 || resp.Usage.Output > 0 || resp.Usage.CacheRead > 0 || resp.Usage.CacheWrite > 0 {
		attrs = appendIntAttr(attrs, telemetry.KeyUsageInput, resp.Usage.Input)
		attrs = appendIntAttr(attrs, telemetry.KeyUsageOutput, resp.Usage.Output)
		attrs = appendIntAttr(attrs, telemetry.KeyUsageCacheRead, resp.Usage.CacheRead)
		attrs = appendIntAttr(attrs, telemetry.KeyUsageCacheWrite, resp.Usage.CacheWrite)
	}
	attrs = append(attrs, attemptCostAttributes(resp.Attempt)...)
	span.SetAttributes(attrs...)
}

func attemptCostAttributes(attempt *AttemptMetadata) []attribute.KeyValue {
	if attempt == nil || attempt.Cost == nil || attempt.Cost.Amount == nil {
		return []attribute.KeyValue{attribute.String(telemetry.KeyCostSource, string(CostSourceUnknown))}
	}

	source := attempt.Cost.Source
	if source == "" || source == CostSourceUnknown {
		return []attribute.KeyValue{attribute.String(telemetry.KeyCostSource, string(CostSourceUnknown))}
	}

	attrs := []attribute.KeyValue{
		attribute.String(telemetry.KeyCostSource, string(source)),
		attribute.Float64(telemetry.KeyCostAmount, *attempt.Cost.Amount),
	}
	if attempt.Cost.Currency != "" {
		attrs = append(attrs, attribute.String(telemetry.KeyCostCurrency, attempt.Cost.Currency))
	}
	if attempt.Cost.InputAmount != nil {
		attrs = append(attrs, attribute.Float64(telemetry.KeyCostInputAmount, *attempt.Cost.InputAmount))
	}
	if attempt.Cost.OutputAmount != nil {
		attrs = append(attrs, attribute.Float64(telemetry.KeyCostOutputAmount, *attempt.Cost.OutputAmount))
	}
	if attempt.Cost.CacheReadAmount != nil {
		attrs = append(attrs, attribute.Float64(telemetry.KeyCostCacheReadAmount, *attempt.Cost.CacheReadAmount))
	}
	if attempt.Cost.CacheWriteAmount != nil {
		attrs = append(attrs, attribute.Float64(telemetry.KeyCostCacheWriteAmount, *attempt.Cost.CacheWriteAmount))
	}
	if attempt.Cost.ReasoningAmount != nil {
		attrs = append(attrs, attribute.Float64(telemetry.KeyCostReasoningAmount, *attempt.Cost.ReasoningAmount))
	}
	if attempt.Cost.PricingRef != "" {
		attrs = append(attrs, attribute.String(telemetry.KeyCostPricingRef, attempt.Cost.PricingRef))
	}
	if len(attempt.Cost.Raw) > 0 {
		attrs = append(attrs, attribute.String(telemetry.KeyCostRaw, string(attempt.Cost.Raw)))
	}
	return attrs
}

func applySessionCostAttributes(span trace.Span, observed, known bool, source string, amount float64, currency, pricingRef string, stable bool) {
	if span == nil || !observed {
		return
	}

	if !known {
		span.SetAttributes(attribute.String(telemetry.KeyCostSource, string(CostSourceUnknown)))
		return
	}

	attrs := []attribute.KeyValue{
		attribute.Float64(telemetry.KeyCostAmount, amount),
	}
	if stable && source != "" {
		attrs = append(attrs, attribute.String(telemetry.KeyCostSource, source))
	}
	if stable && currency != "" {
		attrs = append(attrs, attribute.String(telemetry.KeyCostCurrency, currency))
	}
	if stable && pricingRef != "" {
		attrs = append(attrs, attribute.String(telemetry.KeyCostPricingRef, pricingRef))
	}
	span.SetAttributes(attrs...)
}

func recordSpanError(span trace.Span, err error) {
	if span == nil || err == nil {
		return
	}
	span.RecordError(err)
	span.SetStatus(codes.Error, err.Error())
	span.SetAttributes(attribute.String(telemetry.KeyErrorType, fmt.Sprintf("%T", err)))
}

func appendStringAttr(dst []attribute.KeyValue, key, value string) []attribute.KeyValue {
	if value == "" {
		return dst
	}
	return append(dst, attribute.String(key, value))
}

func appendIntAttr(dst []attribute.KeyValue, key string, value int) []attribute.KeyValue {
	if value == 0 {
		return dst
	}
	return append(dst, attribute.Int(key, value))
}

func appendChatTiming(dst []attribute.KeyValue, timing *TimingBreakdown) []attribute.KeyValue {
	if timing == nil {
		return dst
	}
	fields := []struct {
		name  string
		key   string
		value *time.Duration
	}{
		{"first_token_ms", telemetry.KeyTimingFirstTokenMS, timing.FirstToken},
		{"queue_ms", telemetry.KeyTimingQueueMS, timing.Queue},
		{"prefill_ms", telemetry.KeyTimingPrefillMS, timing.Prefill},
		{"generation_ms", telemetry.KeyTimingGenerationMS, timing.Generation},
		{"cache_read_ms", telemetry.KeyTimingCacheReadMS, timing.CacheRead},
		{"cache_write_ms", telemetry.KeyTimingCacheWriteMS, timing.CacheWrite},
	}
	present := make([]string, 0, len(fields))
	for _, field := range fields {
		if field.value != nil {
			dst = append(dst, attribute.Float64(field.key, float64(*field.value)/float64(time.Millisecond)))
			present = append(present, field.name)
		}
	}
	if len(present) == 0 {
		return dst
	}
	source := timing.Source
	if source == "" {
		source = "provider_reported"
	}
	availability := "partial"
	if len(present) == len(fields) || (source == "harness_measured" && timing.FirstToken != nil && timing.Generation != nil) {
		availability = "available"
	}
	return append(dst, attribute.String(telemetry.KeyTimingSource, source), attribute.String(telemetry.KeyTimingAvailability, availability), attribute.StringSlice(telemetry.KeyTimingAvailableFields, present))
}
