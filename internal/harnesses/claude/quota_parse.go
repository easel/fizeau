package claude

import (
	"strings"

	"github.com/easel/fizeau/internal/harnesses"
	"github.com/easel/fizeau/internal/harnesses/anthropic"
)

func stripANSI(s string) string { return anthropic.StripANSI(s) }

// parseClaudePlanAccount delegates to the shared anthropic plan scanner. See
// anthropic.ParseClaudePlanAccount for why the plan is captured from the
// startup banner on Claude Code >= 2.1.260.
func parseClaudePlanAccount(text string) *harnesses.AccountInfo {
	return anthropic.ParseClaudePlanAccount(text)
}

// parseClaudeUsageOutput parses the transport-neutral text derived from a
// supervised Claude /usage PTY probe by delegating to the shared anthropic
// parser.
func parseClaudeUsageOutput(text string) ([]harnesses.QuotaWindow, *harnesses.AccountInfo) {
	return anthropic.ParseClaudeUsageOutput(text)
}

func normalizeClaudePlanType(plan string) string { return anthropic.NormalizeClaudePlanType(plan) }

func extractResetsText(line string) string {
	index := strings.Index(strings.ToLower(line), "resets")
	if index < 0 {
		return ""
	}
	return strings.TrimSpace(line[index+len("resets"):])
}
