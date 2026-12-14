package serviceimpl

import (
	"github.com/easel/fizeau/internal/endpoint"
	"github.com/easel/fizeau/internal/execmodel"
	"github.com/easel/fizeau/internal/harnesses"
	"github.com/easel/fizeau/internal/harnesses/builtin"
	"github.com/easel/fizeau/internal/routehealth"
	"github.com/easel/fizeau/internal/sdk/openaicompat"
)

func LegacyProbeLookup(lookup func(string) harnesses.Harness) routehealth.ProbeLookup {
	return func(name string) (execmodel.QuotaProbe, execmodel.AccountProbe) {
		runner := lookup(name)
		quotaProbe, _ := runner.(harnesses.QuotaHarness)
		accountProbe, _ := runner.(harnesses.AccountHarness)
		return quotaProbe, accountProbe
	}
}

func LegacyQuotaProbe(name string) execmodel.QuotaProbe {
	probe, _ := builtin.New(name).(harnesses.QuotaHarness)
	return probe
}

func ModelDiscovery() endpoint.Discovery {
	return endpoint.Discovery{
		DiscoverOpenAI: openaicompat.DiscoverModels,
		SnapshotSource: func(target string) (endpoint.ModelSnapshot, error) {
			snapshot, err := harnesses.CachedModelDiscoverySnapshot(target, harnesses.EmbeddedDiscoverySource)
			return endpoint.ModelSnapshot{
				CapturedAt:      snapshot.CapturedAt,
				Models:          snapshot.Models,
				ReasoningLevels: snapshot.ReasoningLevels,
				Source:          snapshot.Source,
			}, err
		},
	}
}
