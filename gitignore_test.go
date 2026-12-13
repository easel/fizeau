package fizeau_test

import (
	"errors"
	"os/exec"
	"strings"
	"testing"
)

func TestGitignoreIgnoresDDxRunStateDir(t *testing.T) {
	repoRoot := gitRepoRoot(t)

	assertGitTracked(t, repoRoot, ".ddx/beads.jsonl")

	for _, path := range []string{
		".ddx/run-state/example.json",
		".ddx/executions/example/prompt.md",
		".ddx/attachments/example/events.jsonl",
		".fizeau/sessions/example.jsonl",
	} {
		ignored, output := gitCheckIgnore(t, repoRoot, path)
		if !ignored {
			t.Fatalf("expected %s to be gitignored", path)
		}
		if output != path {
			t.Fatalf("git check-ignore output = %q, want %q", output, path)
		}
	}

	ignored, output := gitCheckIgnore(t, repoRoot, ".ddx/beads.jsonl")
	if ignored {
		t.Fatalf("expected tracked DDx audit file to remain unignored, got output %q", output)
	}
}

func gitRepoRoot(t testing.TB) string {
	t.Helper()

	cmd := exec.Command("git", "rev-parse", "--show-toplevel")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git rev-parse --show-toplevel: %v", err)
	}

	return strings.TrimSpace(string(out))
}

func assertGitTracked(t testing.TB, repoRoot, path string) {
	t.Helper()

	cmd := exec.Command("git", "ls-files", "--error-unmatch", path)
	cmd.Dir = repoRoot
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git ls-files --error-unmatch %s: %v\n%s", path, err, strings.TrimSpace(string(out)))
	}
}

func gitCheckIgnore(t testing.TB, repoRoot, path string) (bool, string) {
	t.Helper()

	cmd := exec.Command("git", "check-ignore", path)
	cmd.Dir = repoRoot
	out, err := cmd.CombinedOutput()
	trimmed := strings.TrimSpace(string(out))
	if err == nil {
		return true, trimmed
	}

	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return false, trimmed
	}

	t.Fatalf("git check-ignore %s: %v\n%s", path, err, trimmed)
	return false, ""
}
