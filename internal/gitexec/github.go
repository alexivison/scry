package gitexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
	"unicode"
)

const maxPullRequestDiffBytes = 32 << 20
const maxPullRequestBodyBytes = 1 << 20

// PullRequestDiff fetches the cumulative GitHub diff for a canonical PR URL.
func PullRequestDiff(ctx context.Context, url string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, DefaultTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "gh", "pr", "diff", url, "--color=never")
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GH_PAGER=cat")
	cmd.WaitDelay = time.Second
	var stderr commandStderr
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", fmt.Errorf("install the GitHub CLI (gh) and run gh auth login to open pull request URLs")
		}
		return "", err
	}

	raw, readErr := io.ReadAll(io.LimitReader(stdout, maxPullRequestDiffBytes+1))
	if readErr != nil || len(raw) > maxPullRequestDiffBytes {
		cancel()
	}
	runErr := cmd.Wait()
	if len(raw) > maxPullRequestDiffBytes {
		return "", fmt.Errorf("pull request diff exceeds %d MiB", maxPullRequestDiffBytes>>20)
	}
	if readErr != nil {
		return "", readErr
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if runErr != nil {
		if msg := strings.Join(strings.Fields(safeDiffText(stderr.String())), " "); msg != "" {
			return "", fmt.Errorf("%s", msg)
		}
		return "", fmt.Errorf("gh pr diff: %w", runErr)
	}
	return safeDiffText(string(raw)), nil
}

// PullRequestBody fetches the description for a canonical GitHub PR URL.
func PullRequestBody(ctx context.Context, url string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, DefaultTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "gh", "pr", "view", url, "--json", "body")
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GH_PAGER=cat")
	cmd.WaitDelay = time.Second
	var stderr commandStderr
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", fmt.Errorf("install the GitHub CLI (gh) and run gh auth login to open pull request URLs")
		}
		return "", err
	}

	raw, readErr := io.ReadAll(io.LimitReader(stdout, maxPullRequestBodyBytes+1))
	if readErr != nil || len(raw) > maxPullRequestBodyBytes {
		cancel()
	}
	runErr := cmd.Wait()
	if len(raw) > maxPullRequestBodyBytes {
		return "", fmt.Errorf("pull request description exceeds %d MiB", maxPullRequestBodyBytes>>20)
	}
	if readErr != nil {
		return "", readErr
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if runErr != nil {
		if msg := strings.Join(strings.Fields(safeDiffText(stderr.String())), " "); msg != "" {
			return "", fmt.Errorf("%s", msg)
		}
		return "", fmt.Errorf("gh pr view: %w", runErr)
	}

	var response struct {
		Body string `json:"body"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return "", fmt.Errorf("parse GitHub pull request description: %w", err)
	}
	return safeDiffText(response.Body), nil
}

type commandStderr struct{ strings.Builder }

func (b *commandStderr) Write(p []byte) (int, error) {
	b.Builder.Write(p[:min(len(p), 4096-b.Len())])
	return len(p), nil
}

func safeDiffText(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, text)
}
