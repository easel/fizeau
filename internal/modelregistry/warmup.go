package modelregistry

import (
	"context"
	"sort"

	"github.com/easel/fizeau/internal/config"
	"github.com/easel/fizeau/internal/discoverycache"
	"github.com/easel/fizeau/internal/modelcatalog"
)

// RefreshScope names the synchronous snapshot refresh scopes exposed to
// long-running callers.
type RefreshScope string

const (
	RefreshRouting RefreshScope = "routing"
	RefreshAll     RefreshScope = "all"
)

// Warmup is the public synchronous refresh entrypoint for callers that want
// to keep the assembled snapshot fresh from a heartbeat.
func Warmup(ctx context.Context, cfg *config.Config, cat *modelcatalog.Catalog, cache *discoverycache.Cache, discovery Discovery) (ModelSnapshot, error) {
	return RefreshModels(ctx, cfg, cat, cache, RefreshRouting, discovery, nil)
}

// RefreshModels synchronously rebuilds the snapshot after refreshing stale
// cache-backed fields through the coordinated refresh path.
func RefreshModels(ctx context.Context, cfg *config.Config, cat *modelcatalog.Catalog, cache *discoverycache.Cache, scope RefreshScope, discovery Discovery, refreshSignal func(context.Context, string, string, string)) (ModelSnapshot, error) {
	switch scope {
	case RefreshRouting:
		return AssembleWithOptions(ctx, cfg, cat, cache, AssembleOptions{Discovery: discovery, Refresh: RefreshForce})
	case RefreshAll:
		if _, err := AssembleWithOptions(ctx, cfg, cat, cache, AssembleOptions{Discovery: discovery, Refresh: RefreshForce}); err != nil {
			return ModelSnapshot{}, err
		}
		refreshRuntimeSignals(ctx, cfg, cache, refreshSignal)
		return AssembleWithOptions(ctx, cfg, cat, cache, AssembleOptions{Discovery: discovery, Refresh: RefreshNone})
	default:
		return AssembleWithOptions(ctx, cfg, cat, cache, AssembleOptions{Discovery: discovery, Refresh: RefreshForce})
	}
}

func refreshRuntimeSignals(ctx context.Context, cfg *config.Config, cache *discoverycache.Cache, refreshSignal func(context.Context, string, string, string)) {
	if ctx == nil || cfg == nil || cache == nil || refreshSignal == nil {
		return
	}
	providers := enumerateProviders(cfg)
	names := make([]string, 0, len(providers))
	for name := range providers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, providerName := range names {
		pcfg := providers[providerName]
		refreshSignal(ctx, providerName, normalizeProviderType(pcfg.Type), firstBaseURL(pcfg))
	}
}
