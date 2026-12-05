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
	"path/filepath"
	"regexp"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"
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

	prRepoGHTimeout = 30 * time.Second
	prRepoTextLimit = 200
	prRepoPathLimit = 4096
)

var prRepoNamePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

func prRepoCommand() command {
	verbs := []command{
		{
			name:  "add",
			usage: usagePRRepoAdd,
			about: "add a repository to the PR view, checking it with gh first; --path is the local clone, --no-check skips gh",
			run: func(args []string, _ func() string, _ string) error {
				return runPRRepoAdd(os.Stdout, prexec.OS{}, args)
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

// prRepoText makes anything echoed from an argument, a file or gh safe for one terminal line.
func prRepoText(s string) string {
	s = list.OneLine(s)
	if utf8.RuneCountInString(s) > prRepoTextLimit {
		s = string([]rune(s)[:prRepoTextLimit]) + "..."
	}
	return s
}

func prRepoErrorf(format string, args ...any) error {
	return errors.New(prRepoText(fmt.Sprintf(format, args...)))
}

// prRepoName applies prconfig's name rules before a name reaches gh or a file.
func prRepoName(name string) bool {
	owner, repo, _ := strings.Cut(name, "/")
	if len(name) > 140 || len(owner) > 39 || len(repo) > 100 || !prRepoNamePattern.MatchString(name) {
		return false
	}
	for _, segment := range []string{owner, repo} {
		if segment == "." || segment == ".." || strings.HasPrefix(segment, "-") {
			return false
		}
	}
	return true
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
		return prRepoErrorf("%s is already configured in %s: edit that file", name, prconfig.DefaultPath())
	default:
		return prRepoErrorf("%s is already added", name)
	}
}

func runPRRepoAdd(out io.Writer, runner prexec.Runner, args []string) error {
	set := newFlagSet(usagePRRepoAdd)
	path := set.String("path", "", "local clone of the repository")
	noCheck := set.Bool("no-check", false, "add without asking gh whether the repository exists")
	operands, err := parseCommand(out, set, args, 1, 1)
	if err != nil {
		return err
	}
	pathGiven := false
	set.Visit(func(f *flag.Flag) { pathGiven = pathGiven || f.Name == "path" })
	if pathGiven && *path == "" {
		return usageError(usagePRRepoAdd)
	}
	name := operands[0]
	if !prRepoName(name) {
		return prRepoErrorf("%q is not a repository name: use owner/name with letters, digits, '_', '.' and '-'", name)
	}
	if err := prRepoCheckPath(*path); err != nil {
		return err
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
		if !strings.EqualFold(canonical, name) {
			if err := prRepoCheckUnlisted(cfg, canonical); err != nil {
				return err
			}
		}
		name = canonical
	}
	if _, err := prconfig.AppendRepo(name, *path); err != nil {
		if errors.Is(err, prconfig.ErrDuplicate) {
			return prRepoErrorf("%s is already added", name)
		}
		return prRepoErrorf("%v", err)
	}
	where := "no clone path"
	if *path != "" {
		where = prRepoText(*path)
	}
	if cfg, err := prRepoLoad(); err == nil {
		if repo, ok := cfg.RepoByName(name); ok && repo.Path != "" {
			where = prRepoText(repo.Path)
		}
	}
	_, err = fmt.Fprintf(out, "added %s (%s)\nrun r in the PR view to read it\n", prRepoText(name), where)
	return err
}

// prRepoCheckPath fails a bad --path before the network call; AppendRepo stays the authority on what is stored.
func prRepoCheckPath(path string) error {
	if path == "" {
		return nil
	}
	expanded := path
	if path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, "~"+string(filepath.Separator)) {
		home, err := os.UserHomeDir()
		if err != nil {
			return prRepoErrorf("path %q: no home directory", path)
		}
		expanded = filepath.Join(home, path[1:])
	}
	if len(expanded) > prRepoPathLimit || !utf8.ValidString(expanded) || strings.IndexFunc(expanded, unicode.IsControl) >= 0 {
		return prRepoErrorf("path %q: not a usable directory name", path)
	}
	if !filepath.IsAbs(expanded) {
		return prRepoErrorf("path %q: must be absolute", path)
	}
	if fi, err := os.Stat(expanded); err != nil || !fi.IsDir() {
		return prRepoErrorf("path %q: not an existing directory", path)
	}
	return nil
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
		IsArchived    bool   `json:"isArchived"`
	}
	if err := json.Unmarshal(data, &view); err != nil || !prRepoName(view.NameWithOwner) {
		return "", prRepoErrorf("cannot check %s with gh: unexpected answer (--no-check skips the check)", name)
	}
	if view.IsArchived {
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
			return line
		}
	}
	if errors.Is(failure.Err, osexec.ErrNotFound) {
		return "gh is not installed or not on PATH"
	}
	return failure.Err.Error()
}

func runPRRepoList(out io.Writer, args []string) error {
	set := newFlagSet(usagePRRepoList)
	if _, err := parseCommand(out, set, args, 0, 0); err != nil {
		return err
	}
	cfg, err := prRepoLoad()
	if err != nil {
		return prRepoErrorf("%v", err)
	}
	if len(cfg.Repos) == 0 {
		_, err := fmt.Fprintln(out, `no PR repos configured: add [repos."owner/name"] with a path to `+prRepoText(prconfig.DefaultPath()))
		return err
	}
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	for _, repo := range cfg.Repos {
		path := prRepoText(repo.Path)
		if path == "" {
			path = "-"
		}
		fmt.Fprintf(table, "%s\t%s\t%s\n", prRepoText(repo.Name), prRepoText(repo.Source), path)
	}
	return table.Flush()
}

func runPRRepoRemove(out io.Writer, args []string) error {
	set := newFlagSet(usagePRRepoRemove)
	operands, err := parseCommand(out, set, args, 1, 1)
	if err != nil {
		return err
	}
	name := operands[0]
	cfg, loadErr := prRepoLoad()
	if repo, ok := cfg.RepoByName(name); ok && repo.Source == prconfig.SourcePrr {
		return prRepoErrorf("%s comes from %s: edit that file", name, prconfig.DefaultPath())
	}
	if prRepoName(name) {
		err = prconfig.RemoveRepo(name)
	} else {
		err = prconfig.ErrNotFound
	}
	switch {
	case errors.Is(err, prconfig.ErrNotFound) && loadErr != nil:
		return prRepoErrorf("%v", loadErr)
	case errors.Is(err, prconfig.ErrNotFound):
		return prRepoErrorf("%s is not in %s", name, prconfig.ReposPath())
	case err != nil:
		return prRepoErrorf("%v", err)
	}
	_, err = fmt.Fprintf(out, "removed %s\n", prRepoText(name))
	return err
}
