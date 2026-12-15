package agentcli

// routing_smart.go ranks configured providers for a requested model when the
// standalone `fiz` CLI needs a local provider selection.
//
// As of agent-1a486c2e, the canonical cross-harness routing engine lives in
// `internal/routing` and is reachable via `fizeau.FizeauService.ResolveRoute`. The
// engine ranks `(harness, provider, model)` tuples uniformly and replaces
// what used to be a parallel implementation here.
//
// New consumers should call `internal/routing.Resolve` through
// `service.ResolveRoute` rather than `buildSmartRoutePlan` directly.

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	rootfizeau "github.com/easel/fizeau"
	agentConfig "github.com/easel/fizeau/internal/config"
	"github.com/easel/fizeau/internal/modelcatalog"
	"github.com/easel/fizeau/internal/observations"
)

const (
	defaultRoutingHistoryWindow = 24 * time.Hour
	defaultRoutingProbeTimeout  = 3 * time.Second
	defaultRoutingLoadWindow    = 15 * time.Minute
)

type smartRouteHistory struct {
	Samples              int
	Successes            int
	Failures             int
	AvgDurationMs        float64
	AvgOutputTokensPerS  float64
	AvgKnownCostPer1KTok *float64
	RecentSelections     int
	LastSelectedAt       time.Time
}

func (h smartRouteHistory) ReliabilityScore() float64 {
	if h.Samples == 0 {
		return 0.5
	}
	return float64(h.Successes) / float64(h.Samples)
}

type smartRouteCandidate struct {
	Provider             string    `json:"provider"`
	Model                string    `json:"model,omitempty"`
	Healthy              bool      `json:"healthy"`
	Reason               string    `json:"reason,omitempty"`
	Priority             int       `json:"priority,omitempty"`
	Reliability          float64   `json:"reliability"`
	AvgDurationMs        float64   `json:"avg_duration_ms,omitempty"`
	OutputTokensPerS     float64   `json:"output_tokens_per_second,omitempty"`
	RecentSelections     int       `json:"recent_selections,omitempty"`
	AvgCostPer1KTok      *float64  `json:"avg_cost_per_1k_tokens,omitempty"`
	Score                float64   `json:"score,omitempty"`
	LastSelectedAt       time.Time `json:"last_selected_at,omitempty"`
	SWEBenchVerified     float64   `json:"swe_bench_verified,omitempty"`
	ObservedTokensPerSec float64   `json:"observed_tokens_per_sec,omitempty"`
	CapabilityScore      float64   `json:"capability_score,omitempty"`
}

type smartRoutePlan struct {
	RouteKey       string                `json:"route_key"`
	RequestedModel string                `json:"requested_model,omitempty"`
	Strategy       string                `json:"strategy"`
	Candidates     []smartRouteCandidate `json:"candidates"`
	Order          []int                 `json:"-"`
	scorer         CandidateScorer       `json:"-"`
}

type providerModelProbe struct {
	models []string
	err    error
}

type routePlanConfig struct {
	Strategy   string
	Candidates []routePlanCandidate
}

type routePlanCandidate struct {
	Provider string
	Model    string
	Priority int
}

func (p providerModelProbe) available() bool {
	return p.err == nil
}

func routingHistoryWindow(cfg *agentConfig.Config) time.Duration {
	if cfg != nil && strings.TrimSpace(cfg.Routing.HistoryWindow) != "" {
		if d, err := time.ParseDuration(cfg.Routing.HistoryWindow); err == nil && d > 0 {
			return d
		}
	}
	return defaultRoutingHistoryWindow
}

func routingProbeTimeout(cfg *agentConfig.Config) time.Duration {
	if cfg != nil && strings.TrimSpace(cfg.Routing.ProbeTimeout) != "" {
		if d, err := time.ParseDuration(cfg.Routing.ProbeTimeout); err == nil && d > 0 {
			return d
		}
	}
	return defaultRoutingProbeTimeout
}

func routingWeights(cfg *agentConfig.Config) (reliability, performance, load, cost, capability float64) {
	reliability = 0.35
	performance = 0.20
	load = 0.15
	cost = 0.20
	capability = 0.10
	if cfg == nil {
		return
	}
	if cfg.Routing.ReliabilityWeight > 0 {
		reliability = cfg.Routing.ReliabilityWeight
	}
	if cfg.Routing.PerformanceWeight > 0 {
		performance = cfg.Routing.PerformanceWeight
	}
	if cfg.Routing.LoadWeight > 0 {
		load = cfg.Routing.LoadWeight
	}
	if cfg.Routing.CostWeight > 0 {
		cost = cfg.Routing.CostWeight
	}
	if cfg.Routing.CapabilityWeight > 0 {
		capability = cfg.Routing.CapabilityWeight
	}
	total := reliability + performance + load + cost + capability
	if total <= 0 {
		return 0.35, 0.20, 0.15, 0.20, 0.10
	}
	return reliability / total, performance / total, load / total, cost / total, capability / total
}

