# Model Resolution Choke-Point Plan

1. Define `ModelProvenance` (`explicit_user_pin`, `config_default`, `routed`, `fuzzy`, `alias`), `IsFastModel`, and `ResolveConcreteModel` in `internal/modelcatalog`, re-exporting `ModelProvenance` on `fizeau`.
2. In `agentcli/run.go`, mark `--model` as `explicit_user_pin` and provider/backend `pc.Model` defaults as `config_default` instead of rewriting them into unattributed `ServiceExecuteRequest.Model` pins.
3. Preserve explicit `ModelProvenance` for library callers (`ServiceExecuteRequest`/`RouteRequest`) when `Model != ""`, defaulting unset `ModelProvenance` on a non-empty caller `Model` to `explicit_user_pin`.
4. Update `ResolveModelConstraint`, `routing.Resolve`, `resolveSubprocessModelAliasWithCatalog`, and `ResolveExecuteRoute` to return and preserve `ModelProvenance` (`fuzzy`, `routed`, `alias`, or `config_default` for bare `fiz`).
5. Implement `modelcatalog.ResolveConcreteModel`: resolve the final concrete model + provenance, check catalog Fast status (`deprecated`+`exact_pin_only` / `IsFastModel`) and name token `fast`, refuse non-`explicit_user_pin` Fast selections with an error naming the model and rule, and allow `explicit_user_pin` Fast selections with `slog.Warn`.
6. Call `ResolveConcreteModel` in `RunNative` (before building `agentcore.Request`), `RunSubprocess` (before `runner.Execute`), `PrepareRegisteredContinuation`/`Continue` (before continuation `Start`), and `harnesses.ResolveRunnerModelWithCache` / `grok.ResolveModelAlias` (runner-level alias/default resolution).
7. Keep harmless earlier guards in `internal/routing` (`fuzzy.go`, `gating.go`, `engine.go`) as defense-in-depth, and drop any redundant checks only where `ResolveConcreteModel` provably supersedes them.
8. Add focused tests exercising the choke point for every path: bare `fiz` default, CLI provider/backend defaults, fuzzy match, Grok family alias, explicit harness+exact model, library caller, continuation, and explicit exact Fast pin with warning.
9. Commit in small steps (`ModelProvenance` + plumbing, `ResolveConcreteModel` + runner/executor wiring, focused tests), running one package's focused tests per step.
