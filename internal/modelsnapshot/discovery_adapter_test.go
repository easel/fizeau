package modelsnapshot

import (
	"github.com/easel/fizeau/internal/endpoint"
	"github.com/easel/fizeau/internal/sdk/openaicompat"
)

var testDiscovery = endpoint.Discovery{DiscoverOpenAI: openaicompat.DiscoverModels}
