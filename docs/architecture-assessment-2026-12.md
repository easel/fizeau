# Fizeau Architecture Assessment (2026-12)

**Baseline:** `9d4b2b99` on `easel/fizeau-task-44de66062f43` (26 commits past `v0.17.5`; 104 Go packages).
**Summary:** Fizeau's durable value is its pure routing/catalog engine (`12.0k` prod LOC) and measured native loop + unified cloud/local provider layer (`14.5k` prod LOC incl. `core`/`sdk`). Legacy CLI/PTY wrappers (`38.1k` prod / `45.9k` test LOC) outweigh both combined, drive recent maintenance churn (`v0.17.0`–`v0.17.5`), and block releases via expired 30-day cassettes. Only **8 prod edges** break routing encapsulation and **1** breaks native-engine encapsulation.

---

## 1. Actual Import Graph & Encapsulation-Breaking Edges

Package groups (`go list -json ./...`, 104 packages):
- **Routing (`9`; `11,992` prod / `17,805` test LOC):** `catalogdist`, `internal/{modelcatalog,modeleligibility,modelmatch,modelregistry,quota,routehealth,routing,routingquality}`.
- **Native (`24`; `10,369` prod / `15,112` test LOC):** `internal/provider/*` (`18`), `internal/tool` + `anchorstore`/`anchorwords` (`3`), `internal/fiztools`, `internal/compaction`, `internal/session`. *(Coupled native core in Other: `internal/core`, `internal/sdk/openaicompat`, `internal/compactionctx`, `internal/sessionlog` — `4` pkgs, `4,149` prod / `6,727` test LOC.)*
- **Wrappers (`20`; `38,149` prod / `45,907` test LOC):** `internal/harnesses` + `11` subpkgs (`12`), `internal/pty` + `4` subpkgs (`5`), `agentcli`, `occompat`, `picompat`.
- **Other / Glue (`51`):** root `.` (`9.2k`/`26.6k` LOC), `internal/serviceimpl` (`8.2k`/`9.7k` LOC), native core (`4`), glue (`modelsnapshot`, `runtimesignals`, `statusview`, `transcript`, `portableruntime`, `config`), `cmd/*`, `bench/scorer`, `internal/benchmark/*`, `internal/comparison`, `telemetry`.

| From \ To (prod edges) | Routing | Native | Wrappers | Other |
|---|---:|---:|---:|---:|
| **Routing (9)** | 8 | **4** | **4** | 11 |
| **Native (24)** | **1** | 38 | **1** | 34 |
| **Wrappers (20)** | **11** | **2** | 47 | 46 |
| **Other (51)** | 16 | 47 | 17 | 73 |

**Encapsulation-breaking edges (all direct cross-group edges + glue leaks):**
- **Routing → Native (`4` prod — breaks routing purity):**
  1. `internal/modelregistry` → `internal/provider/openai` (`discovery.go`: `DiscoverModels`)
  2. `internal/modelregistry` → `internal/provider/utilization` (`discovery.go`: `ServerRoot`)
  3. `internal/quota` → `internal/provider/quotaheaders` (`signal_observer.go`: `Signal`)
  4. `internal/routehealth` → `internal/provider/utilization` (`sticky_state.go`, `utilization_store.go`: `EndpointUtilization`, `Float64`, `Int`, `FreshnessFresh`)
- **Routing → Wrappers (`4` prod, `1` test-only — breaks routing purity):**
  5. `internal/modelregistry` → `internal/harnesses` (`discovery.go`: `CachedModelDiscoverySnapshot`, `EmbeddedDiscoverySource`)
  6. `internal/quota` → `internal/harnesses` (`view.go`: `QuotaHarness`, `QuotaStatus`, `QuotaWindow`, `QuotaUnavailable`, `QuotaBlocked`, `RoutingPreferenceAvailable`)
  7. `internal/quota` → `internal/harnesses/builtin` (`view.go`: `builtin.New`)
  8. `internal/routehealth` → `internal/harnesses` (`attempt_transaction.go`, `final_evidence.go`: `FinalData`; `primary_refresh.go`, `refresh_scheduler.go`: `Harness`, `QuotaHarness`, `AccountHarness`, `QuotaUnavailable`, `RoutingPreferenceAvailable`)
  - *(Test-only)* `internal/routehealth` → `internal/harnesses/harnesstest`
