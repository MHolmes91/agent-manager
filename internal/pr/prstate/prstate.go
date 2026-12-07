// Package prstate keeps the PR view's links, handled marks and hidden PRs in three small JSON files.
package prstate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/YoanWai/agent-manager/internal/atomicfile"
	"github.com/YoanWai/agent-manager/internal/pr/classify"
)

const (
	linksFile   = "links.json"
	handledFile = "handled.json"
	hiddenFile  = "hidden.json"
)

// Store is safe for concurrent use. Every method is synchronous and the mutators write a file, so
// callers must not call it from the Bubble Tea Update path; run it in a tea.Cmd. Keys are
// "owner/repo#N". The accessors return copies of the in-memory state and do no file I/O.
type Store struct {
	dir string

	mu      sync.Mutex
	links   map[string]string
	handled map[string]classify.Mark
	hidden  map[string]bool
}

// Open reads the three files under dir, creating dir with mode 0700 when missing. A missing file is
// empty. A file that does not parse is renamed to <name>.bad, replacing an older one, and starts
// empty; Open then returns the Store together with an error naming each such file. A file that
// cannot be read at all returns no Store, since a write would replace what it holds.
func Open(dir string) (*Store, error) {
	if dir == "" {
		return nil, errors.New("pr state: no directory")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("pr state: %w", err)
	}
	var links map[string]string
	var handled map[string]handledEntry
	var hidden []string
	var errs []error
	for _, err := range []error{
		readInto(filepath.Join(dir, linksFile), &links),
		readInto(filepath.Join(dir, handledFile), &handled),
		readInto(filepath.Join(dir, hiddenFile), &hidden),
	} {
		var unread *readError
		if errors.As(err, &unread) {
			return nil, err
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	s := &Store{dir: dir, links: links, handled: make(map[string]classify.Mark, len(handled)), hidden: make(map[string]bool, len(hidden))}
	for k, e := range handled {
		s.handled[k] = classify.Mark(e)
	}
	for _, k := range hidden {
		s.hidden[k] = true
	}
	if s.links == nil {
		s.links = map[string]string{}
	}
	return s, errors.Join(errs...)
}

// readError is a file that exists but cannot be read.
type readError struct{ err error }

func (e *readError) Error() string { return "pr state: " + e.err.Error() }
func (e *readError) Unwrap() error { return e.err }

// readInto decodes into a fresh value and keeps it only when the whole file
// parses, so a rejected file leaves nothing behind. A file that is not a
// regular file is unreadable without being opened: a pipe with no writer
// would block the open for good.
func readInto[T any](path string, into *T) error {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return &readError{err: err}
	}
	if !info.Mode().IsRegular() {
		return &readError{err: fmt.Errorf("%s is not a regular file", path)}
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return &readError{err: err}
	}
	var v T
	err = json.Unmarshal(raw, &v)
	if err == nil {
		*into = v
		return nil
	}
	if mv := os.Rename(path, path+".bad"); mv != nil {
		return fmt.Errorf("%s does not parse (%v) and could not be moved aside: %w", path, err, mv)
	}
	return fmt.Errorf("%s does not parse (%v); moved to %s.bad and started empty", path, err, filepath.Base(path))
}

// Links maps a PR key to its session id; an empty id is a tombstone left by an explicit unlink.
func (s *Store) Links() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.links)
}

// SetLink links the PR to the session. An empty sessionID writes a tombstone.
func (s *Store) SetLink(key, sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := maps.Clone(s.links)
	next[key] = sessionID
	return s.saveLinks(next)
}

// DropSessions removes every link to the given sessions and keeps the tombstones.
func (s *Store) DropSessions(ids ...string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := maps.Clone(s.links)
	for k, id := range s.links {
		if id != "" && slices.Contains(ids, id) {
			delete(next, k)
		}
	}
	if len(next) == len(s.links) {
		return nil
	}
	return s.saveLinks(next)
}

func (s *Store) saveLinks(next map[string]string) error {
	if err := s.write(linksFile, next); err != nil {
		return err
	}
	s.links = next
	return nil
}

// handledEntry is a mark in handled.json. A plain time string, the form before heads were
// recorded, reads as a mark with no head.
type handledEntry struct {
	At   time.Time `json:"at"`
	Head string    `json:"head,omitempty"`
}

func (e *handledEntry) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		*e = handledEntry{}
		return json.Unmarshal(b, &e.At)
	}
	type plain handledEntry
	return json.Unmarshal(b, (*plain)(e))
}

// Handled maps PR keys to their marks.
func (s *Store) Handled() map[string]classify.Mark {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.handled)
}

// SetHandled saves the PR's mark, or deletes it when on is false.
func (s *Store) SetHandled(key string, m classify.Mark, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := maps.Clone(s.handled)
	if on {
		next[key] = m
	} else {
		delete(next, key)
	}
	out := make(map[string]handledEntry, len(next))
	for k, m := range next {
		out[k] = handledEntry(m)
	}
	if err := s.write(handledFile, out); err != nil {
		return err
	}
	s.handled = next
	return nil
}

// Hidden is the set of hidden PR keys.
func (s *Store) Hidden() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.hidden)
}

// SetHidden hides or unhides the PR.
func (s *Store) SetHidden(key string, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := maps.Clone(s.hidden)
	if on {
		next[key] = true
	} else {
		delete(next, key)
	}
	keys := slices.Sorted(maps.Keys(next))
	if keys == nil {
		keys = []string{}
	}
	if err := s.write(hiddenFile, keys); err != nil {
		return err
	}
	s.hidden = next
	return nil
}

func (s *Store) write(name string, v any) error {
	if err := atomicfile.WriteJSON(filepath.Join(s.dir, name), v, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	return nil
}