func buildSmartRoutePlan(cfg *agentConfig.Config, workDir, routeKey string, allowDeprecated bool, explicitRoute *routePlanConfig, scorer CandidateScorer) (smartRoutePlan, error) {
	now := time.Now().UTC()
	plan := smartRoutePlan{
		RouteKey:       routeKey,
		RequestedModel: routeKey,
		Strategy:       "smart",
		scorer:         scorer,
	}

	var route routePlanConfig
	if explicitRoute != nil {
		route = *explicitRoute
		if strings.TrimSpace(route.Strategy) != "" {
			plan.Strategy = route.Strategy
		}
	} else {
		route = synthesizeIntentRoute(cfg, routeKey)
	}

	history, err := readSmartRoutingHistory(sessionLogDir(workDir, cfg), routeKey, now, routingHistoryWindow(cfg))
	if err != nil {
		return plan, err
	}
	healthState, err := loadRouteHealthState(workDir, routeKey)
	if err != nil {
		healthState = routeHealthState{Failures: make(map[string]time.Time)}
	}
	counter, err := readAndIncrementRouteCounter(workDir, routeKey)
	if err != nil {
		counter = 0
	}

	cat, _ := modelcatalog.Load(modelcatalog.LoadOptions{})
	obs, _ := observations.LoadStore(observations.DefaultStorePath())

	modelProbeCache := make(map[string]providerModelProbe)
	plan.Candidates = make([]smartRouteCandidate, 0, len(route.Candidates))
	finalCandidates := make([]routePlanCandidate, 0, len(route.Candidates))
	for _, candidate := range route.Candidates {
		inspected, resolvedCandidate := inspectSmartRouteCandidate(cfg, routeKey, allowDeprecated, candidate, history[candidate.Provider], healthState, modelProbeCache, cat, obs)
		plan.Candidates = append(plan.Candidates, inspected)
		finalCandidates = append(finalCandidates, resolvedCandidate)
	}
	if len(finalCandidates) == 0 {
		return plan, fmt.Errorf("config: no routing candidates available for model %q", routeKey)
	}
	route.Candidates = finalCandidates

	if strings.TrimSpace(route.Strategy) == "smart" || explicitRoute == nil {
		order := scoreSmartRouteCandidates(&plan, counter, cfg)
		if len(order) == 0 {
			return plan, fmt.Errorf("config: no healthy providers available for model %q", routeKey)
		}
		plan.Order = order
		return plan, nil
	}

	order := routeAttemptOrder(route, counter, healthState, routeHealthCooldown(cfg))
	if len(order) == 0 {
		return plan, fmt.Errorf("config: no route candidates available for model %q", routeKey)
	}
	plan.Order = order
	return plan, nil
}

func synthesizeIntentRoute(cfg *agentConfig.Config, requestedModel string) routePlanConfig {
	candidates := make([]routePlanCandidate, 0, len(cfg.ProviderNames()))
	for _, provider := range cfg.ProviderNames() {
		candidates = append(candidates, routePlanCandidate{
			Provider: provider,
			Model:    requestedModel,
		})
	}
	return routePlanConfig{
		Strategy:   "smart",
		Candidates: candidates,
	}
}

func inspectSmartRouteCandidate(cfg *agentConfig.Config, routeKey string, allowDeprecated bool, candidate routePlanCandidate, history smartRouteHistory, healthState routeHealthState, modelProbeCache map[string]providerModelProbe, cat *modelcatalog.Catalog, obs *observations.Store) (smartRouteCandidate, routePlanCandidate) {
	report := smartRouteCandidate{
		Provider:         candidate.Provider,
		Model:            candidate.Model,
		Priority:         candidate.Priority,
		Reliability:      history.ReliabilityScore(),
		AvgDurationMs:    history.AvgDurationMs,
		OutputTokensPerS: history.AvgOutputTokensPerS,
		RecentSelections: history.RecentSelections,
		AvgCostPer1KTok:  history.AvgKnownCostPer1KTok,
		LastSelectedAt:   history.LastSelectedAt,
	}

	overrides := agentConfig.ProviderOverrides{}
	if candidate.Model != "" {
		overrides.Model = candidate.Model
	} else {
		overrides.Model = routeKey
	}

	overrides.AllowDeprecated = allowDeprecated
	pc, _, err := cfg.ResolveProviderConfig(candidate.Provider, overrides)
	if err != nil {
		report.Healthy = false
		report.Reason = err.Error()
		return report, candidate
	}
	if pc.Model != "" {
		report.Model = pc.Model
		candidate.Model = pc.Model
	}

	if failedAt, ok := healthState.Failures[candidate.Provider]; ok {
		if time.Since(failedAt) < routeHealthCooldown(cfg) {
			report.Healthy = false
			report.Reason = fmt.Sprintf("cooldown until %s", failedAt.Add(routeHealthCooldown(cfg)).Format(time.RFC3339))
			return report, candidate
		}
	}

	probe, ok := modelProbeCache[candidate.Provider]
	if !ok {
		probe = probeProviderModels(pc, routingProbeTimeout(cfg))
		modelProbeCache[candidate.Provider] = probe
	}
	healthy, matchedModel, reason := evaluateProviderCandidate(pc, routeKey, candidate.Model, probe)
	report.Healthy = healthy
	if matchedModel != "" {
		report.Model = matchedModel
		candidate.Model = matchedModel
	}
	report.Reason = reason

	// Populate catalog-sourced benchmark data.
	resolvedModel := report.Model
	if cat != nil && resolvedModel != "" {
		if entry, ok := cat.LookupModel(resolvedModel); ok {
			report.SWEBenchVerified = entry.SWEBenchVerified
		}
	}

	// Populate observed speed from the observations store.
	if obs != nil && resolvedModel != "" {
		if speed, ok := obs.MeanSpeed(observations.Key{ProviderSystem: candidate.Provider, Model: resolvedModel}); ok {
			report.ObservedTokensPerSec = speed
		}
	}

	return report, candidate
}

