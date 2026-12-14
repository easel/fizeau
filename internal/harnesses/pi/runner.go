package pi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	osexec "os/exec"
	"strings"
	"sync/atomic"
	"time"

	"github.com/easel/fizeau/internal/harnesses"
	"github.com/easel/fizeau/internal/modelcatalog"
	"github.com/easel/fizeau/internal/processlifecycle"
)

const (
	defaultEventBuffer   = 64
	fallbackDefaultModel = "gemini-2.5-flash"
)

// Runner is the subprocess-backed pi harness. It launches pi in
// JSON print mode, parses each JSONL line into harness Events, and emits a
// final Event when the subprocess exits.
//
// Pi emits JSONL where each line is a JSON object. The relevant event types:
//   - type=text_end or type=text_delta carries message.usage or partial.usage
//   - Final output text is in the last line's response field
type Runner struct {
	harnesses.PortableRuntimeRunnerState

	// Binary is the absolute path to the pi executable. When empty the
	// runner resolves "pi" via PATH at Execute time.
	Binary string

	// BaseArgs is prepended to the per-request argument list.
	// Pi default: defaultBaseArgs.
	BaseArgs []string

	// PromptMode controls how the prompt is delivered:
	//   "arg" (default) — prompt is appended as the final positional argument
	//   "stdin"         — prompt is piped on stdin
	PromptMode string

	// EventBuffer overrides the per-Execute channel buffer size.
	EventBuffer int

	// DiscoveryCache overrides model/reasoning discovery evidence in tests.
	DiscoveryCache *harnesses.ModelDiscoveryCache
}

// PortableRuntimeStructure describes this actual runner without probing PATH.
func (r *Runner) PortableRuntimeStructure() harnesses.PortableRuntimeStructure {
	return harnesses.PortableRuntimeStructure{
		Name:      "pi",
		Transport: harnesses.PortableRuntimeTransportSubprocess,
		Mode:      harnesses.PortableRuntimeStructuralUnpinned,
	}
}

// Info returns identity + capability metadata for this harness.
func (r *Runner) Info() harnesses.HarnessInfo {
	info := harnesses.HarnessInfo{
		Name:                 "pi",
		Type:                 "subprocess",
		IsLocal:              false,
		IsSubscription:       false,
		ExactPinSupport:      true,
		DefaultModel:         "gemini-2.5-flash",
		SupportedPermissions: nil,
		SupportedReasoning:   []string{"minimal", "low", "medium", "high", "xhigh"},
		CostClass:            "medium",
	}
	path := r.Binary
	if path == "" {
		if resolved, err := osexec.LookPath("pi"); err == nil {
			path = resolved
		}
	}
	if path != "" {
		info.Path = path
		info.Available = true
	} else {
		info.Error = "pi binary not found in PATH"
	}
	return info
}

// HealthCheck verifies the pi binary is present.
func (r *Runner) HealthCheck(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	path := r.Binary
	if path == "" {
		resolved, err := osexec.LookPath("pi")
		if err != nil {
			return fmt.Errorf("pi binary not found: %w", err)
		}
		path = resolved
	}
	st, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stat pi binary: %w", err)
	}
	if st.IsDir() {
		return fmt.Errorf("pi binary path is a directory: %s", path)
	}
	return nil
}

// Execute runs one resolved request through the pi CLI and emits
// JSONL-derived events on the returned channel.
func (r *Runner) Execute(ctx context.Context, req harnesses.ExecuteRequest) (<-chan harnesses.Event, error) {
	binary := r.Binary
	if _, bound := r.PortableRuntimeBinding(); !bound && binary == "" {
		resolved, err := osexec.LookPath("pi")
		if err != nil {
			return nil, fmt.Errorf("pi binary not found: %w", err)
		}
		binary = resolved
	}

	bufSize := r.EventBuffer
	if bufSize <= 0 {
		bufSize = defaultEventBuffer
	}

	out := make(chan harnesses.Event, bufSize)
	go r.run(ctx, binary, req, out)
	return out, nil
}

