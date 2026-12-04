package prdiff

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// Info is what the review needs to know about a PR before fetching it.
type Info struct {
	BaseBranch string `json:"baseRefName"`
	HeadSHA    string `json:"headRefOid"`
}

// InfoFunc reads Info for a PR of repo ("owner/name"); GHInfo is the
// production implementation.
type InfoFunc func(ctx context.Context, repoRoot, repo string, number int) (Info, error)

// GHInfo asks gh for the PR's base branch and head commit. An empty repo
// lets gh pick the repository from repoRoot's remotes.
func GHInfo(ctx context.Context, repoRoot, repo string, number int) (Info, error) {
	args := []string{"pr", "view", strconv.Itoa(number)}
	if repo != "" {
		if _, _, err := splitRepo(repo); err != nil {
			return Info{}, err
		}
		args = append(args, "--repo", repo)
	}
	cmd := exec.CommandContext(ctx, "gh", append(args, "--json", "baseRefName,headRefOid")...)
	cmd.Dir = repoRoot
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return Info{}, fmt.Errorf("gh pr view %d: %w: %s", number, err, msg)
		}
		return Info{}, fmt.Errorf("gh pr view %d: %w", number, err)
	}
	var info Info
	if err := json.Unmarshal(stdout.Bytes(), &info); err != nil {
		return Info{}, fmt.Errorf("gh pr view %d: parse output: %w", number, err)
	}
	return info, nil
}
