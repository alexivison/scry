package gitexec

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPullRequestDiff(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell executable as gh")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	const url = "https://github.com/owner/example-app/pull/123"

	if _, err := PullRequestDiff(context.Background(), url); err == nil || !strings.Contains(err.Error(), "GitHub CLI") {
		t.Fatalf("expected an install hint without gh, got %v", err)
	}

	const script = `#!/bin/sh
if [ "$1" = pr ] && [ "$2" = diff ] && [ "$3" = 'https://github.com/owner/example-app/pull/123' ] && [ "$4" = --color=never ]; then
    printf 'diff --git a/example.txt b/example.txt\n'
elif [ "$1" = pr ] && [ "$2" = view ] && [ "$3" = 'https://github.com/owner/example-app/pull/123' ] && [ "$4" = --json ] && [ "$5" = body ]; then
    printf '{"body":"Dry run exports keep the destination untouched."}\n'
else
    printf 'could not load pull request\n' >&2
    exit 1
fi
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	if diff, err := PullRequestDiff(context.Background(), url); err != nil || diff != "diff --git a/example.txt b/example.txt\n" {
		t.Fatalf("PullRequestDiff() = %q, %v", diff, err)
	}
	if body, err := PullRequestBody(context.Background(), url); err != nil || body != "Dry run exports keep the destination untouched." {
		t.Fatalf("PullRequestBody() = %q, %v", body, err)
	}
	if _, err := PullRequestDiff(context.Background(), url+"4"); err == nil || err.Error() != "could not load pull request" {
		t.Fatalf("expected stderr from gh, got %v", err)
	}
	if _, err := PullRequestBody(context.Background(), url+"4"); err == nil || err.Error() != "could not load pull request" {
		t.Fatalf("expected stderr from gh, got %v", err)
	}
}