- **Native → Routing (`1` prod + `1` core):**
  9. `internal/provider/openai` → `internal/modelmatch` (`discovery.go`: `Match`)
  - *(Core)* `internal/core` → `internal/modelcatalog` (`pricing.go`: `LoadCatalogPricing`)
- **Native → Wrappers (`1` prod — breaks native isolation):**
  10. `internal/session` → `internal/harnesses` (`event.go`: `CostSource`, `SessionOutcome`, `SessionStage`, `TerminalCause`)
- **Wrappers → Native (`2` prod + `2` core — embeds native loop in wrapper):**
  11. `internal/harnesses/claude` → `internal/provider/registry` (`native_client.go`: `Inputs`, `Lookup`)
  12. `internal/harnesses/claude` → `internal/tool` (`native_runner.go`: `BuiltinToolsForPreset`, `Execute`, `BashOutputFilterConfig`)
  - *(Core)* `internal/harnesses/claude` → `internal/core` (`NativeMode` duplicates the Anthropic loop) and `internal/harnesses/builtin` → `internal/core` (`Tool`)
- **Wrappers → Routing (`11` prod, `1` test-only — bypasses public facade into `internal/`):**
  - `agentcli` → `catalogdist` (public), `internal/modelcatalog`, `internal/modelregistry` (`approvedProductionInternalImports`)
  - `internal/harnesses` + `7` subpkgs (`claude`, `claude-tui`, `codex`, `gemini`, `grok`, `opencode`, `pi`) → `internal/modelcatalog` (`ModelProvenance`, `ResolveConcreteModel`, surface aliases)
  - *(Test-only)* `internal/harnesses/claude-tui` → `internal/routehealth`
- **Glue leaks:** `service_providers.go` (root `.`) imports `internal/harnesses/anthropic` (`ProbeClaudeAuthUsability`). Neutral pkgs (`transcript`, `statusview`, `modelsnapshot`, `runtimesignals`, `portableruntime`, `cmd/bench`, `internal/benchmark/external/termbench`) import `internal/harnesses` for shared event/outcome/quota DTOs. **Six routing pkgs** (`routing`, `modelcatalog`, `modeleligibility`, `modelmatch`, `routingquality`, `catalogdist`) already have **0** Native/Wrapper imports.

---

## 2. What Fizeau Does Well (Evidence-Backed)

- **Pure, explainable policy/catalog routing:** `internal/routing` (`engine.go`, `score.go`, `gating.go`; 31 test files) evaluates `cheap`/`default`/`smart`/`air-gapped` network-free with 20 typed `FilterReason` gates, per-axis `ScoreComponents`, sticky `ServerInstance` affinity, fail-open quota protection (`quota/view_failopen_test.go`), single-route escalation ownership (`ADR-017`), and the `ResolveConcreteModel` Fast-model provenance guard (`modelcatalog/resolve_concrete.go`). `models.yaml` + `catalogdist` ships SHA-256 bundles with `PowerProvenance`, `EffectiveQuotaPool`, `ADR-007` sampling profiles, and `ADR-010` reasoning wire-forms.
- **Compact, measured native engine & cloud/local parity:** `internal/core` (`2,942` prod LOC) runs a synchronous loop with opt-in `StreamingProvider`, stateful compaction, two-marker Anthropic prompt-cache placement, workspace tools (`internal/tool` + `anchorstore`), and replayable JSONL logs (`internal/session`). 11 cloud/local backends + `virtual` share `core.Provider` and `internal/provider/conformance`.
- **Self-describing benchmark evidence:** `internal/benchmark/evidence` (`benchmark-evidence/v1`), `runtimeprops` (`/props` capture), and `bench/scorer` (`cmd/benchscore`) preserve quant, KV, MTP, and nil/zero/positive `CostUSD` + `CostSource`.
- **Honest weakness:** Wrappers (`38.1k` prod LOC) generate most recent churn (`v0.17.0`–`v0.17.5` fixes for trust dialogs, Ink layout, kitty protocol, `/usage` dialogs, OAuth strings). Meanwhile `FizeauService` (16 methods) traps `modelcatalog`/`routing` inside `internal/`, forcing Dispatcher/`erg`/scripts to shell out or parse `models.yaml` directly (`docs/cost-and-benchmark-split-design-note.md`).

---

## 3. Target Layering, Public Routing Interfaces & Stepwise Plan

Keep one `go.mod`; split into **L1 Routing & Catalog**, **L2 Native Execution**, **L3 Service**, and **L4 Optional/Legacy Wrappers & Slim CLI**:

