package tokenpricing

// ModelPricing holds per-million-token costs for a model.
type ModelPricing struct {
	InputPerMTok   float64 `json:"input_per_mtok"`
	OutputPerMTok  float64 `json:"output_per_mtok"`
	CacheReadPerM  float64 `json:"cache_read_per_m,omitempty"`
	CacheWritePerM float64 `json:"cache_write_per_m,omitempty"`
}

// PricingTable maps model IDs to their pricing.
type PricingTable map[string]ModelPricing

// EstimateCost returns the estimated cost in USD for the given token usage.
// Returns -1 if the model is not in the pricing table (unknown).
// Returns 0 if the model is free (local).
func (pt PricingTable) EstimateCost(model string, inputTokens, outputTokens int) float64 {
	pricing, ok := pt[model]
	if !ok {
		return -1
	}
	inputCost := float64(inputTokens) / 1_000_000 * pricing.InputPerMTok
	outputCost := float64(outputTokens) / 1_000_000 * pricing.OutputPerMTok
	return inputCost + outputCost
}

// EstimateCostWithCache returns the estimated cost in USD including prompt
// caching charges. Returns -1 if the model is not in the pricing table.
// Returns 0 if the model is free. Models without cache rates simply add $0
// for the cache tokens (zero rates).
func (pt PricingTable) EstimateCostWithCache(model string, inputTokens, outputTokens, cacheReadTokens, cacheWriteTokens int) float64 {
	pricing, ok := pt[model]
	if !ok {
		return -1
	}
	inputCost := float64(inputTokens) / 1_000_000 * pricing.InputPerMTok
	outputCost := float64(outputTokens) / 1_000_000 * pricing.OutputPerMTok
	cacheReadCost := float64(cacheReadTokens) / 1_000_000 * pricing.CacheReadPerM
	cacheWriteCost := float64(cacheWriteTokens) / 1_000_000 * pricing.CacheWritePerM
	return inputCost + outputCost + cacheReadCost + cacheWriteCost
}
