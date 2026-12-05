package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	osexec "os/exec"
	"strings"
	"text/tabwriter"
	"time"
	"unicode/utf8"

	prexec "github.com/YoanWai/agent-manager/internal/pr/exec"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/pr/prconfig"
)

const (
	usagePRRepo       = "pr repo <add|list|remove>"
	usagePRRepoAdd    = "pr repo add <owner/name> [--path <dir>] [--no-check]"
	usagePRRepoList   = "pr repo list"
	usagePRRepoRemove = "pr repo remove <owner/name>"

	prRepoGHTimeout  = 30 * time.Second
	prRepoInputLimit = 100
	prRepoGHLimit    = 300
)

var prRepoRunner prexec.Runner = prexec.OS{}

func prRepoCommand() command {
	verbs := []command{
		{
			name:  "add",
			usage: usagePRRepoAdd,
			about: "add a repository to the PR view, checking it with gh first; --path is the local clone, --no-check skips gh",
			run: func(args []string, _ func() string, _ string) error {
				return runPRRepoAdd(os.Stdout, prRepoRunner, args)
			},
		},
		{
			name:  "list",
			usage: usagePRRepoList,
			about: "list the repositories the PR view reads, with where each comes from",
			run: func(args []string, _ func() string, _ string) error {
				return runPRRepoList(os.Stdout, args)
			},
		},
		{
			name:  "remove",
			usage: usagePRRepoRemove,
			about: "remove a repository this command added; repositories in prr's config.toml are edited there",
			run: func(args []string, _ func() string, _ string) error {
				return runPRRepoRemove(os.Stdout, args)
			},
		},
	}
	return command{
		name:  "repo",
		usage: usagePRRepo,
		about: "choose which repositories the PR view reads",
		verbs: verbs,
		run: func(args []string, caller func() string, configDir string) error {
			return dispatch(os.Stdout, "pr repo", verbs, args, caller, configDir)
		},
	}
}

func prRepoBound(s string, limit int) string {
	s = list.OneLine(s)
	if utf8.RuneCountInString(s) > limit {
		s = string([]rune(s)[:limit-3]) + "..."
	}
	return s
}

// prRepoInput leaves a valid name whole and bounds only text that failed validation.
func prRepoInput(s string) string {
	if prconfig.CheckRepoName(s) == nil {
		return s
	}
	return prRepoBound(s, prRepoInputLimit)
}

func prRepoErrorf(format string, args ...any) error {
	return errors.New(list.OneLine(fmt.Sprintf(format, args...)))
}

func prRepoParse(out io.Writer, set *flag.FlagSet, args []string, min, max int) ([]string, error) {
	operands, err := parseCommand(out, set, args, min, max)
	if err == nil || errors.Is(err, ErrUsageShown) {
		return operands, err
	}
	if cause := errors.Unwrap(err); cause != nil {
		return nil, fmt.Errorf("%s; usage: agent-manager %s", prRepoInput(cause.Error()), set.Name())
	}
	return nil, err
}

func prRepoLoad() (prconfig.Config, error) {
	cfg, err := prconfig.Load(prconfig.DefaultPath())
	if errors.Is(err, prconfig.ErrNoRepos) || errors.Is(err, fs.ErrNotExist) {
		return prconfig.Config{}, nil
	}
	return cfg, err
}

func prRepoCheckUnlisted(cfg prconfig.Config, name string) error {
	repo, ok := cfg.RepoByName(name)
	switch {
	case !ok:
		return nil
	case repo.Source == prconfig.SourcePrr:
		return prRepoErrorf("%s is already configured in %s: edit that file", prRepoInput(name), prconfig.DefaultPath())
	default:
		return prRepoErrorf("%s is already added", prRepoInput(name))
	}
}

func runPRRepoAdd(out io.Writer, runner prexec.Runner, args []string) error {
	set := newFlagSet(usagePRRepoAdd)
	path := set.String("path", "", "local clone of the repository")
	noCheck := set.Bool("no-check", false, "add without asking gh whether the repository exists")
	operands, err := prRepoParse(out, set, args, 1, 1)
	if err != nil {
		return err
	}
	pathGiven := false
	set.Visit(func(f *flag.Flag) { pathGiven = pathGiven || f.Name == "path" })
	if pathGiven && *path == "" {
		return usageError(usagePRRepoAdd)
	}
	name := operands[0]
	if err := prconfig.CheckRepoName(name); err != nil {
		return prRepoErrorf("%v", err)
	}
	stored, err := prconfig.CanonicalRepoPath(*path)
	if err != nil {
		return prRepoErrorf("%v", err)
	}
	cfg, err := prRepoLoad()
	if err != nil {
		return prRepoErrorf("%v", err)
	}
	if err := prRepoCheckUnlisted(cfg, name); err != nil {
		return err
	}
	if !*noCheck {
		canonical, err := prRepoCheck(runner, name)
		if err != nil {
			return err
		}
		name = canonical
	}
	if _, err := prconfig.AppendRepo(name, stored); err != nil {
		if errors.Is(err, prconfig.ErrDuplicate) {
			return prRepoErrorf("%s is already added", prRepoInput(name))
		}
		return prRepoErrorf("%v", err)
	}
	if stored == "" {
		stored = "no clone path"
	}
	_, err = fmt.Fprintf(out, "added %s (%s)\nrun r in the PR view to read it\n", name, list.OneLine(stored))
	return err
}