func scoreSmartRouteCandidates(plan *smartRoutePlan, counter int, cfg *agentConfig.Config) []int {
	healthy := make([]int, 0, len(plan.Candidates))
	for i, candidate := range plan.Candidates {
		if candidate.Healthy {
			healthy = append(healthy, i)
		}
	}
	if len(healthy) == 0 {
		return nil
	}

	reliabilityWeight, performanceWeight, loadWeight, costWeight, capabilityWeight := routingWeights(cfg)

	minDuration, maxDuration := 0.0, 0.0
	minCost, maxCost := 0.0, 0.0
	minObsSpeed, maxObsSpeed := 0.0, 0.0
	minBench, maxBench := 0.0, 0.0
	maxSelections := 0
	firstDuration := true
	firstCost := true
	firstObsSpeed := true
	firstBench := true
	for _, idx := range healthy {
		candidate := plan.Candidates[idx]
		if candidate.AvgDurationMs > 0 {
			if firstDuration {
				minDuration, maxDuration = candidate.AvgDurationMs, candidate.AvgDurationMs
				firstDuration = false
			} else {
				if candidate.AvgDurationMs < minDuration {
					minDuration = candidate.AvgDurationMs
				}
				if candidate.AvgDurationMs > maxDuration {
					maxDuration = candidate.AvgDurationMs
				}
			}
		}
		if candidate.AvgCostPer1KTok != nil {
			cost := *candidate.AvgCostPer1KTok
			if firstCost {
				minCost, maxCost = cost, cost
				firstCost = false
			} else {
				if cost < minCost {
					minCost = cost
				}
				if cost > maxCost {
					maxCost = cost
				}
			}
		}
		if candidate.ObservedTokensPerSec > 0 {
			if firstObsSpeed {
				minObsSpeed, maxObsSpeed = candidate.ObservedTokensPerSec, candidate.ObservedTokensPerSec
				firstObsSpeed = false
			} else {
				if candidate.ObservedTokensPerSec < minObsSpeed {
					minObsSpeed = candidate.ObservedTokensPerSec
				}
				if candidate.ObservedTokensPerSec > maxObsSpeed {
					maxObsSpeed = candidate.ObservedTokensPerSec
				}
			}
		}
		if candidate.SWEBenchVerified > 0 {
			if firstBench {
				minBench, maxBench = candidate.SWEBenchVerified, candidate.SWEBenchVerified
				firstBench = false
			} else {
				if candidate.SWEBenchVerified < minBench {
					minBench = candidate.SWEBenchVerified
				}
				if candidate.SWEBenchVerified > maxBench {
					maxBench = candidate.SWEBenchVerified
				}
			}
		}
		if candidate.RecentSelections > maxSelections {
			maxSelections = candidate.RecentSelections
		}
	}

	for _, idx := range healthy {
		candidate := &plan.Candidates[idx]

		// Performance: prefer observed speed when available, fall back to session history latency.
		performanceScore := 0.5
		if !firstObsSpeed && candidate.ObservedTokensPerSec > 0 {
			if maxObsSpeed == minObsSpeed {
				performanceScore = 1.0
			} else {
				performanceScore = (candidate.ObservedTokensPerSec - minObsSpeed) / (maxObsSpeed - minObsSpeed)
			}
		} else if !firstDuration && candidate.AvgDurationMs > 0 {
			if maxDuration == minDuration {
				performanceScore = 1.0
			} else {
				performanceScore = 1 - ((candidate.AvgDurationMs - minDuration) / (maxDuration - minDuration))
			}
		}

		loadScore := 1.0
		if maxSelections > 0 {
			loadScore = 1 - (float64(candidate.RecentSelections) / float64(maxSelections))
		}

		costScore := 0.5
		if !firstCost && candidate.AvgCostPer1KTok != nil {
			if maxCost == minCost {
				costScore = 1.0
			} else {
				costScore = 1 - ((*candidate.AvgCostPer1KTok - minCost) / (maxCost - minCost))
			}
		}

		// Capability: normalize swe_bench_verified across healthy candidates.
		capScore := 0.5 // neutral when no data
		if !firstBench && candidate.SWEBenchVerified > 0 {
			if maxBench == minBench {
				capScore = 1.0
			} else {
				capScore = (candidate.SWEBenchVerified - minBench) / (maxBench - minBench)
			}
		}
		candidate.CapabilityScore = capScore

		priorityScore := 0.0
		if candidate.Priority > 0 {
			priorityScore = float64(candidate.Priority) / 1000
		}

		candidate.Score = candidate.Reliability*reliabilityWeight +
			performanceScore*performanceWeight +
			loadScore*loadWeight +
			costScore*costWeight +
			capScore*capabilityWeight +
			priorityScore

		if plan.scorer != nil {
			adjusted := plan.scorer.Score(candidate.Provider, candidate.Model, candidate.Score)
			if adjusted < 0 {
				candidate.Healthy = false
				candidate.Reason = "excluded by scorer"
				continue
			}
			candidate.Score = adjusted
		}
	}

	// Re-filter healthy after scorer may have excluded candidates.
	if plan.scorer != nil {
		filtered := healthy[:0]
		for _, idx := range healthy {
			if plan.Candidates[idx].Healthy {
				filtered = append(filtered, idx)
			}
		}
		healthy = filtered
		if len(healthy) == 0 {
			return nil
		}
	}

	sort.SliceStable(healthy, func(i, j int) bool {
		left := plan.Candidates[healthy[i]]
		right := plan.Candidates[healthy[j]]
		if left.Score != right.Score {
			return left.Score > right.Score
		}
		if left.RecentSelections != right.RecentSelections {
			return left.RecentSelections < right.RecentSelections
		}
		if left.Priority != right.Priority {
			return left.Priority > right.Priority
		}
		return left.Provider < right.Provider
	})

	bestScore := plan.Candidates[healthy[0]].Score
	bestTier := make([]int, 0, len(healthy))
	rest := make([]int, 0, len(healthy))
	for _, idx := range healthy {
		if abs(plan.Candidates[idx].Score-bestScore) < 0.01 {
			bestTier = append(bestTier, idx)
			continue
		}
		rest = append(rest, idx)
	}
	if len(bestTier) > 1 {
		offset := counter % len(bestTier)
		bestTier = append(bestTier[offset:], bestTier[:offset]...)
	}
	return append(bestTier, rest...)
}

