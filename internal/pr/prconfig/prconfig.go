package prconfig

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
)

const (
	SourcePrr  = "prr"
	SourceOurs = "agent-manager"
)

var ErrNoRepos = errors.New("prconfig: no [repos.\"owner/name\"] tables configured")

var promptKeys = map[string]bool{
	"own_response": true, "others_new": true, "others_response": true, "own_approved": true,
	"own_waiting": true, "others_approved": true, "others_waiting": true, "handled": true,
	"request_changes": true,
}

type Repo struct {
	Name, Path, Group, MergeMethod, MergeMode string
	Source                                    string
	ShowAll                                   bool
	Prompts                                   map[string]string
}

type Config struct {
	Login          string
	Teams, Bots    []string
	Repos          []Repo
	RefreshMinutes int
	ReadOnly       bool
	MergeMode      string
	Prompts        map[string]string
}

type fileRepo struct {
	Path        string            `toml:"path"`
	ShowAll     bool              `toml:"show_all"`
	Group       string            `toml:"group"`
	MergeMethod string            `toml:"merge_method"`
	MergeMode   string            `toml:"merge_mode"`
	Prompts     map[string]string `toml:"prompts"`
}

type file struct {
	Login          string              `toml:"login"`
	Teams          []string            `toml:"teams"`
	Bots           []string            `toml:"bots"`
	RefreshMinutes int                 `toml:"refresh_minutes"`
	ReadOnly       bool                `toml:"read_only"`
	MergeMode      string              `toml:"merge_mode"`
	Prompts        map[string]string   `toml:"prompts"`
	Repos          map[string]fileRepo `toml:"repos"`
}

func DefaultPath() string {
	if p := os.Getenv("PRR_CONFIG"); p != "" {
		return p
	}
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "prr", "config.toml")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	return filepath.Join(home, ".config", "prr", "config.toml")
}

var errNotRegular = errors.New("not a regular file")

// readRegularFile never opens what is not a regular file: a named pipe
// without a writer blocks the open forever. A missing file keeps its
// fs.ErrNotExist error.
func readRegularFile(path, label string) ([]byte, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: %w", label, errNotRegular)
	}
	return os.ReadFile(path)
}

func Load(path string) (Config, error) {
	var f file
	data, readErr := readRegularFile(path, "prr config")
	missing := errors.Is(readErr, fs.ErrNotExist)
	switch {
	case missing:
	case errors.Is(readErr, errNotRegular):
		return Config{}, readErr
	case readErr != nil:
		return Config{}, fmt.Errorf("read %s: %w", path, readErr)
	default:
		if err := toml.Unmarshal(data, &f); err != nil {
			return Config{}, fmt.Errorf("parse %s: %w", path, err)
		}
	}
	ours, err := loadOurs()
	if err != nil {
		return Config{}, err
	}
	c := Config{
		Login:          f.Login,
		Teams:          f.Teams,
		Bots:           f.Bots,
		RefreshMinutes: max(1, f.RefreshMinutes),
		ReadOnly:       f.ReadOnly || os.Getenv("PRR_READ_ONLY") == "1",
		MergeMode:      normMergeMode(f.MergeMode),
		Prompts:        nonEmpty(f.Prompts),
	}
	if err := checkMergeMode(path, "merge_mode", c.MergeMode); err != nil {
		return Config{}, err
	}
	if err := checkPromptKeys(path, "[prompts]", f.Prompts); err != nil {
		return Config{}, err
	}
	if len(f.Repos) == 0 && len(ours) == 0 {
		if missing {
			return Config{}, fmt.Errorf("read %s: %w", path, readErr)
		}
		return Config{}, ErrNoRepos
	}
	seen := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(f.Repos)) {
		r, err := buildRepo(path, name, f.Repos[name], SourcePrr)
		if err != nil {
			return Config{}, err
		}
		seen[strings.ToLower(name)] = true
		c.Repos = append(c.Repos, r)
	}
	for _, r := range ours {
		if !seen[strings.ToLower(r.Name)] {
			seen[strings.ToLower(r.Name)] = true
			c.Repos = append(c.Repos, r)
		}
	}
	sort.SliceStable(c.Repos, func(i, j int) bool { return c.Repos[i].Name < c.Repos[j].Name })
	return c, nil
}

// buildRepo checks one repos table; where names the file in an error.
func buildRepo(where, name string, r fileRepo, source string) (Repo, error) {
	r.MergeMode = normMergeMode(r.MergeMode)
	if err := checkMergeMode(where, fmt.Sprintf("repo %q merge_mode", name), r.MergeMode); err != nil {
		return Repo{}, err
	}
	switch r.MergeMethod {
	case "", "merge", "squash", "rebase":
	default:
		return Repo{}, fmt.Errorf("%s: repo %q merge_method %q must be merge, squash or rebase", where, name, r.MergeMethod)
	}
	if err := checkPromptKeys(where, fmt.Sprintf("[repos.%q.prompts]", name), r.Prompts); err != nil {
		return Repo{}, err
	}
	expanded, err := expandHome(r.Path)
	if err != nil {
		return Repo{}, fmt.Errorf("repo %q: %w", name, err)
	}
	return Repo{
		Name: name, Path: expanded, Group: r.Group, MergeMethod: r.MergeMethod,
		MergeMode: r.MergeMode, ShowAll: r.ShowAll, Prompts: nonEmpty(r.Prompts), Source: source,
	}, nil
}

func (c Config) Rules() classify.Rules {
	showAll := map[string]bool{}
	for _, r := range c.Repos {
		if r.ShowAll {
			showAll[r.Name] = true
		}
	}
	return classify.Rules{Login: c.Login, Teams: c.Teams, Bots: c.Bots, ShowAll: showAll}
}

func nonEmpty(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	return m
}

func tilde(p string) bool {
	return p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, "~"+string(filepath.Separator))
}

func expandHome(p string) (string, error) {
	if !tilde(p) {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("expand %q: %w", p, err)
	}
	return filepath.Join(home, p[1:]), nil
}

// normMergeMode reads merge_mode as prr does, without case or spaces.
func normMergeMode(v string) string { return strings.ToLower(strings.TrimSpace(v)) }

func checkMergeMode(path, key, v string) error {
	if v == "" || v == "default" || v == "auto" {
		return nil
	}
	return fmt.Errorf("%s: %s %q must be default or auto", path, key, v)
}

func checkPromptKeys(path, where string, m map[string]string) error {
	keys := make([]string, 0, len(m))
	for k := range m {
		if !promptKeys[k] {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	sort.Strings(keys)
	return fmt.Errorf("%s: %s: unknown prompt key %q", path, where, keys[0])
}

func (c Config) RepoByName(name string) (Repo, bool) {
	for _, r := range c.Repos {
		if strings.EqualFold(r.Name, name) {
			return r, true
		}
	}
	return Repo{}, false
}

func (c Config) RepoGroup(name string) string {
	if r, ok := c.RepoByName(name); ok && r.Group != "" {
		return r.Group
	}
	short := name
	if i := strings.LastIndex(name, "/"); i >= 0 {
		short = name[i+1:]
	}
	return short + "/Reviews"
}

func (c Config) EffectiveMergeMode(repo string) string {
	if r, ok := c.RepoByName(repo); ok && r.MergeMode != "" {
		return r.MergeMode
	}
	if c.MergeMode != "" {
		return c.MergeMode
	}
	return "default"
}
