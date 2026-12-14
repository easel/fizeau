# Fizeau native execution migration

Branch `easel/fizeau-simplify` starts at `d36a9586` and contains the Fast-model guard through `9d4b2b99`. The named subprocess runners, PTY stack, CLI imports, and cassette freshness gate were removed. Native provider routing uses neutral config and evidence packages. The production layer check validates transitive dependencies, including the former paths through configuration and runtime probes.

The public `routing` and `catalog` packages share the existing policy and catalog implementations. `catalogdist.Build` can incorporate calibration evidence before hashing its bundle. Native corpus sweeps request temperature zero and derive reproducible task seeds. Benchmark capture uses neutral execution events, and ATIF scoring remains independent of the execution driver.

See the [migration guide](native-only-migration.md) for removed commands, flags, and Go symbols.

## Release verification

The branch carries the previous release's full evidence record. The release evidence script requires the full heavy environment, including Hugo for the browser workbench check. Normal Go verification cannot attest to that separate gate. Once repository workflow edits are authorized, remove the obsolete cassette-skip flag from the GitHub CI workflow. No workflow files were edited on this branch.