func evaluateProviderCandidate(pc agentConfig.ProviderConfig, requestedModel, configuredModel string, probe providerModelProbe) (bool, string, string) {
	switch pc.Type {
	case "anthropic":
		if pc.APIKey == "" {
			return false, "", "missing API key"
		}
		if requestedModel != "" && configuredModel != "" {
			requestedFamily := modelFamily(requestedModel)
			configuredFamily := modelFamily(configuredModel)
			if requestedFamily != "" && configuredFamily != "" && requestedFamily != configuredFamily {
				return false, "", "requested model not compatible with provider"
			}
		}
		if configuredModel != "" {
			return true, configuredModel, "configured"
		}
		return true, requestedModel, "configured"
	default:
		if probe.err != nil {
			return false, "", probe.err.Error()
		}
		match := bestModelMatch(requestedModel, configuredModel, probe.models)
		if requestedModel != "" && match == "" {
			if configuredModel != "" && !sameModelIntent(requestedModel, configuredModel) && !modelcatalog.IsFastModel(configuredModel) {
				return true, configuredModel, "configured (unlisted)"
			}
			return false, "", "requested model unavailable"
		}
		if match == "" && configuredModel != "" && !modelcatalog.IsFastModel(configuredModel) {
			match = configuredModel
		}
		if match == "" {
			for _, model := range probe.models {
				if modelcatalog.IsFastModel(model) {
					continue
				}
				match = model
				break
			}
		}
		// Normalize bare model names to the server's canonical IDs.
		// This handles e.g. "qwen3-coder-next" → "qwen/qwen3-coder-next"
		// which is required for LM Studio JIT model loading.
		if match != "" {
			normalized, err := rootfizeau.NormalizeModelID(match, probe.models)
			if err != nil {
				return false, "", err.Error()
			}
			match = normalized
		}
		return true, match, fmt.Sprintf("inference-ready (%d models)", len(probe.models))
	}
}

func bestModelMatch(requestedModel, configuredModel string, listed []string) string {
	if requestedModel == "" {
		if configuredModel != "" && !modelcatalog.IsFastModel(configuredModel) {
			return configuredModel
		}
		for _, model := range listed {
			if !modelcatalog.IsFastModel(model) {
				return model
			}
		}
		return ""
	}
	if configuredModel != "" && sameModelIntent(requestedModel, configuredModel) {
		return configuredModel
	}
	for _, model := range listed {
		if sameModelIntent(requestedModel, model) {
			return model
		}
	}
	if configuredModel != "" {
		return requestedModel
	}
	return ""
}

func sameModelIntent(requestedModel, candidate string) bool {
	if modelcatalog.IsFastModel(requestedModel) || modelcatalog.IsFastModel(candidate) {
		return exactFastIdentity(requestedModel, candidate)
	}
	left := comparableModelName(requestedModel)
	right := comparableModelName(candidate)
	if left == "" || right == "" {
		return false
	}
	return left == right || strings.Contains(right, left) || strings.Contains(left, right)
}

// exactFastIdentity matches a Fast id only when the request names that same
// model. A request that already includes a vendor prefix must match the full
// candidate. A bare request matches the vendor-stripped candidate. Date
// suffixes and punctuation stay intact so a shorter sibling cannot match.
func exactFastIdentity(requested, candidate string) bool {
	req := strings.ToLower(strings.TrimSpace(requested))
	cand := strings.ToLower(strings.TrimSpace(candidate))
	if req == "" || cand == "" {
		return false
	}
	if strings.Contains(req, "/") {
		return req == cand
	}
	if slash := strings.LastIndex(cand, "/"); slash >= 0 {
		cand = cand[slash+1:]
	}
	return req == cand
}

func comparableModelName(model string) string {
	model = strings.ToLower(strings.TrimSpace(model))
	if slash := strings.LastIndex(model, "/"); slash >= 0 {
		model = model[slash+1:]
	}
	if idx := strings.LastIndex(model, "-20"); idx > 0 {
		model = model[:idx]
	}
	model = strings.TrimSuffix(model, "-latest")
	return model
}

func modelFamily(model string) string {
	model = strings.ToLower(model)
	switch {
	case strings.Contains(model, "claude"):
		return "claude"
	case strings.Contains(model, "qwen"):
		return "qwen"
	case strings.Contains(model, "gpt"):
		return "gpt"
	case strings.Contains(model, "gemini"):
		return "gemini"
	case strings.Contains(model, "llama"):
		return "llama"
	default:
		return ""
	}
}