| Layer | Packages | Constraints | Public Contract |
|---|---|---|---|
| **L1 Routing & Catalog** | Public `routing`, `catalog`, `catalogdist` (backed by `quota`, `routehealth`, `modelregistry`, `routingquality`, `modeleligibility`, `modelmatch`) | 0 Native, 0 Wrapper imports | **Inputs:** `RouteRequest` (`Policy`, `Model`, `ModelProvenance`, `Provider`, `Target`, `Reasoning`, `Permissions`, `ProviderPreference`, `CorrelationID`, `EstimatedPromptTokens`, `MaxTokens`, `RequiresTools`, `MinPower`, `MaxPower`, `AllowLocal`, `Require`, `ExcludedRoutes`), `RoutingSnapshot` (`TargetDescriptor`, `ProviderDescriptor`), `QuotaSignal`, `QuotaSnapshot`, `EndpointUtilization`, `AttemptOutcome`, injected probes (`DiscoverySource`, `QuotaProbe`, `AccountProbe`). **Outputs:** `RouteDecision` (`Target`, `Provider`, `Endpoint`, `ServerInstance`, `Model`, `ModelProvenance`, `Reason`, `Candidates[]` w/ `FilterReason` & `ScoreComponents`), `ConcreteModelResult` (`ResolveConcreteModel`), `Catalog`/`PricingTable` (`EstimateCostWithCache`), `RouteStatusReport`, `RoutingQualitySummary`. |
| **L2 Native** | `core`, `sdk/openaicompat`, `provider/*`, `tool/*`, `fiztools`, `compaction*`, `session*`, `telemetry` | Neutral `internal/execmodel` + callbacks; 0 Wrapper imports | `Provider`, `StreamingProvider`, `Tool`, `Run`, `SessionLog`, pricing adapter |
| **L3 Service** | Root `fizeau`, `internal/serviceimpl` | Wires L1 + L2 (+ optional L4) | `FizeauService`, `ServiceEvent`, session hub, `processlifecycle` |
| **L4 Wrappers/CLI** | Slim `agentcli` + `cmd/fiz`; optional/deprecated `harnesses/*`, `pty/*`, `occompat`, `picompat` | L1 + L3 public surfaces only | `agentcli.MountCLI`, thin `fiz` CLI |

**Stepwise Plan (ordered; each job ≤ 5 files):**
1. **Neutral execution DTOs (4 files):** Move `CostSource`, `SessionOutcome`, `SessionStage`, `TerminalCause`, `AttemptEvidence` to `internal/execmodel` (re-alias in `harnesses`); update `session/event.go`, `routehealth/{attempt_transaction,final_evidence}.go`.
2. **Neutral utilization & quota-signal DTOs (4 files):** Move `EndpointUtilization`/`ServerRoot` and `QuotaSignal` out of `provider/{utilization,quotaheaders}` to neutral types; update `quota/signal_observer.go`, `routehealth/{sticky_state,utilization_store}.go`, `modelregistry/discovery.go`.
3. **Invert quota & routehealth probes (4 files):** Replace `builtin.New` and `harnesses.*Harness` in `quota/view.go` and `routehealth/{primary_refresh,refresh_scheduler}.go` with injected `QuotaProbe`/`AccountProbe` wired in `serviceimpl`/`service.go`.
4. **Invert modelregistry & modelsnapshot discovery (4 files):** Inject `DiscoverOpenAI` and `SnapshotSource` callbacks into `modelregistry/discovery.go` and `modelsnapshot/discovery.go` from `serviceimpl` (clears all `ROUTING → {NATIVE, WRAPPER}` edges).
5. **Decouple `openai` & `core/pricing` (3 files):** Inject matcher callback in `provider/openai/discovery.go` (drops `modelmatch`) and inject pricing lookup / move `LoadCatalogPricing` out of `core/pricing.go` (drops `core → modelcatalog`).
6. **Delete `claude` `NativeMode` & root `anthropic` leak (5 files):** Remove `NativeMode` from `harnesses/claude/{native_runner,native_client,runner}.go` and `harnesses/builtin/registry.go`; hide `ProbeClaudeAuthUsability` behind `CONTRACT-004` `HealthCheck` so `service_providers.go` drops `harnesses/anthropic`.
7. **Enforce layers in lint (3 files):** Add `layerimports` analyzer in `internal/lint/` banning `ROUTING → {NATIVE, WRAPPER}` and `NATIVE → WRAPPER`, wired into `make contract004-import-lint`.
8. **Publish L1 Go packages (4–5 files):** Export thin `catalog` (incl. `PricingTable`) and `routing` packages in root `go.mod` for Dispatcher, `erg`, and benchmarks.
9. **Decouple transcript, statusview & bench capture (4–5 files):** Move `transcript/runtime_progress.go`, `statusview/status.go`, `cmd/bench/runner.go`, and `benchmark/external/termbench/trajectory.go` onto `execmodel`/L3 types so L4 wrappers can retire.