func (r *Runner) run(ctx context.Context, binary string, req harnesses.ExecuteRequest, out chan harnesses.Event) {
	defer close(out)

	start := time.Now()
	var seq int64

	agg, exitCode, stderr, runErr, status := r.runStreaming(ctx, binary, req, out, &seq)

	final := harnesses.FinalData{
		Status:          status,
		ExitCode:        exitCode,
		DurationMS:      time.Since(start).Milliseconds(),
		FinalCostSource: harnesses.CostSourceUnknown,
	}
	if runErr != nil && status != "success" {
		final.Error = runErr.Error()
	} else if stderr != "" && status != "success" {
		final.Error = trimErrorBlob(stderr)
	}
	if agg != nil {
		final.FinalText = agg.FinalText
		if agg.HasUsage {
			final.Usage = &harnesses.FinalUsage{
				InputTokens:  harnesses.IntPtr(agg.InputTokens),
				OutputTokens: harnesses.IntPtr(agg.OutputTokens),
				TotalTokens:  harnesses.IntPtr(agg.InputTokens + agg.OutputTokens),
				Source:       harnesses.UsageSourceNativeStream,
				Fresh:        harnesses.BoolPtr(true),
			}
		}
		final.FinalCostUSD = agg.FinalCostUSD
		final.FinalCostSource = agg.CostSource
		final.CostUSD = agg.CostUSD
	}

	finalRaw, err := json.Marshal(final)
	if err != nil {
		finalRaw = []byte(`{"status":"failed","error":"marshal final event"}`)
	}
	ev := harnesses.Event{
		Type:     harnesses.EventTypeFinal,
		Sequence: seq,
		Time:     time.Now().UTC(),
		Metadata: req.Metadata,
		Data:     finalRaw,
	}
	select {
	case out <- ev:
	case <-time.After(time.Second):
	}
}

func (r *Runner) runStreaming(ctx context.Context, binary string, req harnesses.ExecuteRequest, out chan harnesses.Event, seq *int64) (agg *streamAggregate, exitCode int, stderr string, runErr error, status string) {
	base := r.BaseArgs
	if base == nil {
		base = defaultBaseArgs
	}
	promptMode := r.PromptMode
	if promptMode == "" {
		promptMode = "arg"
	}
	args, err := piPortableArgumentsWithDiscovery(r.DiscoveryCache, base, req, promptMode)
	if err != nil {
		return nil, -1, "", err, "failed"
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	cmd := harnesses.HarnessBatchCommand(binary, args...)
	var portableLaunch *processlifecycle.PortableLaunchAttachment
	if binding, bound := r.PortableRuntimeBinding(); bound {
		boundCmd, attachment, buildErr := harnesses.BuildPortableRuntimeBatchCommand(binding, base, args[len(base):])
		if buildErr != nil {
			return nil, -1, "", buildErr, "failed"
		}
		cmd, portableLaunch = boundCmd, attachment
	}
	if req.WorkDir != "" {
		cmd.Dir = req.WorkDir
	}
	if promptMode != "arg" {
		cmd.Stdin = strings.NewReader(req.Prompt)
	}
	outputPipes, err := harnesses.PrepareHarnessOutputPipes(cmd)
	if err != nil {
		return nil, -1, "", err, "failed"
	}
	defer outputPipes.Close()
	batch, err := processlifecycle.StartBatch(runCtx, cmd, processlifecycle.BatchOptions{
		Harness: "pi", OperationID: req.SessionID, SessionLogDir: req.SessionLogDir,
		LifecycleStateDir: req.LifecycleStateDir, CleanupTimeout: req.CleanupTimeout,
		PortableLaunch: portableLaunch,
	})
	if err != nil {
		return nil, -1, "", err, "failed"
	}
	defer batch.Stop()
	if err := outputPipes.ReleaseWriters(); err != nil {
		return nil, -1, "", err, "failed"
	}

	progressLog, _ := harnesses.OpenProgressLog(req.SessionLogDir, req.SessionID, "pi")
	if progressLog != nil {
		defer progressLog.Close()
	}

	parserReader, parserWriter := io.Pipe()
	parseDone := make(chan struct{})
	var parseAgg *streamAggregate
	var parseErr error
	go func() {
		defer close(parseDone)
		mirrored, mirrorDone := harnesses.MirrorEvents(out, progressLog, ctx)
		parseAgg, parseErr = parsePiStream(runCtx, parserReader, mirrored, req.Metadata, seq)
		close(mirrored)
		<-mirrorDone
	}()

	stdoutDone := make(chan struct{})
	go func() {
		defer close(stdoutDone)
		_, _ = io.Copy(parserWriter, outputPipes.Stdout)
		_ = parserWriter.Close()
	}()

	var stderrBuf strings.Builder
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		_, _ = io.Copy(&stringBuilderWriter{&stderrBuf}, outputPipes.Stderr)
	}()

	var timedOut atomic.Bool
	if req.Timeout > 0 {
		stop := make(chan struct{})
		go func() {
			select {
			case <-stop:
			case <-time.After(req.Timeout):
				timedOut.Store(true)
				cancel()
			}
		}()
		defer close(stop)
	}

	// Wait for stdout to be fully read; context cancellation also wakes us up.
	// Either way, the defer ensures process group is killed on function exit.
	select {
	case <-runCtx.Done():
		_ = batch.Stop()
	case <-stdoutDone:
	}

	<-stderrDone
	<-parseDone
	runErr = batch.Wait()
	stderr = stderrBuf.String()

	switch {
	case timedOut.Load():
		return parseAgg, -1, stderr, context.DeadlineExceeded, "timed_out"
	case ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled):
		return parseAgg, -1, stderr, ctx.Err(), "cancelled"
	case ctx.Err() != nil && errors.Is(ctx.Err(), context.DeadlineExceeded):
		return parseAgg, -1, stderr, ctx.Err(), "timed_out"
	case runErr != nil:
		ec := -1
		var exitErr *osexec.ExitError
		if errors.As(runErr, &exitErr) {
			ec = exitErr.ExitCode()
		}
		return parseAgg, ec, stderr, runErr, "failed"
	}
	if parseErr != nil && !errors.Is(parseErr, context.Canceled) {
		return parseAgg, 0, stderr, parseErr, "failed"
	}
	return parseAgg, 0, stderr, nil, "success"
}