func probeProviderModels(pc agentConfig.ProviderConfig, timeout time.Duration) providerModelProbe {
	if pc.Type == "anthropic" {
		if pc.APIKey == "" {
			return providerModelProbe{err: fmt.Errorf("missing API key")}
		}
		return providerModelProbe{}
	}
	if strings.TrimSpace(pc.BaseURL) == "" {
		return providerModelProbe{err: fmt.Errorf("no URL configured")}
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	models, err := rootfizeau.DiscoverModels(ctx, pc.BaseURL, pc.APIKey)
	if err != nil {
		return providerModelProbe{err: err}
	}
	return providerModelProbe{models: models}
}

func readSmartRoutingHistory(logDir, routeKey string, now time.Time, historyWindow time.Duration) (map[string]smartRouteHistory, error) {
	entries, err := os.ReadDir(logDir)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]smartRouteHistory{}, nil
		}
		return nil, fmt.Errorf("routing history: reading log dir: %w", err)
	}
	cutoff := now.Add(-historyWindow)
	loadCutoff := now.Add(-minDuration(historyWindow, defaultRoutingLoadWindow))
	type accumulator struct {
		successes        int
		failures         int
		durationMs       int64
		outputTokPerSSum float64
		costPer1KSum     float64
		costSamples      int
		recentSelections int
		lastSelectedAt   time.Time
	}
	accumulators := make(map[string]*accumulator)
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".jsonl" {
			continue
		}
		events, err := rootfizeau.ReadSessionEvents(filepath.Join(logDir, entry.Name()))
		if err != nil {
			continue
		}
		for _, event := range events {
			if event.Type != rootfizeau.EventSessionEnd {
				continue
			}
			var end rootfizeau.SessionEndData
			if err := json.Unmarshal(event.Data, &end); err != nil {
				continue
			}
			if end.SelectedProvider == "" {
				continue
			}
			intent := end.RequestedModel
			if intent == "" {
				intent = end.ResolvedModel
			}
			if intent == "" {
				intent = end.Model
			}
			if routeKey != "" && intent != routeKey {
				continue
			}
			if event.Timestamp.Before(cutoff) {
				continue
			}
			acc := accumulators[end.SelectedProvider]
			if acc == nil {
				acc = &accumulator{}
				accumulators[end.SelectedProvider] = acc
			}
			if event.Timestamp.After(acc.lastSelectedAt) {
				acc.lastSelectedAt = event.Timestamp
			}
			if event.Timestamp.After(loadCutoff) {
				acc.recentSelections++
			}
			if end.Status == rootfizeau.StatusSuccess {
				acc.successes++
				acc.durationMs += end.DurationMs
				if end.DurationMs > 0 && end.Tokens.Output > 0 {
					acc.outputTokPerSSum += float64(end.Tokens.Output) / (float64(end.DurationMs) / 1000)
				}
				if end.CostUSD != nil && *end.CostUSD >= 0 && end.Tokens.Total > 0 {
					acc.costPer1KSum += (*end.CostUSD / float64(end.Tokens.Total)) * 1000
					acc.costSamples++
				}
			} else {
				acc.failures++
			}
		}
	}

	result := make(map[string]smartRouteHistory, len(accumulators))
	for provider, acc := range accumulators {
		stats := smartRouteHistory{
			Samples:          acc.successes + acc.failures,
			Successes:        acc.successes,
			Failures:         acc.failures,
			RecentSelections: acc.recentSelections,
			LastSelectedAt:   acc.lastSelectedAt,
		}
		if acc.successes > 0 {
			stats.AvgDurationMs = float64(acc.durationMs) / float64(acc.successes)
			stats.AvgOutputTokensPerS = acc.outputTokPerSSum / float64(acc.successes)
		}
		if acc.costSamples > 0 {
			value := acc.costPer1KSum / float64(acc.costSamples)
			stats.AvgKnownCostPer1KTok = &value
		}
		result[provider] = stats
	}
	return result, nil
}

