package prconfig

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
)

var ErrNoRepos = errors.New("prconfig: no [repos.\"owner/name\"] tables configured")

var promptKeys = map[string]bool{
	"own_response": true, "others_new": true, "others_response": true, "own_approved": true,
	"own_waiting": true, "others_approved": true, "others_waiting": true, "handled": true,
	"request_changes": true,
}

type Repo struct {
	Name, Path, Group, MergeMethod, MergeMode string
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

func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read %s: %w", path, err)
	}
	var f file
	if err := toml.Unmarshal(data, &f); err != nil {
		return Config{}, fmt.Errorf("parse %s: %w", path, err)
	}
	if len(f.Repos) == 0 {
		return Config{}, ErrNoRepos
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
	for _, name := range slices.Sorted(maps.Keys(f.Repos)) {
		r := f.Repos[name]
		r.MergeMode = normMergeMode(r.MergeMode)
		if r.Path == "" {
			return Config{}, fmt.Errorf("repo %q: path is required", name)
		}
		if err := checkMergeMode(path, fmt.Sprintf("repo %q merge_mode", name), r.MergeMode); err != nil {
			return Config{}, err
		}
		switch r.MergeMethod {
		case "", "merge", "squash", "rebase":
		default:
			return Config{}, fmt.Errorf("%s: repo %q merge_method %q must be merge, squash or rebase", path, name, r.MergeMethod)
		}
		if err := checkPromptKeys(path, fmt.Sprintf("[repos.%q.prompts]", name), r.Prompts); err != nil {
			return Config{}, err
		}
		expanded, err := expandHome(r.Path)
		if err != nil {
			return Config{}, fmt.Errorf("repo %q: %w", name, err)
		}
		c.Repos = append(c.Repos, Repo{
			Name: name, Path: expanded, Group: r.Group, MergeMethod: r.MergeMethod,
			MergeMode: r.MergeMode, ShowAll: r.ShowAll, Prompts: nonEmpty(r.Prompts),
		})
	}
	return c, nil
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

func expandHome(p string) (string, error) {
	if p != "~" && !strings.HasPrefix(p, "~/") {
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