var piPortableFixedArguments = []string{
	"--no-extensions",
	"--no-skills",
	"--no-prompt-templates",
	"--no-themes",
}

var defaultBaseArgs = []string{
	"--mode", "json",
	"--print",
	"--no-session",
}

func piPortableArguments(base []string, req harnesses.ExecuteRequest, promptMode string) ([]string, error) {
	return piPortableArgumentsWithDiscovery(nil, base, req, promptMode)
}

func piPortableArgumentsWithDiscovery(cache *harnesses.ModelDiscoveryCache, base []string, req harnesses.ExecuteRequest, promptMode string) ([]string, error) {
	if err := validatePiPortableLaterArguments(base); err != nil {
		return nil, err
	}
	modelResolution := harnesses.ResolveRunnerModelWithProvenance(cache, "pi", modelcatalog.SurfaceGemini, req.Model, req.ModelProvenance, fallbackDefaultModel)
	if modelResolution.Error != "" {
		return nil, errors.New(modelResolution.Error)
	}
	args := append([]string(nil), piPortableFixedArguments...)
	args = append(args, base...)
	if req.Provider != "" {
		args = append(args, "--provider", req.Provider)
	}
	if modelResolution.ResolvedModel != "" {
		args = append(args, "--model", modelResolution.ResolvedModel)
	}
	if value := harnesses.AdapterReasoningValue(req); value != "" {
		args = append(args, "--thinking", value)
	}
	if promptMode == "arg" && req.Prompt != "" && piPortableConflictingArgument(req.Prompt) {
		return nil, piPortableRuntimeError("request arguments conflict with fixed resource controls")
	}
	if promptMode == "arg" && req.Prompt != "" {
		args = append(args, req.Prompt)
	}
	return args, nil
}

func validatePiPortableLaterArguments(arguments []string) error {
	for _, argument := range arguments {
		if piPortableConflictingArgument(argument) {
			return piPortableRuntimeError("configured arguments conflict with fixed resource controls")
		}
	}
	return nil
}

func piPortableConflictingArgument(argument string) bool {
	key := argument
	if index := strings.IndexByte(key, '='); index >= 0 {
		key = key[:index]
	}
	switch key {
	case "--extension", "-e", "--no-extensions", "-ne",
		"--skill", "--no-skills", "-ns",
		"--prompt-template", "--no-prompt-templates", "-np",
		"--theme", "--no-themes":
		return true
	default:
		return false
	}
}

type stringBuilderWriter struct {
	sb *strings.Builder
}

func (w *stringBuilderWriter) Write(p []byte) (int, error) {
	return w.sb.Write(p)
}

func trimErrorBlob(s string) string {
	const max = 2048
	s = strings.TrimSpace(s)
	if len(s) > max {
		return s[:max] + "...(truncated)"
	}
	return s
}

// DefaultModelSnapshot implements harnesses.ModelDiscoveryHarness. It calls
// the live pi --list-models discovery helper with a sensible timeout; on failure,
// returns ErrModelDiscoveryEvidenceMissing per the no-static-fallback principle.
func (r *Runner) DefaultModelSnapshot() (harnesses.ModelDiscoverySnapshot, error) {
	binary := r.Binary
	if binary == "" {
		binary = "pi"
	}
	snapshot, err := readPiModelDiscoveryFromListModels(context.Background(), binary)
	if err != nil {
		return harnesses.ModelDiscoverySnapshot{}, fmt.Errorf("model discovery: %w", err)
	}
	if len(snapshot.Models) == 0 {
		return harnesses.ModelDiscoverySnapshot{}, harnesses.ErrModelDiscoveryEvidenceMissing
	}
	return snapshot, nil
}

// SupportedAliases returns nil: pi requires exact provider/model identifiers
// and recognizes no family alias. Implements
// harnesses.ModelDiscoveryHarness.
func (r *Runner) SupportedAliases() []string {
	return nil
}

// ResolveModelAlias always returns harnesses.ErrAliasNotResolvable because
// pi does not recognize family aliases. Implements
// harnesses.ModelDiscoveryHarness.
func (r *Runner) ResolveModelAlias(family string, snapshot harnesses.ModelDiscoverySnapshot) (string, error) {
	return "", harnesses.ErrAliasNotResolvable
}
