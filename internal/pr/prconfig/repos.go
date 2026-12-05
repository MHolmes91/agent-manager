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
	"unicode/utf8"

	"github.com/BurntSushi/toml"

	"github.com/YoanWai/agent-manager/internal/atomicfile"
	"github.com/YoanWai/agent-manager/internal/config"
)

var (
	ErrDuplicate = errors.New("prconfig: repo already configured")
	ErrNotFound  = errors.New("prconfig: repo not configured")
)

const (
	reposLabel = "repos.toml"
	maxNameLen = 140
	maxPathLen = 4096
)

var repoNameRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// ReposPath is the file the CLI writes. It follows the environment on every call.
func ReposPath() string {
	dir, err := config.Dir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "pr", reposLabel)
}

// CheckRepoName returns nil when name is a usable owner/name: the same rule
// AppendRepo applies, so a caller can refuse a name before any other work.
func CheckRepoName(name string) error {
	if len(name) > maxNameLen {
		return errors.New("repo name: too long")
	}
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
	data, err := readRegularFile(file, reposLabel)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, oursError(err)
	}
	_, repos, err := parseOurs(data)
	if err != nil {
		return nil, err
	}
	var out []Repo
	for _, name := range sortedKeys(repos) {
		if err := CheckRepoName(name); err != nil {
			return nil, oursError(err)
		}
		fr, err := decodeRepo(name, repos[name].(map[string]any))
		if err != nil {
			return nil, oursError(err)
		}
		r, err := buildRepo(reposLabel, name, fr, SourceOurs)
		if err != nil {
			return nil, oursError(err)
		}
		out = append(out, r)
	}
	return out, nil
}

// parseOurs is the one schema rule for our file, shared by the loader and the
// editors: only the exact key "repos" holds repos, and names are unique
// ignoring case, so no entry is ever picked by map order.
func parseOurs(data []byte) (doc, repos map[string]any, err error) {
	doc = map[string]any{}
	if err := toml.Unmarshal(data, &doc); err != nil {
		return nil, nil, oursError(err)
	}
	for _, k := range sortedKeys(doc) {
		if k != "repos" && strings.EqualFold(k, "repos") {
			return nil, nil, oursError(fmt.Errorf("table %q must be spelled repos", k))
		}
	}
	repos = map[string]any{}
	raw, ok := doc["repos"]
	if !ok {
		return doc, repos, nil
	}
	repos, ok = raw.(map[string]any)
	if !ok {
		return nil, nil, oursError(errors.New("repos must be a table"))
	}
	byFold := map[string]string{}
	for _, name := range sortedKeys(repos) {
		if _, ok := repos[name].(map[string]any); !ok {
			return nil, nil, oursError(fmt.Errorf("repo %q must be a table", name))
		}
		lower := strings.ToLower(name)
		if first, dup := byFold[lower]; dup {
			return nil, nil, oursError(fmt.Errorf("repos %q and %q are the same repo", first, name))
		}
		byFold[lower] = name
	}
	return doc, repos, nil
}

