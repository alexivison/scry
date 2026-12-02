package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParsePullRequestURL(t *testing.T) {
	t.Parallel()
	const canonical = "https://github.com/owner/example-app/pull/123"
	for _, url := range []string{
		canonical,
		canonical + "/",
		canonical + "/files?diff=split#diff-abc",
	} {
		cfg, err := Parse([]string{url}, noConfigFiles())
		if err != nil {
			t.Fatalf("Parse(%q): %v", url, err)
		}
		if cfg.PullRequest == nil || cfg.PullRequest.URL() != canonical || cfg.PullRequest.String() != "owner/example-app#123" {
			t.Errorf("Parse(%q).PullRequest = %+v, want %s", url, cfg.PullRequest, canonical)
		}
	}
}

func TestPullRequestIdentity(t *testing.T) {
	t.Parallel()
	for _, url := range []string{
		"https://github.com/Owner/example-app/pull/123",
		"https://GitHub.com/Owner/example-app/pull/123/files",
	} {
		cfg, err := Parse([]string{url}, noConfigFiles())
		if err != nil {
			t.Fatalf("Parse(%q): %v", url, err)
		}
		pr := cfg.PullRequest
		if pr.Host() != "github.com" || pr.Owner() != "Owner" || pr.Name() != "example-app" || pr.Number != 123 {
			t.Errorf("Parse(%q) identity = %q %q %q #%d, want github.com Owner example-app #123", url, pr.Host(), pr.Owner(), pr.Name(), pr.Number)
		}
		if got := pr.Owner() + "/" + pr.Name(); got != pr.Repository {
			t.Errorf("Owner/Name = %q, want Repository %q", got, pr.Repository)
		}
	}
}

func TestParseRejectsInvalidPullRequestArguments(t *testing.T) {
	t.Parallel()
	const validURL = "https://github.com/owner/example-app/pull/123"
	for _, args := range [][]string{
		{"pr"},
		{"pr", validURL},
		{validURL, "extra"},
		{"https://example.com/owner/example-app/pull/123"},
		{"https://github.com/owner/example-app/issues/123"},
		{"https://github.com/owner/example-app/pull/0"},
		{"https://github.com/owner/example-app/pull/123/extra"},
		{"https://owner@github.com/owner/example-app/pull/123"},
		{"--base=origin/main", validURL},
		{"--head=HEAD", validURL},
		{validURL, "--commit"},
	} {
		if _, err := Parse(args, noConfigFiles()); err == nil {
			t.Errorf("Parse(%v) accepted invalid arguments", args)
		}
	}
}

func TestParsePullRequestUsesUserConfig(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	userPath := filepath.Join(dir, "config.toml")
	repoPath := filepath.Join(dir, ".scry.toml")
	if err := os.WriteFile(userPath, []byte("[filelist]\ngroup_by_directory = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(repoPath, []byte("[filelist]\ngroup_by_directory = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Parse([]string{"https://github.com/owner/example-app/pull/123"}, WithConfigPaths(userPath, repoPath))
	if err != nil || !cfg.GroupByDirectory {
		t.Fatalf("remote review should use user config, got %+v, %v", cfg, err)
	}
}
