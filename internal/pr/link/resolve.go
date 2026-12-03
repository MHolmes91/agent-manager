package link

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/list"
)

// Session is what resolution needs of a session. Running is false for a
// session whose agent is not alive.
type Session struct {
	ID, Name, Status string
	Archived         bool
	Running          bool
	ParentID         string
}

// Source says which rule linked a PR.
type Source int

const (
	SourceNone Source = iota
	SourceExplicit
	SourceName
	SourceHead
)

type Resolution struct {
	SessionID string
	State     list.SessionState
	Source    Source
	// Name and Running are the linked session's own, which the plan for a send needs to word itself:
	// an archived session may still be running.
	Name    string
	Running bool
}

func resolved(s Session, src Source) Resolution {
	return Resolution{SessionID: s.ID, State: StateOf(s), Source: src, Name: s.Name, Running: s.Running}
}

// Adoption is a name match the caller persists as an explicit link.
type Adoption struct{ Key, SessionID string }

type Adoptions []Adoption

// Drops are the ids of linked sessions that no longer exist, sorted.
type Drops []string

func key(pr domain.PR) string { return pr.Repo + "#" + strconv.Itoa(pr.Number) }

// Tag is the name a session started for the PR carries.
func Tag(pr domain.PR) string {
	name := pr.Repo
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	return "pr-" + name + "-" + strconv.Itoa(pr.Number)
}

// StateOf follows prr's table: archived, then a dead agent, then the status.
func StateOf(s Session) list.SessionState {
	switch {
	case s.Archived:
		return list.SessionArchived
	case !s.Running:
		return list.SessionDead
	}
	switch s.Status {
	case "working", "starting":
		return list.SessionWorking
	case "waiting", "errored":
		return list.SessionWaiting
	case "idle", "finished":
		return list.SessionIdle
	}
	return list.SessionLive
}

// Resolve links each PR to a session: by explicit link, else by the session
// named Tag, else by a checked-out head. An empty link is a tombstone that
// blocks the other two. Only name matches are returned as Adoptions: a head
// match is read-only, so it moves when the checkout does.
func Resolve(prs []domain.PR, links map[string]string, sessions []Session, heads []Head) (map[string]Resolution, Adoptions, Drops) {
	byID := make(map[string]Session, len(sessions))
	byName := make(map[string][]Session)
	for _, s := range sessions {
		byID[s.ID] = s
		byName[s.Name] = append(byName[s.Name], s)
	}

	linked := map[string]bool{}
	live := make(map[string]string, len(links))
	var drops Drops
	for k, id := range links {
		switch _, ok := byID[id]; {
		case id == "":
			live[k] = ""
		case ok:
			live[k] = id
			linked[id] = true
		case !slices.Contains(drops, id):
			drops = append(drops, id)
		}
	}
	slices.Sort(drops)

	tagged := map[string]map[string]bool{}
	for _, pr := range prs {
		tag := Tag(pr)
		if tagged[tag] == nil {
			tagged[tag] = map[string]bool{}
		}
		tagged[tag][key(pr)] = true
	}

	res := make(map[string]Resolution, len(prs))
	var adoptions Adoptions
	for _, pr := range prs {
		k := key(pr)
		if _, done := res[k]; done {
			continue
		}
		if id, ok := live[k]; ok {
			if id == "" {
				res[k] = Resolution{}
				continue
			}
			res[k] = resolved(byID[id], SourceExplicit)
			continue
		}
		if s, ok := adopt(pr, byName, linked, tagged); ok {
			linked[s.ID] = true
			adoptions = append(adoptions, Adoption{Key: k, SessionID: s.ID})
			res[k] = resolved(s, SourceName)
			continue
		}
		if s, ok := matchHead(pr, heads, byID); ok {
			res[k] = resolved(s, SourceHead)
			continue
		}
		res[k] = Resolution{}
	}
	return res, adoptions, drops
}

func adopt(pr domain.PR, byName map[string][]Session, linked map[string]bool, tagged map[string]map[string]bool) (Session, bool) {
	tag := Tag(pr)
	if len(tagged[tag]) != 1 {
		return Session{}, false
	}
	var pick Session
	found := false
	for _, s := range byName[tag] {
		if linked[s.ID] {
			continue
		}
		if !found || better(s, pick) {
			pick, found = s, true
		}
	}
	return pick, found
}

func better(a, b Session) bool {
	if a.Archived != b.Archived {
		return !a.Archived
	}
	return cmp.Less(a.ID, b.ID)
}

// matchHead offers only sessions that are listed and not archived, and tries
// a parentless one first: a terminal shares its agent's checkout.
func matchHead(pr domain.PR, heads []Head, byID map[string]Session) (Session, bool) {
	var parents, children []Head
	for _, h := range heads {
		s, ok := byID[h.SessionID]
		switch {
		case !ok || s.Archived:
		case s.ParentID == "":
			parents = append(parents, h)
		default:
			children = append(children, h)
		}
	}
	id, ok := Match(append(parents, children...), pr)
	if !ok {
		return Session{}, false
	}
	return byID[id], true
}

// ShortRefs names PR keys as seen from repo: #n in repo itself, <name>#n without the owner in
// another, joined by commas; repo's own PRs come first, then by repo and number.
func ShortRefs(keys []string, repo string) string {
	type ref struct {
		repo string
		n    int
		key  string
	}
	refs := make([]ref, 0, len(keys))
	for _, k := range keys {
		r := ref{key: k}
		if i := strings.LastIndex(k, "#"); i >= 0 {
			r.repo = k[:i]
			r.n, _ = strconv.Atoi(k[i+1:])
		}
		refs = append(refs, r)
	}
	slices.SortFunc(refs, func(a, b ref) int {
		if (a.repo == repo) != (b.repo == repo) {
			if a.repo == repo {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(a.repo, b.repo), cmp.Compare(a.n, b.n), cmp.Compare(a.key, b.key))
	})
	out := make([]string, 0, len(refs))
	for _, r := range refs {
		switch {
		case r.repo == "":
			out = append(out, r.key)
		case r.repo == repo:
			out = append(out, "#"+strconv.Itoa(r.n))
		default:
			name := r.repo
			if i := strings.LastIndex(name, "/"); i >= 0 {
				name = name[i+1:]
			}
			out = append(out, name+"#"+strconv.Itoa(r.n))
		}
	}
	return strings.Join(out, ", ")
}
