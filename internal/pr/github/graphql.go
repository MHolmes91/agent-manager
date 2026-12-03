package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	osexec "os/exec"
	"strings"
)

// gqlError is one entry of a response's errors; path names the field it failed, when GitHub gives one.
type gqlError struct {
	Type    string `json:"type"`
	Message string `json:"message"`
	Path    []any  `json:"path"`
}

// splitErrors sorts errs by the list node their path names under at (["search", "nodes"] for a
// search page): byNode holds those naming a node by its index, rest the others.
func splitErrors(errs []gqlError, at ...string) (byNode map[int][]gqlError, rest []gqlError) {
	byNode = map[int][]gqlError{}
	for _, e := range errs {
		if i, ok := nodeIndex(e.Path, at); ok {
			byNode[i] = append(byNode[i], e)
		} else {
			rest = append(rest, e)
		}
	}
	return byNode, rest
}

func nodeIndex(path []any, at []string) (int, bool) {
	if len(path) <= len(at) {
		return 0, false
	}
	for i, name := range at {
		if s, ok := path[i].(string); !ok || s != name {
			return 0, false
		}
	}
	f, ok := path[len(at)].(float64)
	if !ok || f < 0 || f != float64(int(f)) {
		return 0, false
	}
	return int(f), true
}

func messages(errs []gqlError) []string {
	var out []string
	for _, e := range errs {
		out = append(out, e.Message)
	}
	return out
}

func warnTexts(prefix string, errs []gqlError) []string {
	var out []string
	for _, e := range errs {
		out = append(out, prefix+"graphql: "+e.Message)
	}
	return out
}

func prefix(repo string, n int) string { return fmt.Sprintf("%s#%d: ", repo, n) }

func (r *reader) graphql(ctx context.Context, args ...string) (json.RawMessage, []gqlError, error) {
	out, err := r.run.Run(ctx, "gh", append([]string{"api", "graphql"}, args...)...)
	if err != nil {
		return nil, nil, mapError(scrub(err))
	}
	var env struct {
		Data   json.RawMessage `json:"data"`
		Errors []gqlError      `json:"errors"`
	}
	if err := json.Unmarshal(out, &env); err != nil {
		return nil, nil, fmt.Errorf("decode gh api graphql output: %w", err)
	}
	var msgs []string
	rateLimited := false
	for _, e := range env.Errors {
		msgs = append(msgs, e.Message)
		if e.Type == "RATE_LIMITED" || strings.Contains(strings.ToLower(e.Message), "rate limit") {
			rateLimited = true
		}
	}
	empty := len(env.Data) == 0 || string(env.Data) == "null"
	switch {
	case rateLimited && empty:
		return nil, nil, fmt.Errorf("%w: %s", ErrRateLimited, strings.Join(msgs, "; "))
	case empty && len(msgs) > 0:
		return nil, nil, fmt.Errorf("graphql: %s", strings.Join(msgs, "; "))
	case empty:
		return nil, nil, errors.New("graphql: empty response")
	}
	var cost struct {
		RateLimit *struct {
			Cost int `json:"cost"`
		} `json:"rateLimit"`
	}
	if json.Unmarshal(env.Data, &cost) == nil && cost.RateLimit != nil {
		r.record(cost.RateLimit.Cost)
	}
	return env.Data, env.Errors, nil
}

func mapError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, osexec.ErrNotFound) {
		return fmt.Errorf("%w: %v", ErrNotInstalled, err)
	}
	text := strings.ToLower(err.Error())
	has := func(subs ...string) bool {
		for _, s := range subs {
			if strings.Contains(text, s) {
				return true
			}
		}
		return false
	}
	switch {
	case has("command not found", "executable file not found"):
		return fmt.Errorf("%w: %v", ErrNotInstalled, err)
	case has("auth login", "not logged in", "bad credentials", "http 401"):
		return fmt.Errorf("%w: %v", ErrNotAuthenticated, err)
	case has("rate limit"):
		return fmt.Errorf("%w: %v", ErrRateLimited, err)
	case has("error connecting to", "dial tcp", "no such host", "network is unreachable", "i/o timeout", "could not resolve host", "connection refused", "tls handshake timeout"):
		return fmt.Errorf("%w: %v", ErrOffline, err)
	}
	return err
}
