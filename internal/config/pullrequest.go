package config

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// PullRequest identifies a pull request on GitHub.com.
type PullRequest struct {
	Repository string
	Number     int
}

func (p PullRequest) String() string {
	return fmt.Sprintf("%s#%d", p.Repository, p.Number)
}

func (p PullRequest) URL() string {
	return fmt.Sprintf("https://github.com/%s/pull/%d", p.Repository, p.Number)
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
