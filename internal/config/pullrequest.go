package config

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// pullRequestHost is the only host pull requests are read from.
const pullRequestHost = "github.com"

// PullRequest identifies a pull request on GitHub.com.
type PullRequest struct {
	Repository string // owner/name
	Number     int
}

func (p PullRequest) String() string {
	return fmt.Sprintf("%s#%d", p.Repository, p.Number)
}

func (p PullRequest) URL() string {
	return fmt.Sprintf("https://%s/%s/pull/%d", pullRequestHost, p.Repository, p.Number)
}

// Host returns the host that serves the pull request.
func (p PullRequest) Host() string { return pullRequestHost }

// Owner returns the account that owns the repository.
func (p PullRequest) Owner() string {
	owner, _, _ := strings.Cut(p.Repository, "/")
	return owner
}

// Name returns the repository name without its owner.
func (p PullRequest) Name() string {
	_, name, _ := strings.Cut(p.Repository, "/")
	return name
}

var pullRequestPath = regexp.MustCompile(`^/([A-Za-z0-9-]+/[A-Za-z0-9_.-]+)/pull/([1-9][0-9]*)(?:/(?:files|changes|commits|checks))?/?$`)
var errPullRequestURL = errors.New("expected a GitHub pull request URL like https://github.com/owner/repo/pull/123")

func parsePullRequestArgs(args []string) (*PullRequest, error) {
	if len(args) == 0 {
		return nil, nil
	}
	if len(args) != 1 {
		return nil, fmt.Errorf("expected one GitHub pull request URL")
	}

	u, err := url.Parse(args[0])
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, "github.com") || u.User != nil {
		return nil, errPullRequestURL
	}
	match := pullRequestPath.FindStringSubmatch(u.EscapedPath())
	if match == nil {
		return nil, errPullRequestURL
	}
	_, repo, _ := strings.Cut(match[1], "/")
	number, err := strconv.Atoi(match[2])
	if err != nil || repo == "." || repo == ".." {
		return nil, errPullRequestURL
	}
	return &PullRequest{Repository: match[1], Number: number}, nil
}
