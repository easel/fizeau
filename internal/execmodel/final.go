package execmodel

import (
	"encoding/json"
	"math"
)

// ContextCapacityData is the API-neutral bridge for a service-owned native
// context-capacity decision. Harness-native parsers never originate it.
type ContextCapacityData struct {
	Action                 string `json:"action"`
	CallKind               string `json:"call_kind"`
	TurnIndex              int    `json:"turn_index"`
	AttemptIndex           int    `json:"attempt_index"`
	ContextWindow          int    `json:"context_window"`
	EffectiveContextWindow int    `json:"effective_context_window"`
	EstimatedInputTokens   int    `json:"estimated_input_tokens"`
	RequestedMaxTokens     int    `json:"requested_max_tokens"`
	EffectiveMaxTokens     int    `json:"effective_max_tokens"`
	AvailableOutputTokens  int    `json:"available_output_tokens"`
}

// SessionOutcome is the stable coarse result of one accepted Fizeau session.
// It is distinct from FinalData.Status, which remains a compatibility/detail
// field for older consumers.
type SessionOutcome string

const (
	SessionOutcomeSuccess   SessionOutcome = "success"
	SessionOutcomeFailed    SessionOutcome = "failed"
	SessionOutcomeCancelled SessionOutcome = "cancelled"
	SessionOutcomeTimedOut  SessionOutcome = "timed_out"
)

// TerminalCause is the stable, machine-readable reason a session ended.
type TerminalCause string

const (
	TerminalCauseCompleted               TerminalCause = "completed"
	TerminalCauseRouteUnavailable        TerminalCause = "route_unavailable"
	TerminalCauseSpawnFailed             TerminalCause = "spawn_failed"
	TerminalCauseHarnessFailed           TerminalCause = "harness_failed"
	TerminalCauseProviderFailed          TerminalCause = "provider_failed"
	TerminalCauseToolLoopFailed          TerminalCause = "tool_loop_failed"
	TerminalCauseIterationLimit          TerminalCause = "iteration_limit"
	TerminalCauseBudgetHalted            TerminalCause = "budget_halted"
	TerminalCauseContextCapacityExceeded TerminalCause = "context_capacity_exceeded"
	TerminalCauseDeadlineExceeded        TerminalCause = "deadline_exceeded"
	TerminalCauseContextCancelled        TerminalCause = "context_cancelled"
	TerminalCauseCallerDied              TerminalCause = "caller_died"
	TerminalCauseCleanupFailed           TerminalCause = "cleanup_failed"
	TerminalCauseInternalError           TerminalCause = "internal_error"
)

// SessionStage identifies the Fizeau-owned lifecycle stage that determined a
// terminal result. It intentionally contains no outer workflow stages.
type SessionStage string

const (
	SessionStageRouting      SessionStage = "routing"
	SessionStageSpawn        SessionStage = "spawn"
	SessionStageHarness      SessionStage = "harness"
	SessionStageProvider     SessionStage = "provider"
	SessionStageToolLoop     SessionStage = "tool_loop"
	SessionStageTimeout      SessionStage = "timeout"
	SessionStageCancellation SessionStage = "cancellation"
	SessionStageCleanup      SessionStage = "cleanup"
)

// CostSource identifies the provenance of final cost data.
type CostSource string

const (
	CostSourceReported   CostSource = "reported"
	CostSourceConfigured CostSource = "configured"
	CostSourceUnknown    CostSource = "unknown"
)

func normalizeFinalCostPair(cost *float64, source CostSource) (*float64, CostSource) {
	source = normalizeCostSource(source)
	if cost == nil || source == CostSourceUnknown || *cost < 0 || math.IsNaN(*cost) || math.IsInf(*cost, 0) {
		return nil, CostSourceUnknown
	}
	value := *cost
	return &value, source
}

// FinalData is the payload for type=final events.
type FinalData struct {
	Status          string               `json:"status"` // success|iteration_limit|failed|stalled|timed_out|cancelled
	Outcome         SessionOutcome       `json:"outcome"`
	Cause           TerminalCause        `json:"cause"`
	Stage           SessionStage         `json:"stage"`
	PrimaryOutcome  SessionOutcome       `json:"primary_outcome,omitempty"`
	PrimaryCause    TerminalCause        `json:"primary_cause,omitempty"`
	PrimaryStage    SessionStage         `json:"primary_stage,omitempty"`
	ExitCode        int                  `json:"exit_code"`
	Error           string               `json:"error,omitempty"`
	ContextCapacity *ContextCapacityData `json:"context_capacity,omitempty"`
	FinalText       string               `json:"final_text,omitempty"`
	DurationMS      int64                `json:"duration_ms"`
	Usage           *FinalUsage          `json:"usage,omitempty"`
	Warnings        []FinalWarning       `json:"warnings,omitempty"`
	FinalCostUSD    *float64             `json:"cost_usd,omitempty"`
	FinalCostSource CostSource           `json:"cost_source"`
	// CostUSD is a temporary compatibility bridge for in-memory consumers.
	// Deprecated: use FinalCostUSD and FinalCostSource.
	CostUSD        float64           `json:"-"`
	SessionLogPath string            `json:"session_log_path,omitempty"`
	RoutingActual  *RoutingActual    `json:"routing_actual,omitempty"`
	Reasoning      *ReasoningActual  `json:"reasoning,omitempty"`
	Extra          map[string]string `json:"-"`
}