func minDuration(left, right time.Duration) time.Duration {
	if left <= 0 {
		return right
	}
	if right <= 0 || left < right {
		return left
	}
	return right
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

// routeStatusComponents mirrors fizeau.RouteCandidateComponents in the
// route-status JSON envelope. Operators read these to answer "why did the
// router pick X?" without parsing the free-form Reason string.
type routeStatusComponents struct {
	Power                   int     `json:"power"`
	Cost                    float64 `json:"cost"`
	CostClass               string  `json:"cost_class,omitempty"`
	LatencyMS               float64 `json:"latency_ms"`
	SpeedTPS                float64 `json:"speed_tps"`
	Utilization             float64 `json:"utilization"`
	SuccessRate             float64 `json:"success_rate"`
	QuotaOK                 bool    `json:"quota_ok"`
	QuotaPercentUsed        int     `json:"quota_percent_used"`
	QuotaTrend              string  `json:"quota_trend,omitempty"`
	Capability              float64 `json:"capability"`
	ContextHeadroom         int     `json:"context_headroom"`
	StickyAffinity          float64 `json:"sticky_affinity"`
	PowerWeightedCapability float64 `json:"power_weighted_capability"`
	PowerHintFit            float64 `json:"power_hint_fit"`
	LatencyWeight           float64 `json:"latency_weight"`
	PlacementBonus          float64 `json:"placement_bonus"`
	QuotaBonus              float64 `json:"quota_bonus"`
	MarginalCostPenalty     float64 `json:"marginal_cost_penalty"`
	AvailabilityPenalty     float64 `json:"availability_penalty"`
	StaleSignalPenalty      float64 `json:"stale_signal_penalty"`
}

type routeStatusCandidate struct {
	Harness                       string                           `json:"harness,omitempty"`
	Provider                      string                           `json:"provider"`
	Billing                       rootfizeau.BillingModel          `json:"billing,omitempty"`
	ActualCashSpend               bool                             `json:"actual_cash_spend"`
	Endpoint                      string                           `json:"endpoint,omitempty"`
	ServerInstance                string                           `json:"server_instance,omitempty"`
	Model                         string                           `json:"model"`
	Score                         float64                          `json:"score"`
	CostUSDPer1kTokens            float64                          `json:"cost_usd_per_1k_tokens,omitempty"`
	ContextLength                 int                              `json:"context_length"`
	ContextSource                 string                           `json:"context_source"`
	Components                    routeStatusComponents            `json:"components"`
	ScoreComponents               map[string]float64               `json:"score_components,omitempty"`
	Utilization                   rootfizeau.RouteUtilizationState `json:"utilization,omitempty"`
	Eligible                      bool                             `json:"eligible"`
	FilterReason                  string                           `json:"filter_reason"`
	Reason                        string                           `json:"reason,omitempty"`
	CostSource                    string                           `json:"cost_source,omitempty"`
	EffectiveCost                 float64                          `json:"effective_cost"`
	EffectiveCostSource           string                           `json:"effective_cost_source,omitempty"`
	SourceStatus                  string                           `json:"source_status,omitempty"`
	AutoRoutable                  bool                             `json:"auto_routable,omitempty"`
	ExactPinOnly                  bool                             `json:"exact_pin_only,omitempty"`
	ExclusionReason               string                           `json:"exclusion_reason,omitempty"`
	SnapshotCapturedAt            time.Time                        `json:"snapshot_captured_at,omitempty"`
	HealthFreshnessAt             time.Time                        `json:"health_freshness_at,omitempty"`
	HealthFreshnessSource         string                           `json:"health_freshness_source,omitempty"`
	QuotaFreshnessAt              time.Time                        `json:"quota_freshness_at,omitempty"`
	QuotaFreshnessSource          string                           `json:"quota_freshness_source,omitempty"`
	ModelDiscoveryFreshnessAt     time.Time                        `json:"model_discovery_freshness_at,omitempty"`
	ModelDiscoveryFreshnessSource string                           `json:"model_discovery_freshness_source,omitempty"`
	Winner                        bool                             `json:"winner"`
}

type routeStatusPowerPolicy struct {
	PolicyName string `json:"policy_name,omitempty"`
	MinPower   int    `json:"min_power,omitempty"`
	MaxPower   int    `json:"max_power,omitempty"`
}

type routeStatusOutput struct {
	Policy                 string                           `json:"policy,omitempty"`
	Model                  string                           `json:"model,omitempty"`
	Provider               string                           `json:"provider,omitempty"`
	Harness                string                           `json:"harness,omitempty"`
	MinPower               int                              `json:"min_power,omitempty"`
	MaxPower               int                              `json:"max_power,omitempty"`
	PowerPolicy            routeStatusPowerPolicy           `json:"power_policy,omitempty"`
	SnapshotCapturedAt     time.Time                        `json:"snapshot_captured_at,omitempty"`
	SelectedEndpoint       string                           `json:"selected_endpoint,omitempty"`
	SelectedServerInstance string                           `json:"selected_server_instance,omitempty"`
	Sticky                 rootfizeau.RouteStickyState      `json:"sticky,omitempty"`
	Utilization            rootfizeau.RouteUtilizationState `json:"utilization,omitempty"`
	Winner                 *routeStatusCandidate            `json:"winner,omitempty"`
	Candidates             []routeStatusCandidate           `json:"candidates"`
	Error                  string                           `json:"error,omitempty"`
}

// cmdRouteStatus reports the routing engine's eligible-candidate trace for a
// requested intent (per ADR-005 §5). It calls service.ResolveRoute rather than
// enumerating route tables; score components and filter reasons come from the
// engine itself, not a parallel CLI implementation.
func cmdRouteStatus(workDir string, args []string) int {
	fs := flag.NewFlagSet("route-status", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	policy := fs.String("policy", "", "Routing policy (named power shortcut; use --min-power / --max-power for exact bounds)")
	model := fs.String("model", "", "Pin a specific model")
	provider := fs.String("provider", "", "Pin a specific provider")
	minPower := fs.Int("min-power", 0, "Minimum catalog model power for automatic routing")
	maxPower := fs.Int("max-power", 0, "Maximum catalog model power for automatic routing")
	jsonOut := fs.Bool("json", false, "Output JSON")
	overrides := fs.Bool("overrides", false, "Print override_class_breakdown over a time window (ADR-006). "+
		"Operator-driven feedback loop; automatic learning is a future ADR. "+
		"Buckets with high override count and high outcome success rate suggest auto-routing is "+
		"picking suboptimally for that prompt class. Buckets with high override count and low "+
		"outcome success rate suggest users are pinning out of habit; consider UI nudges.")
	since := fs.String("since", "", "Time window for --overrides mode (Go duration, e.g. 24h, 168h). Default 7d (168h).")
	axis := fs.String("axis", "", "With --overrides, filter breakdown rows to overrides on this axis (harness|provider|model).")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	if *overrides {
		return cmdRouteStatusOverrides(workDir, *since, *axis, *jsonOut)
	}
	if err := rootfizeau.ValidatePowerBounds(*minPower, *maxPower); err != nil {
		fmt.Fprintf(os.Stderr, "error: %s\n", err)
		return 2
	}

	cfg, err := agentConfig.Load(workDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %s\n", err)
		return 1
	}

	svc, err := rootfizeau.New(rootfizeau.ServiceOptions{
		ServiceConfig: agentConfig.NewServiceConfig(cfg, workDir),
		SessionLogDir: sessionLogDir(workDir, cfg),
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %s\n", err)
		return 1
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	decision, resolveErr := svc.ResolveRoute(ctx, rootfizeau.RouteRequest{
		Policy:   *policy,
		Model:    *model,
		Provider: *provider,
		MinPower: *minPower,
		MaxPower: *maxPower,
	})

	out := routeStatusOutput{
		Policy:   *policy,
		Model:    *model,
		Provider: *provider,
		MinPower: *minPower,
		MaxPower: *maxPower,
		PowerPolicy: routeStatusPowerPolicy{
			PolicyName: *policy,
			MinPower:   *minPower,
			MaxPower:   *maxPower,
		},
		Candidates: []routeStatusCandidate{},
	}
	if resolveErr != nil {
		out.Error = resolveErr.Error()
	}
	if decision != nil {
		out.SnapshotCapturedAt = decision.SnapshotCapturedAt
		out.SelectedEndpoint = decision.Endpoint
		out.SelectedServerInstance = decision.ServerInstance
		out.Sticky = decision.Sticky
		out.Utilization = decision.Utilization
		out.PowerPolicy = routeStatusPowerPolicy{
			PolicyName: decision.PowerPolicy.PolicyName,
			MinPower:   decision.PowerPolicy.MinPower,
			MaxPower:   decision.PowerPolicy.MaxPower,
		}
		winnerSet := decision.Harness != "" || decision.Provider != "" || decision.Model != ""
		for _, c := range decision.Candidates {
			entry := routeStatusCandidate{
				Harness:                       c.Harness,
				Provider:                      c.Provider,
				Billing:                       c.Billing,
				ActualCashSpend:               c.ActualCashSpend,
				Endpoint:                      c.Endpoint,
				ServerInstance:                c.ServerInstance,
				Model:                         c.Model,
				Score:                         c.Score,
				CostUSDPer1kTokens:            c.CostUSDPer1kTokens,
				ContextLength:                 c.ContextLength,
				ContextSource:                 c.ContextSource,
				Eligible:                      c.Eligible,
				FilterReason:                  c.FilterReason,
				Reason:                        c.Reason,
				CostSource:                    c.CostSource,
				EffectiveCost:                 c.EffectiveCost,
				EffectiveCostSource:           c.EffectiveCostSource,
				SourceStatus:                  c.SourceStatus,
				AutoRoutable:                  c.AutoRoutable,
				ExactPinOnly:                  c.ExactPinOnly,
				ExclusionReason:               c.ExclusionReason,
				SnapshotCapturedAt:            c.SnapshotCapturedAt,
				HealthFreshnessAt:             c.HealthFreshnessAt,
				HealthFreshnessSource:         c.HealthFreshnessSource,
				QuotaFreshnessAt:              c.QuotaFreshnessAt,
				QuotaFreshnessSource:          c.QuotaFreshnessSource,
				ModelDiscoveryFreshnessAt:     c.ModelDiscoveryFreshnessAt,
				ModelDiscoveryFreshnessSource: c.ModelDiscoveryFreshnessSource,
				Utilization:                   c.Utilization,
				ScoreComponents:               c.ScoreComponents,
				Components: routeStatusComponents{
					Power:                   c.Components.Power,
					Cost:                    c.Components.Cost,
					CostClass:               c.Components.CostClass,
					LatencyMS:               c.Components.LatencyMS,
					SpeedTPS:                c.Components.SpeedTPS,
					Utilization:             c.Components.Utilization,
					SuccessRate:             c.Components.SuccessRate,
					QuotaOK:                 c.Components.QuotaOK,
					QuotaPercentUsed:        c.Components.QuotaPercentUsed,
					QuotaTrend:              c.Components.QuotaTrend,
					Capability:              c.Components.Capability,
					ContextHeadroom:         c.Components.ContextHeadroom,
					StickyAffinity:          c.Components.StickyAffinity,
					PowerWeightedCapability: c.Components.PowerWeightedCapability,
					PowerHintFit:            c.Components.PowerHintFit,
					LatencyWeight:           c.Components.LatencyWeight,
					PlacementBonus:          c.Components.PlacementBonus,
					QuotaBonus:              c.Components.QuotaBonus,
					MarginalCostPenalty:     c.Components.MarginalCostPenalty,
					AvailabilityPenalty:     c.Components.AvailabilityPenalty,
					StaleSignalPenalty:      c.Components.StaleSignalPenalty,
				},
			}
			if winnerSet && out.Winner == nil &&
				c.Harness == decision.Harness &&
				c.Provider == decision.Provider &&
				c.Model == decision.Model {
				entry.Winner = true
				w := entry
				out.Winner = &w
			}
			out.Candidates = append(out.Candidates, entry)
		}
	}

	if *jsonOut {
		data, _ := json.MarshalIndent(out, "", "  ")
		fmt.Println(string(data))
		if resolveErr != nil && (decision == nil || decision.Harness == "") {
			return 1
		}
		return 0
	}

	if out.Policy != "" {
		fmt.Printf("Policy: %s\n", out.Policy)
	}
	if out.PowerPolicy.PolicyName != "" || out.PowerPolicy.MinPower > 0 || out.PowerPolicy.MaxPower > 0 {
		fmt.Printf("Power policy: policy=%s", labelOrUnknown(out.PowerPolicy.PolicyName))
		if out.PowerPolicy.MinPower > 0 {
			fmt.Printf(" min=%d", out.PowerPolicy.MinPower)
		}
		if out.PowerPolicy.MaxPower > 0 {
			fmt.Printf(" max=%d", out.PowerPolicy.MaxPower)
		}
		fmt.Println()
	}
	if out.Model != "" {
		fmt.Printf("Model: %s\n", out.Model)
	}
	if !out.SnapshotCapturedAt.IsZero() {
		fmt.Printf("Snapshot captured at: %s\n", out.SnapshotCapturedAt.Format(time.RFC3339))
	}
	if out.MinPower > 0 {
		fmt.Printf("Min Power: %d\n", out.MinPower)
	}
	if out.MaxPower > 0 {
		fmt.Printf("Max Power: %d\n", out.MaxPower)
	}
	if out.Winner != nil {
		fmt.Printf("Winner: %s/%s/%s endpoint=%s score=%.2f actual_cash_spend=%t effective_cost=%.4f effective_cost_source=%s\n",
			out.Winner.Harness, out.Winner.Provider, out.Winner.Model, out.Winner.Endpoint, out.Winner.Score,
			out.Winner.ActualCashSpend, out.Winner.EffectiveCost, labelOrUnknown(out.Winner.EffectiveCostSource))
	}
	if out.SelectedEndpoint != "" {
		fmt.Printf("Selected endpoint: %s\n", out.SelectedEndpoint)
	}
	if out.SelectedServerInstance != "" {
		fmt.Printf("Selected server instance: %s\n", out.SelectedServerInstance)
	}
	if out.Sticky.KeyPresent || out.Sticky.Assignment != "" || out.Sticky.Reason != "" {
		fmt.Printf("Sticky: key=%s assignment=%s", stickyLabel(out.Sticky.KeyPresent), labelOrUnknown(out.Sticky.Assignment))
		if out.Sticky.Reason != "" {
			fmt.Printf(" reason=%s", out.Sticky.Reason)
		}
		if out.Sticky.Bonus != 0 {
			fmt.Printf(" bonus=%.2f", out.Sticky.Bonus)
		}
		fmt.Println()
	}
	if out.Utilization.Source != "" || out.Utilization.Freshness != "" || out.Utilization.ActiveRequests != nil || out.Utilization.QueuedRequests != nil || out.Utilization.MaxConcurrency != nil || out.Utilization.CachePressure != nil {
		fmt.Printf("Utilization: source=%s freshness=%s", labelOrUnknown(out.Utilization.Source), labelOrUnknown(out.Utilization.Freshness))
		if out.Utilization.ActiveRequests != nil {
			fmt.Printf(" active=%d", *out.Utilization.ActiveRequests)
		}
		if out.Utilization.QueuedRequests != nil {
			fmt.Printf(" queued=%d", *out.Utilization.QueuedRequests)
		}
		if out.Utilization.MaxConcurrency != nil {
			fmt.Printf(" max=%d", *out.Utilization.MaxConcurrency)
		}
		if out.Utilization.CachePressure != nil {
			fmt.Printf(" cache_pressure=%.2f", *out.Utilization.CachePressure)
		}
		fmt.Println()
	}
	if resolveErr != nil {
		fmt.Fprintf(os.Stderr, "error: %s\n", resolveErr)
	}
	fmt.Printf("%-10s %-12s %-14s %-10s %-12s %-14s %-16s %-32s %-5s %-5s %-9s %-10s %-10s %-12s %-20s %-10s %s\n",
		"HARNESS", "PROVIDER", "ENDPOINT", "BILLING", "ACTUAL_SPEND", "EFFECTIVE_COST", "EFFECTIVE_SRC", "MODEL", "ELIG", "POWER", "SCORE", "LATENCY", "SUCCESS", "source_status", "FRESHNESS", "SELECTED", "FILTER_REASON")
	for _, c := range out.Candidates {
		elig := "no"
		if c.Eligible {
			elig = "yes"
		}
		selected := "-"
		if c.Winner {
			selected = "yes"
		}
		fmt.Printf("%-10s %-12s %-14s %-10s %-12t %-14.4f %-16s %-32s %-5s %-5d %-9.2f %-10.0f %-10.2f %-10s %-20s %-10s %s\n",
			c.Harness,
			c.Provider,
			truncate(c.Endpoint, 14),
			c.Billing,
			c.ActualCashSpend,
			c.EffectiveCost,
			labelOrUnknown(c.EffectiveCostSource),
			truncate(c.Model, 32),
			elig,
			c.Components.Power,
			c.Score,
			c.Components.LatencyMS,
			c.Components.SuccessRate,
			labelOrUnknown(c.SourceStatus),
			freshnessSummary(c),
			selected,
			c.FilterReason,
		)
	}
	if resolveErr != nil && (decision == nil || decision.Harness == "") {
		return 1
	}
	return 0
}

func orderedCandidates(plan smartRoutePlan) []smartRouteCandidate {
	if len(plan.Candidates) == 0 {
		return nil
	}
	ordered := make([]smartRouteCandidate, 0, len(plan.Candidates))
	seen := make(map[int]struct{}, len(plan.Candidates))
	for _, idx := range plan.Order {
		if idx < 0 || idx >= len(plan.Candidates) {
			continue
		}
		ordered = append(ordered, plan.Candidates[idx])
		seen[idx] = struct{}{}
	}
	for idx, candidate := range plan.Candidates {
		if _, ok := seen[idx]; ok {
			continue
		}
		ordered = append(ordered, candidate)
	}
	return ordered
}

func truncate(value string, n int) string {
	if n <= 0 || len(value) <= n {
		return value
	}
	if n <= 2 {
		return value[:n]
	}
	return value[:n-2] + ".."
}

func stickyLabel(present bool) string {
	if present {
		return "present"
	}
	return "absent"
}

func labelOrUnknown(v string) string {
	if v == "" {
		return "unknown"
	}
	return v
}

func freshnessSummary(c routeStatusCandidate) string {
	parts := make([]string, 0, 4)
	if !c.SnapshotCapturedAt.IsZero() {
		parts = append(parts, "snapshot_captured_at="+c.SnapshotCapturedAt.Format(time.RFC3339))
	}
	if !c.HealthFreshnessAt.IsZero() || c.HealthFreshnessSource != "" {
		parts = append(parts, "health_freshness_at="+formatTimeOrUnknown(c.HealthFreshnessAt))
		parts = append(parts, "health_freshness_source="+labelOrUnknown(c.HealthFreshnessSource))
	}
	if !c.QuotaFreshnessAt.IsZero() || c.QuotaFreshnessSource != "" {
		parts = append(parts, "quota_freshness_at="+formatTimeOrUnknown(c.QuotaFreshnessAt))
		parts = append(parts, "quota_freshness_source="+labelOrUnknown(c.QuotaFreshnessSource))
	}
	if !c.ModelDiscoveryFreshnessAt.IsZero() || c.ModelDiscoveryFreshnessSource != "" {
		parts = append(parts, "model_discovery_freshness_at="+formatTimeOrUnknown(c.ModelDiscoveryFreshnessAt))
		parts = append(parts, "model_discovery_freshness_source="+labelOrUnknown(c.ModelDiscoveryFreshnessSource))
	}
	if len(parts) == 0 {
		return "unknown"
	}
	return strings.Join(parts, " ")
}

func formatTimeOrUnknown(v time.Time) string {
	if v.IsZero() {
		return "unknown"
	}
	return v.UTC().Format(time.RFC3339)
}
