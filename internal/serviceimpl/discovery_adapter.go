package serviceimpl

import (
	"github.com/easel/fizeau/internal/endpoint"
	"github.com/easel/fizeau/internal/sdk/openaicompat"
)

func ModelDiscovery() endpoint.Discovery {
	return endpoint.Discovery{DiscoverOpenAI: openaicompat.DiscoverModels}
}
