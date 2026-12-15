package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	fizeau "github.com/easel/fizeau"
	"github.com/easel/fizeau/internal/benchmark/evidence"
	"github.com/easel/fizeau/internal/benchmark/runtimeprops"
	"github.com/easel/fizeau/internal/comparison"
	agentConfig "github.com/easel/fizeau/internal/config"
	"github.com/easel/fizeau/internal/execmodel"
)

// benchmarkTaskCost keeps the amount and its provenance together while a
// benchmark task is running. A nil amount is unknown; a pointer to zero is an
// explicitly known zero.
type benchmarkTaskCost struct {
	amount *float64
	source fizeau.CostSource
}

func benchmarkTaskCostFromFinal(fd execmodel.FinalData) benchmarkTaskCost {
	if fd.FinalCostUSD == nil {
		return benchmarkTaskCost{source: fizeau.CostSourceUnknown}
	}

	amount := *fd.FinalCostUSD
	if amount < 0 || math.IsNaN(amount) || math.IsInf(amount, 0) {
		return benchmarkTaskCost{source: fizeau.CostSourceUnknown}
	}

	var source fizeau.CostSource
	switch fd.FinalCostSource {
	case execmodel.CostSourceReported:
		source = fizeau.CostSourceReported
	case execmodel.CostSourceConfigured:
		source = fizeau.CostSourceConfigured
	default:
		return benchmarkTaskCost{source: fizeau.CostSourceUnknown}
	}

	return benchmarkTaskCost{amount: &amount, source: source}
}

// populateComparisonResult publishes authoritative cost evidence at the
// comparison ingress. The returned amount and presence flag drive cap
// accounting without treating a scalar zero as absence.
func (c benchmarkTaskCost) populateComparisonResult(result *comparison.RunResult) (float64, bool) {
	if c.amount == nil {
		return 0, false
	}
	result.CostUSD = *c.amount
	result.CostSource = c.source
	return *c.amount, true
}

// CostCapExceededError is returned (via RunResult.Error) when the accumulated
// cost across the bench sweep would exceed --max-cost-usd before a task runs.
const CostCapSkipReason = "skipped: cost cap"

// DeterministicSamplingNotice is surfaced in bench output so result artifacts
// state the sampling controls used for parity runs.
const DeterministicSamplingNotice = "deterministic sampling requested: temperature=0 and per-task seed=base-seed+task-index; harnesses/providers that ignore seed remain advisory"

// buildRunFunc constructs a comparison.RunFunc that drives agent execution via
// service.Execute. The RunFunc signature is (harness, model, prompt) ->
// RunResult per CONTRACT-003.
func buildRunFunc(wd, provider string, timeout time.Duration, maxCostUSD float64, baseSeed int64) (comparison.RunFunc, error) {
	cfg, err := agentConfig.Load(wd)
	if err != nil {
		return nil, fmt.Errorf("load config: %w", err)
	}

	svc, err := fizeau.New(fizeau.ServiceOptions{
		ServiceConfig: &configAdapter{cfg: cfg, workDir: wd},
	})
	if err != nil {
		return nil, fmt.Errorf("new service: %w", err)
	}

	var (
		mu          sync.Mutex
		accumulated float64
		taskIndex   int64
	)

	return func(harness, model, prompt string) comparison.RunResult {
		result := comparison.RunResult{
			Harness:    harness,
			Model:      model,
			CostSource: fizeau.CostSourceUnknown,
		}
		taskCost := benchmarkTaskCost{source: fizeau.CostSourceUnknown}

		// Pre-flight cost cap check: if we already know accumulated cost is
		// at or beyond the cap, skip without invoking the provider.
		if maxCostUSD > 0 {
			mu.Lock()
			acc := accumulated
			mu.Unlock()
			if acc >= maxCostUSD {
				result.Error = CostCapSkipReason
				result.ExitCode = -1
				return result
			}
		}

		// Record the per-task seed for reproducibility. The seed is derived
		// from baseSeed + monotonic task counter.
		mu.Lock()
		taskIdx := taskIndex
		taskIndex++
		mu.Unlock()
		seed := baseSeed + taskIdx

		ctx := context.Background()
		if timeout > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}

		start := time.Now()

		// bench corpus runs pin temperature=0 + explicit seed for
		// reproducibility (per CONTRACT-003 the wire emits 0 explicitly,
		// distinct from "unset"). Per ADR-007 this is now a deliberate
		// override — bench wants greedy decoding so its corpus comparisons
		// are byte-stable across runs.
		bTemp := float32(0)
		bSeed := seed
		req := fizeau.ServiceExecuteRequest{
			Harness:     "fiz",
			Provider:    provider,
			Model:       model,
			Prompt:      prompt,
			WorkDir:     wd,
			Temperature: &bTemp,
			Seed:        &bSeed,
			// Use safe permissions for bench corpus tasks.
			Permissions: "safe",
		}

		ch, err := svc.Execute(ctx, req)
		if err != nil {
			result.Error = err.Error()
			result.ExitCode = 1
			result.DurationMS = int(time.Since(start).Milliseconds())
			return result
		}

		var outputBuf strings.Builder
		for ev := range ch {
			switch ev.Type {
			case execmodel.EventTypeTextDelta:
				var td execmodel.TextDeltaData
				if err := json.Unmarshal(ev.Data, &td); err == nil {
					outputBuf.WriteString(td.Text)
				}
			case execmodel.EventTypeToolCall:
				var tc execmodel.ToolCallData
				if err := json.Unmarshal(ev.Data, &tc); err == nil {
					var inputStr string
					if tc.Input != nil {
						inputStr = string(tc.Input)
					}
					result.ToolCalls = append(result.ToolCalls, comparison.ToolCallEntry{
						Tool:  tc.Name,
						Input: inputStr,
					})
				}
			case execmodel.EventTypeFinal:
				var fd execmodel.FinalData
				if err := json.Unmarshal(ev.Data, &fd); err == nil {
					result.ExitCode = fd.ExitCode
					result.Error = fd.Error
					if fd.Usage != nil {
						result.InputTokens = usageInt(fd.Usage.InputTokens)
						result.OutputTokens = usageInt(fd.Usage.OutputTokens)
						result.Tokens = usageInt(fd.Usage.TotalTokens)
					}
					taskCost = benchmarkTaskCostFromFinal(fd)
				}
			}
		}

		result.Output = outputBuf.String()
		result.DurationMS = int(time.Since(start).Milliseconds())

		// Publish and accumulate only authoritative cost evidence after the
		// task completes. A present zero remains source-tagged evidence.
		if amount, present := taskCost.populateComparisonResult(&result); present {
			mu.Lock()
			accumulated += amount
			mu.Unlock()
		}

		return result
	}, nil
}

