package prconfig

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/BurntSushi/toml"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
)

var ErrNoRepos = errors.New("prconfig: no [repos.\"owner/name\"] tables configured")

type Repo struct {
	Name    string
	Path    string
	ShowAll bool
}

type Config struct {
	Login          string
	Teams, Bots    []string
	Repos          []Repo
	RefreshMinutes int
}

type fileRepo struct {
	Path    string `toml:"path"`
	ShowAll bool   `toml:"show_all"`
}

type file struct {
	Login          string              `toml:"login"`
	Teams          []string            `toml:"teams"`
	Bots           []string            `toml:"bots"`
	RefreshMinutes int                 `toml:"refresh_minutes"`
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
	}
	for name, r := range f.Repos {
		if r.Path == "" {
			return Config{}, fmt.Errorf("repo %q: path is required", name)
		}
		c.Repos = append(c.Repos, Repo{Name: name, Path: r.Path, ShowAll: r.ShowAll})
	}
	sort.Slice(c.Repos, func(i, j int) bool { return c.Repos[i].Name < c.Repos[j].Name })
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
