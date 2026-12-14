package catalog

import (
	"context"

	"github.com/easel/fizeau/internal/discoverycache"
	"github.com/easel/fizeau/internal/endpoint"
	"github.com/easel/fizeau/internal/modelregistry"
	"github.com/easel/fizeau/internal/providermodel"
)

type InventoryConfig = modelregistry.Config
type InventoryProvider = providermodel.ProviderConfig
type InventoryEndpoint = providermodel.ProviderEndpoint
type InventoryOptions = modelregistry.AssembleOptions
type InventoryDiscovery = modelregistry.Discovery
type DiscoverySnapshot = endpoint.ModelSnapshot
type InventoryCache = discoverycache.Cache
type InventorySource = discoverycache.Source
type RefreshMode = modelregistry.RefreshMode
type RefreshScope = modelregistry.RefreshScope
type ModelSnapshot = modelregistry.ModelSnapshot
type KnownModel = modelregistry.KnownModel
type SourceMeta = modelregistry.SourceMeta
type ModelStatus = modelregistry.ModelStatus

const (
	RefreshNone       = modelregistry.RefreshNone
	RefreshBackground = modelregistry.RefreshBackground
	RefreshForce      = modelregistry.RefreshForce
	RefreshIfStale    = modelregistry.RefreshIfStale
	RefreshRouting    = modelregistry.RefreshRouting
	RefreshAll        = modelregistry.RefreshAll
	StatusAvailable   = modelregistry.StatusAvailable
	StatusRateLimited = modelregistry.StatusRateLimited
	StatusUnknown     = modelregistry.StatusUnknown
	StatusUnreachable = modelregistry.StatusUnreachable
)

// AssembleInventory builds a snapshot from the supplied provider configuration and evidence.
func AssembleInventory(ctx context.Context, cfg *InventoryConfig, cat *Catalog, cache *InventoryCache, opts InventoryOptions) (ModelSnapshot, error) {
	return modelregistry.AssembleWithOptions(ctx, cfg, cat, cache, opts)
}

// RefreshInventory refreshes the selected scope before assembling a snapshot.
func RefreshInventory(ctx context.Context, cfg *InventoryConfig, cat *Catalog, cache *InventoryCache, scope RefreshScope, discovery InventoryDiscovery, refreshSignal func(context.Context, string, string, string)) (ModelSnapshot, error) {
	return modelregistry.RefreshModels(ctx, cfg, cat, cache, scope, discovery, refreshSignal)
}

// InventorySources returns the discovery sources associated with the configuration.
func InventorySources(cfg *InventoryConfig) []InventorySource {
	return modelregistry.ActiveSources(cfg)
}
