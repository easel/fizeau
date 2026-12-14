---
title: Getting Started
weight: 1
---

A five-minute tour: install `fiz`, point it at a provider, ask it a
question. Then see how `fiz` auto-detects agent CLIs you already have
installed (`claude`, `codex`, `pi`, `opencode`) and routes through
them as harnesses.

## 1. Install

```bash
go install github.com/easel/fizeau/cmd/fiz@latest
```

Confirm:

```bash
fiz version
```

## 2. Smallest run

Set an API key for any OpenAI-compatible endpoint, then run a one-shot
prompt. The defaults assume a local LM Studio at `http://localhost:1234`,
so the only required variable for cloud use is the key:

```bash
export FIZEAU_API_KEY=sk-...
fiz -p "what is the capital of France?"
```

That's it. `fiz` resolves a model, dispatches the request, streams the
answer to stdout, and writes a session log under `.fizeau/sessions/`.

For a local model with [LM Studio](https://lmstudio.ai/), no key is
needed — start LM Studio with a tool-capable model loaded, then run:

```bash
fiz -p "Read main.go and tell me the package name"
```

## 3. Inspect native providers

Use `fiz providers` to see configured providers and `fiz models` to inspect
their model inventory. Select a provider and exact model for a single run:

```bash
fiz run --provider anthropic --model claude-sonnet-4-6 -p "summarize git log -n 5"
```

See [routing](routing/) for policy selection, local endpoints, and provider
quota evidence.

## 4. As a Go library

`fiz` is a thin CLI over the `github.com/easel/fizeau` package. The
same routing and native execution machinery runs
in-process:

```go
package main

import (
    "context"
    "fmt"

    "github.com/easel/fizeau"
    _ "github.com/easel/fizeau/configinit"
)

func main() {
    fmt.Println("installed harnesses:", fizeau.AvailableHarnesses())

    svc, err := fizeau.New(fizeau.ServiceOptions{})
    if err != nil {
        panic(err)
    }
    events, err := svc.Execute(context.Background(), fizeau.ServiceExecuteRequest{
        Prompt:  "what is the capital of France?",
        Policy:  "cheap",
        WorkDir: ".",
    })
    if err != nil {
        panic(err)
    }
    for ev := range events {
        _ = ev // stream events: text deltas, tool calls, final summary
    }
}
```

`fizeau.AvailableHarnesses()` returns the same list `fiz harnesses`
prints — an `exec.LookPath` probe with no subprocess spawn, safe to
call at process startup.

For richer per-harness detail (quota, auth, capability matrix), call
`svc.ListHarnesses(ctx)` instead.

## Where to next

* **[CLI reference](cli/)** — every `fiz` subcommand and flag.
* **[Embedding](embedding/)** — the full Go API surface.
* **[Tools](tools/)** — built-in tool catalog the agent loop can call.
* **[Routing](routing/)** — how `fiz` chooses a harness and model.
* **[Observability](observability/)** — session logs, replay, and
  usage reports.

## Session replay

Every run writes a session log. Inspect or replay past sessions with:

```bash
fiz log                  # list sessions
fiz replay <session-id>  # human-readable replay
fiz usage                # token + cost rollup
```
