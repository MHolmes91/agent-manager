package prconfig

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/BurntSushi/toml"

	"github.com/YoanWai/agent-manager/internal/atomicfile"
	"github.com/YoanWai/agent-manager/internal/config"
)

var (
	ErrDuplicate = errors.New("prconfig: repo already configured")
	ErrNotFound  = errors.New("prconfig: repo not configured")
)

const reposLabel = "repos.toml"

var repoNameRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// ReposPath is the file the CLI writes. It follows the environment on every call.
func ReposPath() string {
	dir, err := config.Dir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "pr", reposLabel)
}

func validName(name string) error {
	owner, repo, _ := strings.Cut(name, "/")
	switch {
	case !repoNameRE.MatchString(name):
		return fmt.Errorf("repo %q: must be owner/name using letters, digits, '_', '.' and '-'", name)
	case len(owner) > 39 || len(repo) > 100:
		return fmt.Errorf("repo %q: too long", name)
	}
	for _, seg := range []string{owner, repo} {
		if seg == "." || seg == ".." || strings.HasPrefix(seg, "-") {
			return fmt.Errorf("repo %q: invalid owner or name", name)
		}
	}
	return nil
}

// loadOurs reads ReposPath. Its errors name the file by label only, never by
// path, and never carry control characters from the file's text.
func loadOurs() ([]Repo, error) {
	file := ReposPath()
	if file == "" {
		return nil, nil
	}
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, oursError(err)
	}
	var f reposFile
	if err := toml.Unmarshal(data, &f); err != nil {
		return nil, oursError(err)
	}
	var out []Repo
	for _, name := range sortedKeys(f.Repos) {
		if err := validName(name); err != nil {
			return nil, oursError(err)
		}
		r, err := buildRepo(reposLabel, name, f.Repos[name], SourceOurs)
		if err != nil {
			return nil, oursError(err)
		}
		out = append(out, r)
	}
	return out, nil
}

type reposFile struct {
	Repos map[string]fileRepo `toml:"repos"`
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func oursError(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		err = fmt.Errorf("%s: %w", pe.Op, pe.Err)
	}
	msg := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '?'
		}
		return r
	}, err.Error())
	if !strings.HasPrefix(msg, reposLabel+": ") {
		msg = reposLabel + ": " + msg
	}
	return errors.New(msg)
}

// AppendRepo adds name to file, which must be ours (ReposPath). Two writers at
// once can lose an update: the file is read, changed and replaced whole.
func AppendRepo(file, name, path string) (string, error) {
	if err := validName(name); err != nil {
		return "", err
	}
	stored, err := checkRepoDir(path)
	if err != nil {
		return "", err
	}
	if err := refusePrr(file); err != nil {
		return "", err
	}
	doc, repos, err := readDoc(file)
	if err != nil {
		return "", err
	}
	if _, ok := findKey(repos, name); ok {
		return "", fmt.Errorf("repo %q: %w", name, ErrDuplicate)
	}
	entry := map[string]any{}
	if stored != "" {
		entry["path"] = stored
	}
	repos[name] = entry
	doc["repos"] = repos
	if err := writeDoc(file, doc); err != nil {
		return "", err
	}
	return name, nil
}

// RemoveRepo drops name from file, which must be ours.
func RemoveRepo(file, name string) error {
	if err := refusePrr(file); err != nil {
		return err
	}
	doc, repos, err := readDoc(file)
	if err != nil {
		return err
	}
	key, ok := findKey(repos, name)
	if !ok {
		return fmt.Errorf("repo %q: %w", name, ErrNotFound)
	}
	delete(repos, key)
	if len(repos) == 0 {
		delete(doc, "repos")
	} else {
		doc["repos"] = repos
	}
	return writeDoc(file, doc)
}

func checkRepoDir(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	if strings.IndexFunc(path, unicode.IsControl) >= 0 {
		return "", fmt.Errorf("path %q: control characters are not allowed", path)
	}
	expanded, err := expandHome(path)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(expanded) {
		return "", fmt.Errorf("path %q: must be absolute", path)
	}
	fi, err := os.Stat(expanded)
	if err != nil || !fi.IsDir() {
		return "", fmt.Errorf("path %q: not an existing directory", path)
	}
	return filepath.Clean(expanded), nil
}

// refusePrr is defense in depth: no caller reaches prr's file through these
// functions, even by symlink or by a different spelling of its path.
func refusePrr(file string) error {
	if file == "" {
		return errors.New("no repos file")
	}
	prr := DefaultPath()
	same := false
	a, errA := filepath.Abs(file)
	b, errB := filepath.Abs(prr)
	if errA == nil && errB == nil && strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) {
		same = true
	}
	if !same {
		fa, errA := os.Stat(file)
		fb, errB := os.Stat(prr)
		same = errA == nil && errB == nil && os.SameFile(fa, fb)
	}
	if same {
		return errors.New("refusing to write prr's config file")
	}
	return nil
}

// readDoc keeps every key of the file, so a rewrite loses only comments.
func readDoc(file string) (doc, repos map[string]any, err error) {
	doc, repos = map[string]any{}, map[string]any{}
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return doc, repos, nil
	}
	if err != nil {
		return nil, nil, oursError(err)
	}
	if err := toml.Unmarshal(data, &doc); err != nil {
		return nil, nil, oursError(err)
	}
	if raw, ok := doc["repos"]; ok {
		repos, ok = raw.(map[string]any)
		if !ok {
			return nil, nil, oursError(errors.New("repos must be a table"))
		}
	}
	return doc, repos, nil
}

func findKey(repos map[string]any, name string) (string, bool) {
	for k := range repos {
		if strings.EqualFold(k, name) {
			return k, true
		}
	}
	return "", false
}

func writeDoc(file string, doc map[string]any) error {
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(doc); err != nil {
		return oursError(err)
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return oursError(err)
	}
	if err := atomicfile.WriteFile(file, buf.Bytes(), 0o600); err != nil {
		return oursError(err)
	}
	return nil
}