---

## 4. Wrapper Value Assessment

| Wrapper Package | Prod / Test LOC | Non-Wrapper Prod Importers | What Breaks If Removed | Recommendation | Risk |
|---|---:|---|---|---|---|
| `internal/harnesses` | 5,844 / 8,649 | `serviceimpl`, `.`, `session`, `transcript`, `statusview`, `portableruntime`, `modelsnapshot`, `runtimesignals`, `quota`, `routehealth`, `modelregistry`, `cmd/bench`, `termbench` | Runner interface + 4 DTO enums until Jobs 1–4 & 9 land | **Deprecate** (shrink to optional L4 seam) | **Med**→Low |
| `internal/harnesses/builtin` | 130 / 204 | `.`, `serviceimpl`, `quota`, `runtimesignals` | Built-in CLI harness registration | **Deprecate** (opt-in registry) | **Low** |
| `internal/harnesses/claude` | 2,885 / 3,332 | 0 (`builtin` only) | `fiz --harness claude`, Claude bench lanes, `NativeMode` | **Deprecate → Remove** (use native `anthropic` + AGP/herdr) | **Med** |
| `internal/harnesses/claude-tui` | 3,685 / 8,283 | 0 (`builtin` only) | `DefaultSurfacePreference()` (`"claude"→"claude-tui"`) & `v0.15` gate | **Deprecate → Remove** (update default + checklist) | **Med** |
| `internal/harnesses/anthropic` | 1,730 / 1,036 | `service_providers.go` (`+ claude*`) | Claude OAuth preflight & trust-dialog helpers | **Deprecate → Remove** (after Job 6) | **Low** |
| `internal/harnesses/{codex,gemini,grok,opencode,pi}` | 12,187 / 12,498 | 0 (`builtin` only) | `fiz --harness <name>`, bench parity lanes, PTY quota probes | **Deprecate → Remove** (source quota via AGP/herdr if needed) | **Low–Med** |
| `internal/harnesses/{ptyquota,harnesstest}` | 1,717 / 648 | 0 (`harnesstest` test-only in `routehealth`) | PTY `/usage` probes & harness test fixtures | **Deprecate → Remove** (with harnesses) | **Low** |
| `internal/pty` & `internal/pty/probes` | 213 / 52 | **0** (`probes` self-test only) | Nothing (dead code / doc stub) | **Remove now** | **None** |
| `internal/pty/{cassette,session,terminal}` | 1,812 / 1,057 | 0 (`ptytest` + 1 root test) | Direct PTY transport & cassettes | **Deprecate → Remove** (with PTY harnesses) | **Low** |
| `agentcli` | 6,985 / 9,092 | `cmd/fiz`, `cmd/docgen-cli` (`MountCLI`) | `fiz` CLI, `install.sh`, `./benchmark`, `fiz models/usage/catalog` | **Keep (slim)** — drop `import`, harness flags; shrink allowlist | **Med** (rm) / **Low** (slim) |
| `occompat` & `picompat` | 947 / 1,056 | `agentcli/run.go` only | `fiz import pi\|opencode` & top-level pkg imports | **Deprecate → Remove** | **Low** |

---

## 5. Two Benchmark Boundaries to Preserve