func prRepoCheck(runner prexec.Runner, name string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), prRepoGHTimeout)
	defer cancel()
	data, err := runner.Run(ctx, "gh", "repo", "view", name, "--json", "nameWithOwner,isArchived")
	if err != nil {
		cause := prRepoGHCause(err)
		if ctx.Err() != nil {
			cause = "timed out after " + prRepoGHTimeout.String()
		}
		return "", prRepoErrorf("cannot check %s with gh: %s (--no-check skips the check)", name, cause)
	}
	var view struct {
		NameWithOwner string `json:"nameWithOwner"`
		IsArchived    *bool  `json:"isArchived"`
	}
	if err := json.Unmarshal(data, &view); err != nil || view.IsArchived == nil || prconfig.CheckRepoName(view.NameWithOwner) != nil {
		return "", prRepoErrorf("cannot check %s with gh: incomplete answer (--no-check skips the check)", name)
	}
	if !strings.EqualFold(view.NameWithOwner, name) {
		return "", prRepoErrorf("gh answered %s for %s: not the repository you named", view.NameWithOwner, name)
	}
	if *view.IsArchived {
		return "", prRepoErrorf("%s is archived on GitHub: --no-check adds it anyway", view.NameWithOwner)
	}
	return view.NameWithOwner, nil
}

// prRepoGHCause leads with what gh said, never with the argv the runner's own error text starts with.
func prRepoGHCause(err error) string {
	var failure *prexec.Error
	if !errors.As(err, &failure) {
		return err.Error()
	}
	for _, line := range strings.Split(failure.Stderr, "\n") {
		if line = strings.TrimSpace(list.OneLine(line)); line != "" {
			return prRepoBound(line, prRepoGHLimit)
		}
	}
	if errors.Is(failure.Err, osexec.ErrNotFound) {
		return "gh is not installed or not on PATH"
	}
	return failure.Err.Error()
}

func runPRRepoList(out io.Writer, args []string) error {
	set := newFlagSet(usagePRRepoList)
	if _, err := prRepoParse(out, set, args, 0, 0); err != nil {
		return err
	}
	cfg, err := prRepoLoad()
	if err != nil {
		return prRepoErrorf("%v", err)
	}
	if len(cfg.Repos) == 0 {
		_, err := fmt.Fprintln(out, `no PR repos configured: add [repos."owner/name"] with a path to `+list.OneLine(prconfig.DefaultPath()))
		return err
	}
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	for _, repo := range cfg.Repos {
		path := list.OneLine(repo.Path)
		if path == "" {
			path = "-"
		}
		fmt.Fprintf(table, "%s\t%s\t%s\n", prRepoInput(repo.Name), list.OneLine(repo.Source), path)
	}
	return table.Flush()
}

func runPRRepoRemove(out io.Writer, args []string) error {
	set := newFlagSet(usagePRRepoRemove)
	operands, err := prRepoParse(out, set, args, 1, 1)
	if err != nil {
		return err
	}
	name := operands[0]
	cfg, loadErr := prRepoLoad()
	if repo, ok := cfg.RepoByName(name); ok && repo.Source == prconfig.SourcePrr {
		return prRepoErrorf("%s comes from %s: edit that file", prRepoInput(name), prconfig.DefaultPath())
	}
	if prconfig.CheckRepoName(name) == nil {
		err = prconfig.RemoveRepo(name)
	} else {
		err = prconfig.ErrNotFound
	}
	switch {
	case errors.Is(err, prconfig.ErrNotFound) && loadErr != nil:
		return prRepoErrorf("%v", loadErr)
	case errors.Is(err, prconfig.ErrNotFound):
		return prRepoErrorf("%s is not in %s", prRepoInput(name), prconfig.ReposPath())
	case err != nil:
		return prRepoErrorf("%v", err)
	}
	_, err = fmt.Fprintf(out, "removed %s\n", prRepoInput(name))
	return err
}
