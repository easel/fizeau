package core

import "github.com/easel/fizeau/internal/tokenpricing"

type ModelPricing = tokenpricing.ModelPricing
type PricingTable = tokenpricing.PricingTable

// DefaultPricing contains built-in pricing for common models.
var DefaultPricing = PricingTable{
	// Anthropic (cache rates: read/write per million tokens)
	"claude-sonnet-4-20250514": {InputPerMTok: 3.00, OutputPerMTok: 15.00, CacheReadPerM: 0.30, CacheWritePerM: 3.75},
	"claude-haiku-4-20250414":  {InputPerMTok: 0.80, OutputPerMTok: 4.00, CacheReadPerM: 0.08, CacheWritePerM: 1.00},
	"claude-opus-4-20250515":   {InputPerMTok: 15.00, OutputPerMTok: 75.00, CacheReadPerM: 1.50, CacheWritePerM: 18.75},

	// OpenAI
	"gpt-4o":      {InputPerMTok: 2.50, OutputPerMTok: 10.00},
	"gpt-4o-mini": {InputPerMTok: 0.15, OutputPerMTok: 0.60},
	"gpt-4.1":     {InputPerMTok: 2.00, OutputPerMTok: 8.00},
	"o3-mini":     {InputPerMTok: 1.10, OutputPerMTok: 4.40},

	// Local models (free)
	"qwen3.5-7b":   {InputPerMTok: 0, OutputPerMTok: 0},
	"llama-3.2-8b": {InputPerMTok: 0, OutputPerMTok: 0},
}
