# Design Note: Splitting Cost Management and Benchmarking from Fizeau

**Question:** Should Fizeau's benchmarking and cost-management surfaces (model-versus-cost database, benchmark results, price table, and usage/cost fit) be split from the agent runtime so Orca tools—Dispatcher placement, `erg` usage work, and a measure script—can consume them?

## Current Coupling

Most cost, catalog, and benchmark logic sits under `internal/`, unreachable from external Go modules except via the heavy root `github.com/easel/fizeau` facade or the `fiz` CLI (`agentcli` / `cmd/fiz`):

- **Catalog & price table (`internal/modelcatalog`):** Embeds `internal/modelcatalog/catalog/models.yaml` (list/cache prices, `swe_bench_verified`, `live_code_bench`, `power`, `power_provenance`, and policies). Its imports are lightweight (`internal/reasoning`, `internal/sampling`, `gopkg.in/yaml.v3`), and `catalogdist` exports bundle publishing (`models.yaml`, `models.sha256`, `index.json`), yet `internal/` blocks direct Go imports.
- **Pricing math & agent loop (`internal/core`):** `internal/core/pricing.go` owns `ModelPricing`, `PricingTable`, `DefaultPricing`, `EstimateCost`, `EstimateCostWithCache`, and `LoadCatalogPricing`, co-located with the agent loop and OpenTelemetry (`telemetry`).
- **Usage & observations (`internal/session`, `internal/observations`):** `internal/session/pricing.go` aliases `internal/core` pricing types, while `internal/session/usage.go` (`AggregateUsage`) imports `internal/core`, `internal/harnesses`, and `internal/safefs`. `internal/observations` imports `internal/core`, `internal/session`, `internal/productinfo`, and `internal/safefs`.
- **Benchmarks & comparison (`internal/comparison`, `internal/benchmark/*`, `cmd/bench`, `scripts/benchmark`):** `internal/benchmark/evidence`, `profile`, and `runtimeprops` are mostly leaf packages, whereas `internal/comparison` and `internal/benchmark/external/termbench` import root `github.com/easel/fizeau` (and `internal/harnesses`). `cmd/bench` links root `fizeau`, `internal/config`, and `internal/harnesses`. Meanwhile, `scripts/benchmark/select_terminalbench_subset.py` parses `models.yaml` directly, and benchmark outputs live in `docs/benchmarks/data/*.json` and `website/static/data/`.

Placement and cost tools only need tiers (e.g., premium planning/orchestration/review tiers like Claude Opus/Sonnet or Gemini 4 Neon vs. cheap workhorses like Gemini 4 Hydrogen, excluding deprecated Fast variants), list rates, and token-to-USD fit—not provider SDKs or PTY harnesses.

## Options

### Option 1: Separate Go Module in the Same Repo
Extract catalog loading, pricing math, and usage/benchmark types from `internal/modelcatalog`, `internal/core/pricing.go`, and `internal/session/usage.go` into a sibling Go module (e.g., `costdb/go.mod`) imported by root `fizeau`.
- **Effort:** Medium—untangle `internal/core` pricing from `telemetry`, `internal/session` from `internal/harnesses`, and `internal/comparison` from root `fizeau` DTOs.
- **What `erg` and Dispatcher call:** Direct Go APIs (`PricingFor`, `EstimateCostWithCache`, tier lookups, usage cost-fit). Measure scripts still wrap a CLI or `go run`.
- **Release & versioning burden:** High—submodule tags (`costdb/vX.Y.Z`) must be released and bumped in `fizeau`, `erg`, and Dispatcher separately from root tags.
- **Risks:** Multi-module `replace`/`go.work` friction and tag skew against Fizeau's runtime routing assumptions.

### Option 2: Separate Repository
Move `models.yaml`, `catalogdist`, benchmark schemas/aggregates, and pricing/cost-fit code into a dedicated repo imported by Fizeau, `erg`, Dispatcher, and measure scripts.
- **Effort:** High—new repo, CI, release pipeline, and migrating embedded catalog/benchmark contracts out of tree.
- **What `erg` and Dispatcher call:** Versioned Go package or published data bundles; measure scripts commit results directly to the data repo.
- **Release & versioning burden:** Highest—every price update (e.g., Grok 4.6/4.7, Gemini 4 Neon/Hydrogen once published) or Fast deprecation requires a data-repo release plus dependency bumps across all three consumers.
- **Risks:** Schema and tier drift between Fizeau's router (`internal/routing`) and the external repo, slowing coordinated fixes.

### Option 3: Data Files Plus a Small CLI
Keep `internal/modelcatalog/catalog/models.yaml` and `docs/benchmarks/data/*.json` as Fizeau's versioned source of truth, document their schemas, and expose a thin standalone CLI (or extend `fiz catalog models --format json` / `cmd/catalogdist` with a lightweight `costfit` subcommand) that avoids loading providers or harnesses.
- **Effort:** Low—zero code moves or module splits; only a slim JSON/CLI contract over existing catalog and pricing math.
- **What `erg` and Dispatcher call:** Measure scripts read `models.yaml` and benchmark JSON directly (as `select_terminalbench_subset.py` already does); `erg` and Dispatcher sync `catalogdist` bundles or call the CLI (`--format json`) and cache parsed tiers, prices, and cost fit in-process.
- **Release & versioning burden:** Lowest—one repo, one release cadence (`catalog_version` + Fizeau tags).
- **Risks:** Process-spawn overhead if `erg` or Dispatcher shell out per turn without caching; small Go structs must be mirrored or decoded from JSON.

## Recommendation

Choose **Option 3 (data files plus a small CLI)** now. Pricing tables, tier classifications (premium Opus/Sonnet/Gemini 4 Neon vs. cheap Gemini 4 Hydrogen, plus deprecated Fast exclusions), `costUsdTick` calibration, and benchmark outputs are still changing quickly; multi-module or multi-repo splits add release friction before schemas settle. If `erg` or Dispatcher later hits an uncacheable hot Go path, export `internal/modelcatalog` and pure pricing math as a non-internal package inside the **same** `go.mod`—avoiding a second module or repo.