// MarshalJSON writes the authoritative final-cost wire contract. The
// deprecated scalar remains in-memory only and is never promoted to wire
// evidence.
func (d FinalData) MarshalJSON() ([]byte, error) {
	type finalDataAlias FinalData
	cost, source := normalizeFinalCostPair(d.FinalCostUSD, d.FinalCostSource)

	return json.Marshal(struct {
		finalDataAlias
		CostUSD    *float64   `json:"cost_usd,omitempty"`
		CostSource CostSource `json:"cost_source"`
	}{
		finalDataAlias: finalDataAlias(d),
		CostUSD:        cost,
		CostSource:     source,
	})
}

// UnmarshalJSON accepts both the authoritative cost_source-tagged contract
// and legacy cost_usd-only payloads without inventing provenance.
func (d *FinalData) UnmarshalJSON(data []byte) error {
	type finalDataAlias FinalData
	decoded := finalDataAlias(*d)
	wire := struct {
		*finalDataAlias
		CostUSD    json.RawMessage `json:"cost_usd"`
		CostSource json.RawMessage `json:"cost_source"`
	}{
		finalDataAlias: &decoded,
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}

	decoded.FinalCostUSD = nil
	decoded.CostUSD = 0
	decoded.FinalCostSource = CostSourceUnknown

	if len(wire.CostSource) != 0 {
		var source CostSource
		if err := json.Unmarshal(wire.CostSource, &source); err == nil {
			decoded.FinalCostSource = normalizeCostSource(source)
		}
		if len(wire.CostUSD) != 0 && string(wire.CostUSD) != "null" {
			var cost float64
			if err := json.Unmarshal(wire.CostUSD, &cost); err != nil {
				return err
			}
			decoded.FinalCostUSD = &cost
			decoded.CostUSD = cost
		}
	} else if len(wire.CostUSD) != 0 && string(wire.CostUSD) != "null" {
		if err := json.Unmarshal(wire.CostUSD, &decoded.CostUSD); err != nil {
			return err
		}
	}

	*d = FinalData(decoded)
	return nil
}

func normalizeCostSource(source CostSource) CostSource {
	switch source {
	case CostSourceReported, CostSourceConfigured, CostSourceUnknown:
		return source
	default:
		return CostSourceUnknown
	}
}

// FinalUsage carries token totals on a final event. Count fields are pointers
// so unavailable token dimensions are omitted instead of serialized as zero.
// A present pointer to 0 means the harness explicitly reported zero usage.
type FinalUsage struct {
	InputTokens      *int                  `json:"input_tokens,omitempty"`
	OutputTokens     *int                  `json:"output_tokens,omitempty"`
	CacheReadTokens  *int                  `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens *int                  `json:"cache_write_tokens,omitempty"`
	CacheTokens      *int                  `json:"cache_tokens,omitempty"`
	ReasoningTokens  *int                  `json:"reasoning_tokens,omitempty"`
	TotalTokens      *int                  `json:"total_tokens,omitempty"`
	Source           string                `json:"source,omitempty"`
	Fresh            *bool                 `json:"fresh,omitempty"`
	CapturedAt       string                `json:"captured_at,omitempty"`
	Sources          []UsageSourceEvidence `json:"sources,omitempty"`
}

// FinalWarning is normalized metadata about non-fatal final-event issues.
type FinalWarning struct {
	Code    string                `json:"code"`
	Message string                `json:"message,omitempty"`
	Sources []UsageSourceEvidence `json:"sources,omitempty"`
}

// UsageSourceEvidence records one usage source considered by the resolver.
type UsageSourceEvidence struct {
	Source     string            `json:"source"`
	Fresh      *bool             `json:"fresh,omitempty"`
	CapturedAt string            `json:"captured_at,omitempty"`
	Usage      *UsageTokenCounts `json:"usage,omitempty"`
	Warning    string            `json:"warning,omitempty"`
}

// UsageTokenCounts is the normalized token-count vocabulary shared by
// subprocess harnesses and CONTRACT-003 final metadata.
type UsageTokenCounts struct {
	InputTokens      *int `json:"input_tokens,omitempty"`
	OutputTokens     *int `json:"output_tokens,omitempty"`
	CacheReadTokens  *int `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens *int `json:"cache_write_tokens,omitempty"`
	CacheTokens      *int `json:"cache_tokens,omitempty"`
	ReasoningTokens  *int `json:"reasoning_tokens,omitempty"`
	TotalTokens      *int `json:"total_tokens,omitempty"`
}

// Any reports whether at least one token dimension is known.
func (c UsageTokenCounts) Any() bool {
	return c.InputTokens != nil ||
		c.OutputTokens != nil ||
		c.CacheReadTokens != nil ||
		c.CacheWriteTokens != nil ||
		c.CacheTokens != nil ||
		c.ReasoningTokens != nil ||
		c.TotalTokens != nil
}

// RoutingActual captures the resolved fallback chain on a final event.
type RoutingActual struct {
	Harness            string   `json:"harness"`
	Provider           string   `json:"provider,omitempty"`
	ServerInstance     string   `json:"server_instance,omitempty"`
	Model              string   `json:"model"`
	FallbackChainFired []string `json:"fallback_chain_fired,omitempty"`
	FailureClass       string   `json:"failure_class,omitempty"`
	// Power is the catalog-projected power of the actually-dispatched
	// Model. 0 means unknown/exact-pin-only/no catalog entry.
	Power int `json:"power,omitempty"`
}

type ReasoningActual struct {
	Harness            string   `json:"harness,omitempty"`
	RequestedReasoning string   `json:"requested_reasoning,omitempty"`
	ResolvedReasoning  string   `json:"resolved_reasoning,omitempty"`
	Source             string   `json:"source,omitempty"`
	DiscoverySource    string   `json:"discovery_source,omitempty"`
	Reason             string   `json:"reason,omitempty"`
	Warning            string   `json:"warning,omitempty"`
	SupportedReasoning []string `json:"supported_reasoning,omitempty"`
}