func decodeRepo(name string, m map[string]any) (fileRepo, error) {
	var r fileRepo
	str := func(key string, dst *string) error {
		v, ok := m[key]
		if !ok {
			return nil
		}
		s, ok := v.(string)
		if !ok {
			return fmt.Errorf("repo %q: %s must be a string", name, key)
		}
		*dst = s
		return nil
	}
	for key, dst := range map[string]*string{"path": &r.Path, "group": &r.Group, "merge_method": &r.MergeMethod, "merge_mode": &r.MergeMode} {
		if err := str(key, dst); err != nil {
			return r, err
		}
	}
	if v, ok := m["show_all"]; ok {
		b, ok := v.(bool)
		if !ok {
			return r, fmt.Errorf("repo %q: show_all must be true or false", name)
		}
		r.ShowAll = b
	}
	if v, ok := m["prompts"]; ok {
		pm, ok := v.(map[string]any)
		if !ok {
			return r, fmt.Errorf("repo %q: prompts must be a table", name)
		}
		r.Prompts = map[string]string{}
		for k, pv := range pm {
			s, ok := pv.(string)
			if !ok {
				return r, fmt.Errorf("repo %q: prompt %q must be a string", name, k)
			}
			r.Prompts[k] = s
		}
	}
	return r, nil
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

func appendRepoTo(file, name, path string) (string, error) {
	if err := CheckRepoName(name); err != nil {
		return "", err
	}
	stored, err := CanonicalRepoPath(path)
	if err != nil {
		return "", err
	}
	if err := refuseWrite(file); err != nil {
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

func removeRepoFrom(file, name string) error {
	if err := refuseWrite(file); err != nil {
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

// CanonicalRepoPath returns exactly the directory AppendRepo stores for path:
// "" for an empty path (a repo with no clone), otherwise the absolute, cleaned,
// existing directory. The text is checked for controls, UTF-8 and length raw,
// then expanded and still uncleaned, so ".." cannot cancel a bad component.
func CanonicalRepoPath(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	if err := checkPathText(path, path); err != nil {
		return "", err
	}
	expanded, joined := path, path
	if tilde(path) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("expand %q: %w", path, err)
		}
		expanded, joined = expandTilde(home, path)
	}
	if err := checkPathText(path, expanded); err != nil {
		return "", err
	}
	if !filepath.IsAbs(joined) {
		return "", fmt.Errorf("path %q: must be absolute", path)
	}
	cleaned := filepath.Clean(joined)
	if fi, err := os.Stat(cleaned); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("path %q: not an existing directory", path)
	}
	return cleaned, nil
}

// expandTilde is a tilde path under home as raw text, which is validated
// before any cleaning so ".." cannot cancel a bad component, and as the
// native join that is used from there on. On Windows a root-relative home
// of \ makes the concatenation of ~\server\share the absolute UNC path
// \\server\share, while the join is the relative \server\share.
func expandTilde(home, path string) (raw, joined string) {
	return home + path[1:], filepath.Join(home, path[1:])
}

func checkPathText(path, text string) error {
	if len(text) > maxPathLen {
		return errors.New("path: too long")
	}
	if !utf8.ValidString(text) || strings.IndexFunc(text, unicode.IsControl) >= 0 {
		return fmt.Errorf("path %q: control characters and invalid UTF-8 are not allowed", path)
	}
	return nil
}

// refuseWrite keeps the writers on a plain file in a plain directory and off
// prr's file. prr is compared by file identity only: spelling and link
// resolution rules differ per platform. A prr path aliased to a managed file
// that does not exist yet is not caught, and the add creates that file.
func refuseWrite(file string) error {
	if file == "" {
		return oursError(errors.New("the config directory cannot be resolved"))
	}
	const linkLike = fs.ModeSymlink | fs.ModeIrregular
	switch fi, err := os.Lstat(file); {
	case err == nil && (fi.Mode()&linkLike != 0 || !fi.Mode().IsRegular()):
		return oursError(errors.New("is not a regular file"))
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return oursError(err)
	}
	if fi, err := os.Lstat(filepath.Dir(file)); err == nil && (fi.Mode()&linkLike != 0 || !fi.IsDir()) {
		return oursError(errors.New("directory is not a plain directory"))
	}
	fb, err := openInfo(DefaultPath())
	if err != nil {
		return identityError(err)
	}
	if fb == nil {
		return nil
	}
	fa, err := openInfo(file)
	if err != nil {
		return identityError(err)
	}
	if fa != nil && os.SameFile(fa, fb) {
		return errors.New("refusing to write prr's config file")
	}
	return nil
}

// openInfo stats through an open handle: on Windows os.SameFile reopens a
// FileInfo from os.Stat by its original path, which fails past MAX_PATH.
// A missing file is (nil, nil), and so is one that is not regular: opening a
// named pipe blocks, and it cannot be the managed regular file. Any other
// error must not read as "different".
func openInfo(path string) (fs.FileInfo, error) {
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, nil
	}
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Stat()
}

func identityError(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		err = pe.Err
	}
	return oursError(fmt.Errorf("cannot check prr's config file: %w", err))
}

// readDoc keeps every value of the file, so a rewrite loses comments, key
// order and formatting but no data.
func readDoc(file string) (doc, repos map[string]any, err error) {
	data, err := readRegularFile(file, reposLabel)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]any{}, map[string]any{}, nil
	}
	if err != nil {
		return nil, nil, oursError(err)
	}
	return parseOurs(data)
}

func findKey(repos map[string]any, name string) (string, bool) {
	for _, k := range sortedKeys(repos) {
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

// AppendRepo adds name to ReposPath. Two writers at once can lose an update:
// the file is read, changed and replaced whole.
func AppendRepo(name, path string) (string, error) { return appendRepoTo(ReposPath(), name, path) }

// RemoveRepo drops name from ReposPath.
func RemoveRepo(name string) error { return removeRepoFrom(ReposPath(), name) }
