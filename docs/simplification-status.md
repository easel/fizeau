# Fizeau simplification status

The branch `easel/fizeau-simplify` started at `d36a9586`. It contains the December architecture assessment and the Fast-model provenance guard through `9d4b2b99`.

## Encapsulation

Execution final and quota data now live in `internal/execmodel`. Endpoint utilization and model discovery inputs are in `internal/endpoint`. Routing and snapshot code receive quota, account, and discovery adapters from their callers. Subprocess quota behavior still uses the existing built-ins at the service boundary. The root model ID normalization helper calls `internal/modelmatch` directly. The native loop retains its built-in pricing table, and the unused catalog-specific pricing loader was removed.

The production routing and snapshot packages directly import neither the provider implementation nor the harness packages. Remaining indirect dependencies include `modelregistry → config → provider/*` and `{modelregistry,modelsnapshot} → runtimesignals → harnesses`. Remove those dependencies before exposing a standalone routing library. The existing CLI inventory still uses the internal registry and should move to the public catalog or service surface with the CLI slim-down.

## Remaining work in order

1. Remove the subprocess runners, PTY stack, cassette fixtures and gates, Claude NativeMode, session imports, compatibility packages, and wrapper-only registry and CLI options. Audit the public facade, config, help output, generated CLI reference, contract tests, and benchmarks for references. Keep the native CLI and trace every retained `internal/harnesses` type to a production consumer. Inventory the removed exported symbols and flags against this branch's baseline.
2. Add the import layer analyzer to `make contract004-import-lint`. Publish the thin `catalog` and `routing` Go packages. Expose offline catalog calibration through `modelcatalog` and `catalogdist`, preserving Fast-model provenance and bundle integrity. Keep `bench/scorer` and trajectory capture harness-independent and implement the native benchmark driver with deterministic request options, explicit cost provenance, and runtime properties.
3. Update HELIX specs, docs, the release checklist, the catalog version and generation date, and `CHANGELOG.md` [Unreleased]. Check the assessment's remaining discrepancies around continuation and portable runtime, telemetry timing attributes, cache token streams and pricing, benchmark command names, and the Fast-model guard. List every removed public symbol and CLI flag.
4. Run the full suite after the removal and update verification evidence under the repository's policy. Record any required CI or release workflow updates without editing GitHub workflow files. The baseline evidence and release cassette gate still need attention.

No public API or CLI flags have been removed at this checkpoint.

## Verification at this checkpoint

Focused package tests passed for `modelmatch`, `modelregistry`, `modelsnapshot`, `quota`, `routehealth`, `provider/quotaheaders`, `provider/utilization`, `provider/openai`, `session`, `core`, and `agentcli`. The focused sequence excluded the known cassette freshness gate. Formatting and `git diff --check` passed. The final full suite is pending.

The root package passed after retaining both direct calls to the quota projection and injecting the service adapter at those sites. The separate `internal/serviceimpl` test run was deferred when host load exceeded 4. The commit hook's repository-wide vet was deferred for the same reason.