1. **Calibration Ingestion (`modelcatalog` → `catalogdist`):** `models.yaml` sets `power` via `BootstrapModelPowers` (`catalog_bootstrap_cost_recency`), while empirical scores live separately in `docs/benchmarks/data/aggregates.json`, `scripts/benchmark/terminalbench_model_power.json`, and `internal/benchmark/evidence`. **Preserve:** keep `modelcatalog` + `catalogdist` runtime/wrapper-free and add an offline `CalibrationRecord` ingestion seam (`model_id`, optional `quant_label`, empirical `quality`/`n_graded`, `speed_tokens_per_sec`, `suite`, `captured_at`, `method: empirical_calibration`) updating `ModelEntry` while preserving `exact_pin_only`/`fast` guards and publishing SHA-256 bundles via `catalogdist.Build`.
2. **Harness-Agnostic Benchmark Driver (`cmd/benchscore` & native `fiz bench`/`cmd/bench`):** `bench/scorer` + `cmd/benchscore` (`255` LOC) is pure stdlib scoring ATIF v1.4 JSONL from any harness, whereas `cmd/bench` retains disabled `run`/`sweep`/`matrix`/`plan` stubs yet links root `fizeau`, `internal/harnesses`, `internal/fiztools`, and `internal/config`. **Preserve:** keep `bench/scorer` + `cmd/benchscore` 100% wrapper-free, drop `internal/harnesses` from `cmd/bench/runner.go` and `termbench/trajectory.go` (Job 9), and run native sweeps over `ServiceExecuteRequest` (`Temperature=0`, `Seed`, `CostUSD *float64` + `CostSource`, `/props` `runtimeprops`) behind `fiz bench` or a slim wrapper-free `cmd/bench`.

---

## 6. Release State & Spec Contradictions

- **Last tag:** `v0.17.5` (`2026-09-21`). **Unreleased (`26` commits):** 13 on `origin/master` (`fa565679`..`6b6f1b99`: CI slimming/`evidence-gate`, `ResetsAtUnix`, Go 1.27.5 & `@perspective-dev/*` 4.4.1) + 13 ahead on `easel/fizeau-task-44de66062f43` (`d2f5a8e6`..`9d4b2b99`: Composer 2.5 / Grok 4.5–4.7 / Gemini 4 catalog rows, cost-split note, `ModelProvenance` + `ResolveConcreteModel`).
- **Release blockers:**
  1. **Expired cassettes fail `release.yml`:** All 5 `internal/harnesses/*/testdata/model_surface/discovery.json` cassettes are dated `2026-08-28`–`2026-09-04` (>100 days vs 30-day `DefaultCassetteTTL`). `ci.yml`/`verify-full.sh` skip `TestCassettePresenceAndFreshness`, but `release.yml` → `heavy.yml` (`make test-no-race`/`test-race`) does **not**.
  2. **Unmerged HEAD & stale CI evidence:** `.ci/evidence/full-suite.json` hashes PR #9 (`6b6f1b99`), blocking `evidence-gate` until re-verified on HEAD.
  3. **Governance & manifest drift:** `ddx doc stale --json` reports **38 stale docs** (a `release-checklist.md` gate); `CHANGELOG.md` `[Unreleased]` is empty; `models.yaml` still reads `catalog_version: 2026-05-08.1` / `generated_at: 2026-04-27`.
  4. **Pre-existing `gofmt` failure:** `internal/serviceimpl/catalog_helpers.go` fails `make fmt-check` under Go 1.27.5, blocking `ci.yml` and local `lefthook` pre-commit.
- **Spec contradictions (code vs spec / spec vs spec):**
  1. `release-checklist.md` & `release-scope-matrix.md` (`v0.15`, deferring `Continue`/`PreparePortableRuntime`) vs `architecture.md`, `CONTRACT-003`, & `service.go` (live `FizeauService` methods past `v0.17.5`).
  2. `prd.md` Non-Goals ("headless-only; no TUI"; "callers choose harnesses") vs `ADR-013` & `routing/engine.go` (`DefaultSurfacePreference()` defaults `"claude"` to interactive PTY `claude-tui`).
  3. `CONTRACT-001` & `prd.md` FR-5 (timing availability/source attributes) vs `telemetry/telemetry.go` (missing keys; retains `ddx.*` prefix).
  4. `SD-011` & `FEAT-005` (4 streams: `input`/`output`/`cache_read`/`cache_write`) vs `transcript/progress.go` (`CachedInputTokens`/`RetriedInputTokens`).
  5. `SD-010` & `FEAT-005` (separate cache-read/write pricing) vs `benchmark/profile/profile.go` (`CachedInputUSDPerMTok`).
  6. `scripts/benchmark/README.md` (`fiz-bench plan --json`, `aggregate`, `import-evidence`) vs `cmd/bench/main.go` (`plan` exits 2 pointing to `./benchmark`; commands `matrix-aggregate`/`evidence`).
  7. `architecture.md` (clean native vs subprocess split) vs `harnesses/claude/native_runner.go` (`NativeMode` embeds a second Anthropic tool loop).
  8. `docs/routing/{policies,override-precedence}.md` vs `modelcatalog/resolve_concrete.go` & `models.yaml` (undocumented Fast-model provenance guard; unbumped `catalog_version`).
