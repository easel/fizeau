# Design Note: Splitting Cost Management and Benchmarking from Fizeau

**Question:** Should Fizeau's benchmarking and cost-management surfaces (model-versus-cost database, benchmark results, price table, and usage/cost fit) be split from the agent runtime so Orca tools—Dispatcher placement, `erg` usage work, and a measure script—can consume them?

## Current Coupling

Only the bundle publisher `catalogdist` (`github.com/easel/fizeau/catalogdist` and `cmd/catalogdist`) is exported outside the runtime today; almost all catalog, pricing, usage, and benchmark code lives under `internal/`, unreachable from external Go modules except through the heavy root `github.com/easel/fizeau` facade or the `fiz` CLI (`agentcli` / `cmd/fiz`, which also exposes the OpenRouter HTTP pricing updater `internal/modelcatalog/openrouter.go`):

- **Catalog & price table (`internal/modelcatalog`, `catalogdist`):** `internal/modelcatalog` embeds `internal/modelcatalog/catalog/models.yaml` (list/cache prices, `swe_bench_verified`, `live_code_bench`, `power`, `power_provenance`, policies), imports `internal/reasoning`, `internal/sampling`, `net/http`, and `gopkg.in/yaml.v3`, and owns `FetchOpenRouterPricing` / `UpdateManifestPricing` (`internal/modelcatalog/openrouter.go`, using only stdlib `net/http` and `gopkg.in/yaml.v3`). `catalogdist` distributes versioned bundles (`models.yaml`, `models.sha256`, `index.json`), while `internal/` blocks direct Go imports of `modelcatalog`.
- **Pricing math & agent loop (`internal/core`):** `internal/core/pricing.go` owns `ModelPricing`, `PricingTable`, `DefaultPricing`, `EstimateCost`, `EstimateCostWithCache`, and `LoadCatalogPricing`, co-located with the agent loop and `telemetry`.
- **Usage & observations (`internal/session`, `internal/observations`):** `internal/session/pricing.go` aliases `internal/core`, and `internal/session/usage.go` (`AggregateUsage`) imports `internal/core`, `internal/harnesses`, and `internal/safefs`. `internal/observations` imports `internal/core`, `internal/session`, `internal/productinfo`, and `internal/safefs`.
- **Benchmarks & comparison (`internal/comparison`, `internal/benchmark/*`, `cmd/bench`, `scripts/benchmark`):** `internal/benchmark/evidence`, `profile`, and `runtimeprops` are mostly leaf packages, whereas `internal/comparison` and `internal/benchmark/external/termbench` import root `fizeau` (and `internal/harnesses`). `cmd/bench` links root `fizeau`, `internal/config`, and `internal/harnesses`. Meanwhile, `scripts/benchmark/select_terminalbench_subset.py` reads `models.yaml` directly, and results live in `docs/benchmarks/data/*.json` and `website/static/data/`.

Placement and cost tools only need tiers (premium planning/review tiers like Claude Opus/Sonnet or Gemini 4 Neon vs. cheap workhorses like Gemini 4 Hydrogen, excluding deprecated Fast variants), list rates, and token-to-USD fit—not provider SDKs or PTY harnesses.

## Options

### Option 1: Separate Go Module in the Same Repo
Extract catalog loading, pricing math, and usage/benchmark types from `internal/modelcatalog`, `internal/core/pricing.go`, and `internal/session/usage.go` into a sibling Go module (e.g., `costdb/go.mod`) imported by root `fizeau`.
- **Effort:** Medium—untangle `internal/core` pricing from `telemetry`, `internal/session` from `internal/harnesses`, and `internal/comparison` from root `fizeau` DTOs.
- **What `erg` and Dispatcher call:** Direct Go APIs (`PricingFor`, `EstimateCostWithCache`, tier lookups, cost-fit). Measure scripts still wrap a CLI or `go run`.
- **Release & versioning burden:** High—submodule tags (`costdb/vX.Y.Z`) must be released and bumped in `fizeau`, `erg`, and Dispatcher separately from root tags.
- **Risks:** Multi-module `replace`/`go.work` friction and tag skew against Fizeau's runtime routing.

### Option 2: Separate Repository
Move `models.yaml`, `catalogdist`, benchmark aggregates, and pricing/cost-fit code into a dedicated repo imported by Fizeau, `erg`, Dispatcher, and measure scripts.
- **Effort:** High—new repo, CI, release pipeline, and migrating embedded catalog/benchmark contracts out of tree.
- **What `erg` and Dispatcher call:** External Go module or published data bundles; measure scripts commit directly to the data repo.
- **Release & versioning burden:** Highest—every price update (Grok 4.6/4.7, Gemini 4 Neon/Hydrogen once published) or Fast deprecation needs a data-repo release plus bumps across all consumers.
- **Risks:** Schema and tier drift between Fizeau's router (`internal/routing`) and the external repo.

### Option 3: Data Files Plus a Small CLI
Keep `internal/modelcatalog/catalog/models.yaml`, `catalogdist`, and `docs/benchmarks/data/*.json` as Fizeau's versioned source of truth with CLI access. Data distribution (`models.yaml`, `catalogdist`, benchmark JSON) is already lightweight and runtime-free; extracting a runtime-free `costfit` CLI is **not**, because existing `fiz` commands (`fiz catalog`, `fiz usage`) go through `agentcli` (pulling the full service/runtime graph) and `PricingTable` / `EstimateCostWithCache` / `AggregateUsage` sit inside `internal/core` and `internal/session`.
- **Effort:** Low for data distribution (`catalogdist`, `models.yaml`, JSON) or reusing `fiz ... --format json` via `agentcli`; Medium for a standalone runtime-free `costfit` binary, which requires factoring pricing/usage math out of `internal/core` and `internal/session`.
- **What `erg` and Dispatcher call:** Measure scripts read `models.yaml` and benchmark JSON directly; `erg` and Dispatcher sync `catalogdist` bundles or call `fiz` / a factored `costfit` CLI (`--format json`) and cache results in-process.
- **Release & versioning burden:** Lowest—one repo and release cadence (`catalog_version` + Fizeau tags).
- **Risks:** Subprocess overhead if uncached; until pricing math leaves `internal/core`, callers accept `agentcli` binary weight or compute token-to-USD math from synced data.

## Recommendation

Choose **Option 3 (data files plus a small CLI)** now. Pricing tables, tier classifications (premium Opus/Sonnet/Gemini 4 Neon vs. cheap Gemini 4 Hydrogen, plus deprecated Fast exclusions), `costUsdTick` calibration, and benchmark outputs are still evolving quickly; multi-module or multi-repo splits add versioning friction prematurely. Start with the lightweight `catalogdist` / `models.yaml` / JSON boundary (plus `fiz catalog models --format json` where `agentcli` weight is acceptable), and factor `internal/core/pricing.go` and `internal/session/usage.go` out of the runtime only when `erg` or Dispatcher needs a standalone `costfit` binary or an exported package inside the **same** `go.mod`.