// cmdRun implements the 'run' subcommand.
func cmdRun(args []string) int {
	fs := flagSet("run")
	corpusDir := fs.String("corpus", "", "Corpus directory (default: bench/corpus relative to work-dir)")
	workDir := fs.String("work-dir", "", "Agent working directory (default: cwd)")
	jsonOut := fs.Bool("json", false, "Emit JSON results")
	providerName := fs.String("provider", "", "Native provider to benchmark (default: configured default)")
	baseSeed := fs.Int64("seed", 1, "Base seed for deterministic task sampling")
	maxCostUSD := fs.Float64("max-cost-usd", 0.50, "Cost cap in USD; sweep halts when accumulated cost reaches this limit (0 = no cap)")
	timeoutSec := fs.Int("timeout", 120, "Per-task timeout in seconds")
	resultsDir := fs.String("results-dir", "", "Directory to write result JSON (default: bench/results relative to work-dir)")
	external := fs.String("external", "", "External benchmark adapter (currently supported: termbench)")
	externalSubset := fs.String("external-subset", "", "Path to external benchmark subset manifest (default: scripts/beadbench/external/<adapter>-subset.json)")
	externalTasks := fs.String("external-tasks-dir", "", "Path to external benchmark tasks directory (default: scripts/benchmark/external/terminal-bench/tasks)")
	externalProvider := fs.String("external-provider", "", "Provider name for external benchmark runs (e.g. vidar, bragi)")
	externalModel := fs.String("external-model", "", "Model ID for external benchmark runs")
	externalPerms := fs.String("external-permissions", "", "Permissions preset override for external runs (default: trusted)")
	externalMax := fs.Int("external-max-tasks", 0, "Cap external benchmark to first N tasks (0 = no cap)")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	wd := resolveWorkDir(*workDir)

	if *external != "" {
		switch *external {
		case "termbench":
			return runExternalTermbench(externalRunOptions{
				workDir:     wd,
				subsetPath:  *externalSubset,
				tasksDir:    *externalTasks,
				harness:     "fiz",
				provider:    *externalProvider,
				model:       *externalModel,
				permissions: *externalPerms,
				maxTasks:    *externalMax,
			})
		default:
			fmt.Fprintf(os.Stderr, "%s run: unknown --external=%q (supported: termbench)\n", benchCommandName(), *external)
			return 2
		}
	}

	// Resolve corpus directory.
	corpus := *corpusDir
	if corpus == "" {
		corpus = filepath.Join(wd, "bench", "corpus")
	}

	// Resolve results directory.
	outDir := *resultsDir
	if outDir == "" {
		outDir = filepath.Join(wd, "bench", "results")
	}
	if err := os.MkdirAll(outDir, 0o750); err != nil {
		fmt.Fprintf(os.Stderr, "%s run: create results dir: %v\n", benchCommandName(), err)
		return 1
	}

	// Load corpus tasks.
	tasks, err := loadCorpus(corpus)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s run: load corpus: %v\n", benchCommandName(), err)
		return 1
	}
	if len(tasks) == 0 {
		fmt.Fprintf(os.Stderr, "%s run: no tasks found in corpus\n", benchCommandName())
		return 1
	}

	// Discover candidates.
	candidates, err := discoverCandidates(wd)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s run: discover: %v\n", benchCommandName(), err)
		return 1
	}

	cfg, err := agentConfig.Load(wd)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	provider := *providerName
	if provider == "" {
		provider = cfg.DefaultName()
	}
	pc, ok := cfg.GetProvider(provider)
	if !ok {
		fmt.Fprintf(os.Stderr, "benchmark: configure a provider or pass --provider (got %q)\n", provider)
		return 1
	}
	var nativeCandidates []Candidate
	for _, c := range candidates {
		if c.Harness == "fiz" && c.Provider == provider {
			nativeCandidates = append(nativeCandidates, c)
		}
	}
	candidates = nativeCandidates

	if len(candidates) == 0 {
		fmt.Fprintf(os.Stderr, "%s run: no candidates available\n", benchCommandName())
		return 1
	}

	timeout := time.Duration(*timeoutSec) * time.Second
	runFn, err := buildRunFunc(wd, provider, timeout, *maxCostUSD, *baseSeed)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s run: build runner: %v\n", benchCommandName(), err)
		return 1
	}
	if *maxCostUSD > 0 {
		fmt.Fprintf(os.Stderr, "%s: cost cap: $%.4f  base-seed: %d  note: %s\n",
			benchCommandName(), *maxCostUSD, *baseSeed, DeterministicSamplingNotice)
	}

	// Build a BenchmarkSuite from corpus tasks + candidates.
	suite := buildSuite(tasks, candidates)
	suite.Serial = true
	props := make(map[string]evidence.RuntimeProps, len(candidates))
	for _, candidate := range candidates {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		observed, err := runtimeprops.Extract(ctx, runtimeprops.LaneInfo{Runtime: pc.Type, BaseURL: pc.BaseURL, Model: candidate.Model})
		cancel()
		if err != nil {
			fmt.Fprintf(os.Stderr, "benchmark: runtime properties for %s: %v\n", candidate.Model, err)
		}
		props[candidate.Model] = observed
	}
	result, err := comparison.RunBenchmark(runFn, suite)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s run: benchmark: %v\n", benchCommandName(), err)
		return 1
	}

	result.BaseSeed = baseSeed
	result.RuntimeProperties = props

	// Save results.
	outPath := filepath.Join(outDir, fmt.Sprintf("bench-%d.json", time.Now().Unix()))
	if err := comparison.SaveBenchmarkResult(outPath, result); err != nil {
		fmt.Fprintf(os.Stderr, "%s run: save: %v\n", benchCommandName(), err)
		return 1
	}

	if *jsonOut {
		data, _ := json.MarshalIndent(result.Summary, "", "  ")
		fmt.Println(string(data))
	} else {
		printSummaryTable(result)
		fmt.Printf("\nResults written to: %s\n", outPath)
	}

	return 0
}

// buildSuite converts corpus tasks and candidates into a BenchmarkSuite.
func buildSuite(tasks []CorpusTask, candidates []Candidate) *comparison.BenchmarkSuite {
	arms := make([]comparison.BenchmarkArm, 0, len(candidates))
	for _, c := range candidates {
		label := c.Harness
		if c.Provider != "" {
			label = c.Harness + "/" + c.Provider
		}
		if c.Model != "" {
			label += "/" + c.Model
		}
		arms = append(arms, comparison.BenchmarkArm{
			Label:   label,
			Harness: c.Harness,
			Model:   c.Model,
		})
	}

	prompts := make([]comparison.BenchmarkPrompt, 0, len(tasks))
	for _, t := range tasks {
		prompts = append(prompts, comparison.BenchmarkPrompt{
			ID:          t.ID,
			Name:        t.Description,
			Description: t.Description,
			Prompt:      t.Prompt,
			Tags:        t.Tags,
		})
	}

	return &comparison.BenchmarkSuite{
		Name:    benchCommandName(),
		Version: "1",
		Arms:    arms,
		Prompts: prompts,
	}
}

func usageInt(v *int) int {
	if v == nil {
		return 0
	}
	return *v
}
