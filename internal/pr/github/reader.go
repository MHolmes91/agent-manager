package github

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/exec"
)

//go:embed query.graphql
var searchBody string

//go:embed pr.graphql
var prFragment string

//go:embed nodes.graphql
var nodesBody string

//go:embed list.graphql
var listQuery string

//go:embed page.graphql
var pageQuery string

var (
	searchQuery = searchBody + "\n" + prFragment
	nodesQuery  = nodesBody + "\n" + prFragment
)

const (
	maxConnectionPages = 5
	maxSearchPages     = 20
	maxListPages       = 10
	nodesBatch         = 25
	spendWindow        = time.Hour
	// warnRereadEvery bounds the re-reads of a PR whose warning lasts: once every this many updates.
	warnRereadEvery = 5
	// unreadableAfter is the consecutive updates a changed PR's read can come back empty before
	// the PR is Unreadable instead of Unread, and asked only once every warnRereadEvery updates.
	unreadableAfter = 3
)

var (
	ErrNotInstalled     = errors.New("gh is not installed")
	ErrNotAuthenticated = errors.New("gh is not authenticated, run `gh auth login`")
	ErrOffline          = errors.New("cannot reach GitHub")
	ErrRateLimited      = errors.New("GitHub rate limit reached")
)

type RepoInfo struct {
	MergeQueue         bool
	DefaultBranch      string
	DefaultMergeMethod string
	Allowed            []string
}

// Ref names one PR for a targeted read: its repo and its GraphQL node id.
type Ref struct {
	Repo string
	ID   string
}

type Result struct {
	PRs      []domain.PR
	Warnings []string
	Repo     RepoInfo
	// Unread are the PRs listed open whose re-read failed; PRs holds their previous read, if any.
	Unread []int
	// Unreadable are the PRs whose re-read failed on unreadableAfter or more updates in a row.
	Unreadable []int
}

type Reader interface {
	Fetch(ctx context.Context, repo string) (Result, error)
	// Update lists the repo's open PRs cheaply and reads in full only those whose signature
	// changed since the reader last read them; it is Fetch until the repo had one clean Fetch.
	// A changed PR whose read returns nothing keeps its previous read and is listed in Unread, or
	// in Unreadable from its unreadableAfter-th such update on.
	Update(ctx context.Context, repo string) (Result, error)
	// FetchPRs reads these PRs in full by node id (1 point each), closed and merged ones
	// included, so the caller can drop them.
	FetchPRs(ctx context.Context, refs []Ref) ([]domain.PR, []string, error)
	Spent(window time.Duration) int
	// OpenInBrowser opens the PR's page with gh pr view --web.
	OpenInBrowser(ctx context.Context, repo string, n int) error
	// Checks reads the head commit's checks of the PR with this node id: one query, one GraphQL
	// point, at most maxChecks checks with a warning when there are more.
	Checks(ctx context.Context, repo, id string) (CheckSet, error)
}

func NewReader(r exec.Runner) Reader {
	return &reader{run: r, now: time.Now, cache: map[string]entry{}, info: map[string]RepoInfo{}, misses: map[string]miss{}}
}

// miss counts the updates in a row whose read of a PR came back empty, and, once it is
// Unreadable, the updates since it was last asked.
type miss struct {
	repo    string
	count   int
	skipped int
}

type reader struct {
	run exec.Runner
	now func() time.Time

	mu     sync.Mutex
	cache  map[string]entry
	info   map[string]RepoInfo
	misses map[string]miss
	spend  []spent
}

// entry is the last full read of one PR, keyed by node id. commitWarns are the warnings of its
// commits pages alone, kept with the commits that a later read of the same head reuses. skipped
// counts the updates that did not re-read it although it carries warnings.
type entry struct {
	repo        string
	sig         string
	pr          domain.PR
	warns       []string
	commitWarns []string
	skipped     int
}

type spent struct {
	at   time.Time
	cost int
}

func splitRepo(repo string) (owner, name string, err error) {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || owner == "" || name == "" {
		return "", "", fmt.Errorf("repo %q is not owner/name", repo)
	}
	return owner, name, nil
}

// OpenInBrowser checks repo and n before any call, since both land in gh's argv.
func (r *reader) OpenInBrowser(ctx context.Context, repo string, n int) error {
	if !validRepo(repo) || n <= 0 {
		return fmt.Errorf("cannot open %q #%d: not owner/name and a PR number", repo, n)
	}
	_, err := r.run.Run(ctx, "gh", "pr", "view", strconv.Itoa(n), "--repo", repo, "--web")
	return mapError(err)
}

func validRepo(repo string) bool {
	owner, name, ok := strings.Cut(repo, "/")
	part := func(s string) bool {
		if s == "" || s[0] == '-' || s == "." || s == ".." {
			return false
		}
		for _, c := range s {
			if !(c == '-' || c == '_' || c == '.' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
				return false
			}
		}
		return true
	}
	return ok && part(owner) && part(name)
}

func openQuery(repo string) string { return "repo:" + repo + " is:pr is:open sort:updated-desc" }

// open is false for a CLOSED or MERGED PR: the open search can lag behind a close or a merge.
func open(state string) bool { return state == "" || state == "OPEN" }

func (r *reader) Fetch(ctx context.Context, repo string) (Result, error) {
	owner, name, err := splitRepo(repo)
	if err != nil {
		return Result{}, err
	}
	var res Result
	entries := map[string]entry{}
	after := ""
	seen := map[int]bool{}
	for page := 1; ; page++ {
		args := []string{
			"-f", "query=" + searchQuery,
			"-f", "q=" + openQuery(repo),
			"-f", "owner=" + owner,
			"-f", "name=" + name,
			"-F", "repoInfo=" + strconv.FormatBool(page == 1),
		}
		if after != "" {
			args = append(args, "-f", "after="+after)
		}
		data, errs, err := r.graphql(ctx, args...)
		if err != nil {
			return Result{}, err
		}
		byNode, rest := splitErrors(errs, "search", "nodes")
		warns := warnTexts("", rest)
		res.Warnings = append(res.Warnings, warns...)

		var body struct {
			Repository *rawRepo `json:"repository"`
			Search     struct {
				PageInfo pageInfo `json:"pageInfo"`
				Nodes    []rawPR  `json:"nodes"`
			} `json:"search"`
		}
		if err := json.Unmarshal(data, &body); err != nil {
			return Result{}, fmt.Errorf("decode search page %d: %w", page, err)
		}
		if page == 1 && body.Repository != nil {
			res.Repo = repoInfo(*body.Repository)
		}
		for i, raw := range body.Search.Nodes {
			if raw.Number == 0 || seen[raw.Number] {
				res.Warnings = append(res.Warnings, warnTexts(repo+": ", byNode[i])...)
				continue
			}
			seen[raw.Number] = true
			e, err := r.read(ctx, repo, raw, append(slices.Clone(warns), warnTexts(prefix(repo, raw.Number), byNode[i])...))
			if err != nil {
				return Result{}, err
			}
			res.Warnings = append(res.Warnings, e.warns[len(warns):]...)
			if !open(e.pr.State) {
				continue
			}
			entries[raw.ID] = e
			res.PRs = append(res.PRs, e.pr)
		}
		if !body.Search.PageInfo.HasNextPage || body.Search.PageInfo.EndCursor == "" {
			break
		}
		if page >= maxSearchPages {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s: search has more than %d pages, showing the first %d PRs", repo, maxSearchPages, len(res.PRs)))
			break
		}
		after = body.Search.PageInfo.EndCursor
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.replaceLocked(repo, entries)
	r.info[repo] = res.Repo
	for id, m := range r.misses {
		if m.repo == repo {
			delete(r.misses, id)
		}
	}
	return res, nil
}

// read builds one PR and its cache entry; pageWarns, the warnings of the query that returned it,
// come first in the entry's warnings, so a PR read with any warning is read again by Update, once
// every warnRereadEvery updates while the warning lasts.
func (r *reader) read(ctx context.Context, repo string, raw rawPR, pageWarns []string) (entry, error) {
	e := entry{repo: repo, sig: signature(raw), warns: append([]string(nil), pageWarns...)}
	pr, commitWarns, err := r.build(ctx, repo, raw, &e.warns)
	if err != nil {
		return entry{}, err
	}
	e.pr, e.commitWarns = pr, commitWarns
	return e, nil
}

func (r *reader) replaceLocked(repo string, entries map[string]entry) {
	for id, e := range r.cache {
		if e.repo == repo {
			delete(r.cache, id)
		}
	}
	for id, e := range entries {
		r.cache[id] = e
	}
}

// signature holds every field the cheap list returns. A PR whose signature is unchanged is not
// read again by Update; changes that move none of these fields wait for the next full Fetch.
func signature(raw rawPR) string {
	rollup := ""
	if n := raw.LastCommit.Nodes; len(n) > 0 && n[0].Commit.StatusCheckRollup != nil {
		rollup = n[0].Commit.StatusCheckRollup.State
	}
	parts := []string{
		raw.UpdatedAt.UTC().Format(time.RFC3339Nano), raw.HeadRefOid, raw.State,
		strconv.FormatBool(raw.IsDraft), raw.MergeStateStatus, raw.ReviewDecision,
		strconv.FormatBool(raw.IsInMergeQueue), rollup,
	}
	if e := raw.MergeQueueEntry; e != nil {
		queueRollup := ""
		if e.HeadCommit != nil && e.HeadCommit.StatusCheckRollup != nil {
			queueRollup = e.HeadCommit.StatusCheckRollup.State
		}
		parts = append(parts, "queue", strconv.Itoa(e.Position), e.State, queueRollup)
	}
	if raw.AutoMergeRequest != nil {
		parts = append(parts, "auto")
	}
	return strings.Join(parts, "|")
}

func (r *reader) Update(ctx context.Context, repo string) (Result, error) {
	r.mu.Lock()
	info, known := r.info[repo]
	r.mu.Unlock()
	if !known {
		return r.Fetch(ctx, repo)
	}
	stubs, warns, err := r.list(ctx, repo)
	if err != nil {
		return Result{}, err
	}
	need := map[string]bool{}
	var ids []string
	r.mu.Lock()
	for _, s := range stubs {
		e, ok := r.cache[s.ID]
		m, missed := r.misses[s.ID]
		switch {
		case missed && m.count >= unreadableAfter && m.skipped+1 < warnRereadEvery:
			m.skipped++
			r.misses[s.ID] = m
			continue
		case missed:
		case !ok || e.repo != repo || e.sig != signature(s):
		case len(e.warns) > 0 && e.skipped+1 < warnRereadEvery:
			e.skipped++
			r.cache[s.ID] = e
			continue
		case len(e.warns) == 0:
			continue
		}
		need[s.ID] = true
		ids = append(ids, s.ID)
	}
	r.mu.Unlock()
	fresh, missing, err := r.detail(ctx, repo, ids)
	if err != nil {
		return Result{}, err
	}
	res := Result{Repo: info, Warnings: warns}
	entries := map[string]entry{}
	r.mu.Lock()
	defer r.mu.Unlock()
	listed := map[string]bool{}
	for _, s := range stubs {
		listed[s.ID] = true
		var e entry
		var ok bool
		m, missed := r.misses[s.ID]
		switch {
		case need[s.ID]:
			e, ok = fresh[s.ID]
			if ok {
				delete(r.misses, s.ID)
				break
			}
			// The cached entry stays as it was, so a later update asks for it again.
			res.Warnings = append(res.Warnings, notReread(repo, s.Number, missing[s.ID]))
			m = miss{repo: repo, count: m.count + 1}
			r.misses[s.ID] = m
			if m.count >= unreadableAfter {
				res.Unreadable = append(res.Unreadable, s.Number)
			} else {
				res.Unread = append(res.Unread, s.Number)
			}
		case missed:
			res.Unreadable = append(res.Unreadable, s.Number)
		}
		if !ok {
			e, ok = r.cache[s.ID]
			ok = ok && e.repo == repo
		}
		if !ok || !open(e.pr.State) {
			continue
		}
		entries[s.ID] = e
		res.PRs = append(res.PRs, e.pr)
		res.Warnings = append(res.Warnings, e.warns...)
	}
	r.replaceLocked(repo, entries)
	for id, m := range r.misses {
		if m.repo == repo && !listed[id] {
			delete(r.misses, id)
		}
	}
	return res, nil
}

func (r *reader) FetchPRs(ctx context.Context, refs []Ref) ([]domain.PR, []string, error) {
	byRepo := map[string][]string{}
	var repos []string
	for _, ref := range refs {
		if ref.ID == "" {
			continue
		}
		if !validRepo(ref.Repo) {
			return nil, nil, fmt.Errorf("cannot read %q: not owner/name", ref.Repo)
		}
		if _, ok := byRepo[ref.Repo]; !ok {
			repos = append(repos, ref.Repo)
		}
		byRepo[ref.Repo] = append(byRepo[ref.Repo], ref.ID)
	}
	var prs []domain.PR
	var warnings []string
	for _, repo := range repos {
		fresh, missing, err := r.detail(ctx, repo, byRepo[repo])
		if err != nil {
			return nil, nil, err
		}
		r.mu.Lock()
		for _, id := range byRepo[repo] {
			e, ok := fresh[id]
			if !ok {
				if held, known := r.cache[id]; known {
					warnings = append(warnings, notReread(repo, held.pr.Number, missing[id]))
				} else {
					warnings = append(warnings, strings.TrimSuffix(repo+" "+id+": not re-read: "+missing[id], ": "))
				}
				continue
			}
			delete(r.misses, id)
			prs = append(prs, e.pr)
			warnings = append(warnings, e.warns...)
			if open(e.pr.State) {
				r.cache[id] = e
			} else {
				delete(r.cache, id)
			}
		}
		r.mu.Unlock()
	}
	return prs, warnings, nil
}

func (r *reader) list(ctx context.Context, repo string) ([]rawPR, []string, error) {
	var out, page []rawPR
	var warnings []string
	seen := map[int]bool{}
	after := ""
	for n := 1; ; n++ {
		args := []string{"-f", "query=" + listQuery, "-f", "q=" + openQuery(repo)}
		if after != "" {
			args = append(args, "-f", "after="+after)
		}
		data, errs, err := r.graphql(ctx, args...)
		if err != nil {
			return nil, nil, err
		}
		warnings = append(warnings, warnTexts("", errs)...)
		var body struct {
			Search struct {
				PageInfo pageInfo `json:"pageInfo"`
				Nodes    []rawPR  `json:"nodes"`
			} `json:"search"`
		}
		if err := json.Unmarshal(data, &body); err != nil {
			return nil, nil, fmt.Errorf("decode list page %d: %w", n, err)
		}
		page = body.Search.Nodes
		for _, s := range page {
			if s.Number == 0 || s.ID == "" || seen[s.Number] {
				continue
			}
			seen[s.Number] = true
			out = append(out, s)
		}
		if !body.Search.PageInfo.HasNextPage || body.Search.PageInfo.EndCursor == "" {
			return out, warnings, nil
		}
		if n >= maxListPages {
			warnings = append(warnings, fmt.Sprintf("%s: search has more than %d PRs, showing the first %d", repo, maxListPages*100, len(out)))
			return out, warnings, nil
		}
		after = body.Search.PageInfo.EndCursor
	}
}

// missing holds, for each id the read did not return, the errors GitHub gave for it.
func (r *reader) detail(ctx context.Context, repo string, ids []string) (out map[string]entry, missing map[string]string, err error) {
	out, missing = map[string]entry{}, map[string]string{}
	for start := 0; start < len(ids); start += nodesBatch {
		batch := ids[start:min(start+nodesBatch, len(ids))]
		args := []string{"-f", "query=" + nodesQuery}
		for _, id := range batch {
			args = append(args, "-f", "ids[]="+id)
		}
		data, errs, err := r.graphql(ctx, args...)
		if err != nil {
			return nil, nil, err
		}
		var body struct {
			Nodes []*rawPR `json:"nodes"`
		}
		if err := json.Unmarshal(data, &body); err != nil {
			return nil, nil, fmt.Errorf("decode nodes: %w", err)
		}
		byNode, rest := splitErrors(errs, "nodes")
		warns := warnTexts("", rest)
		for i, raw := range body.Nodes {
			if raw == nil || raw.Number == 0 || raw.ID == "" {
				continue
			}
			e, err := r.read(ctx, repo, *raw, append(slices.Clone(warns), warnTexts(prefix(repo, raw.Number), byNode[i])...))
			if err != nil {
				return nil, nil, err
			}
			out[raw.ID] = e
		}
		for i, id := range batch {
			if _, ok := out[id]; !ok {
				missing[id] = strings.Join(append(messages(byNode[i]), messages(rest)...), "; ")
			}
		}
	}
	return out, missing, nil
}

func notReread(repo string, n int, why string) string {
	w := fmt.Sprintf("%s#%d: not re-read", repo, n)
	if why != "" {
		w += ": " + why
	}
	return w
}

func (r *reader) Spent(window time.Duration) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	since := r.now().Add(-window)
	total := 0
	for _, s := range r.spend {
		if s.at.After(since) {
			total += s.cost
		}
	}
	return total
}

func (r *reader) record(cost int) {
	if cost <= 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	keep := r.spend[:0]
	for _, s := range r.spend {
		if now.Sub(s.at) < spendWindow {
			keep = append(keep, s)
		}
	}
	r.spend = append(keep, spent{at: now, cost: cost})
}

func repoInfo(rr rawRepo) RepoInfo {
	info := RepoInfo{
		MergeQueue:         rr.MergeQueue != nil,
		DefaultMergeMethod: strings.ToLower(rr.ViewerDefaultMergeMethod),
	}
	if rr.DefaultBranchRef != nil {
		info.DefaultBranch = rr.DefaultBranchRef.Name
	}
	for _, m := range []struct {
		name    string
		allowed bool
	}{{"merge", rr.MergeCommitAllowed}, {"squash", rr.SquashMergeAllowed}, {"rebase", rr.RebaseMergeAllowed}} {
		if m.allowed {
			info.Allowed = append(info.Allowed, m.name)
		}
	}
	return info
}

type paged struct {
	r        *reader
	ctx      context.Context
	repo     string
	number   int
	id       string
	warnings *[]string
}

func fetchAll[T any](p paged, field, flag, id string, first conn[T]) ([]T, error) {
	nodes := first.Nodes
	cur := first
	for page := 1; cur.PageInfo.HasNextPage && cur.PageInfo.EndCursor != ""; page++ {
		if page >= maxConnectionPages {
			*p.warnings = append(*p.warnings, fmt.Sprintf("%s#%d: %s has more than %d pages, showing the first %d", p.repo, p.number, field, maxConnectionPages, len(nodes)))
			break
		}
		data, errs, err := p.r.graphql(p.ctx,
			"-f", "query="+pageQuery,
			"-f", "id="+id,
			"-f", "cursor="+cur.PageInfo.EndCursor,
			"-F", flag+"=true",
		)
		if err != nil {
			return nil, err
		}
		*p.warnings = append(*p.warnings, warnTexts(prefix(p.repo, p.number), errs)...)
		var body struct {
			Node map[string]json.RawMessage `json:"node"`
		}
		if err := json.Unmarshal(data, &body); err != nil {
			return nil, fmt.Errorf("decode %s page: %w", field, err)
		}
		raw, ok := body.Node[field]
		if !ok {
			return nil, fmt.Errorf("%s#%d: %s missing from follow-up page", p.repo, p.number, field)
		}
		cur = conn[T]{}
		if err := json.Unmarshal(raw, &cur); err != nil {
			return nil, fmt.Errorf("decode %s page: %w", field, err)
		}
		nodes = append(nodes, cur.Nodes...)
	}
	return nodes, nil
}

func author(a *rawActor) domain.Author {
	if a == nil || a.Login == "" {
		return domain.Ghost
	}
	return domain.Author{Login: a.Login, Type: a.Typename}
}

// A PR whose head is the one cached keeps its cached commits instead of paging them again.
func (r *reader) build(ctx context.Context, repo string, raw rawPR, warnings *[]string) (domain.PR, []string, error) {
	p := paged{r: r, ctx: ctx, repo: repo, number: raw.Number, warnings: warnings}
	pr := domain.PR{
		Repo:             repo,
		Number:           raw.Number,
		Title:            raw.Title,
		URL:              raw.URL,
		IsDraft:          raw.IsDraft,
		State:            raw.State,
		Author:           author(raw.Author),
		CreatedAt:        raw.CreatedAt,
		UpdatedAt:        raw.UpdatedAt,
		Additions:        raw.Additions,
		Deletions:        raw.Deletions,
		ID:               raw.ID,
		HeadOID:          raw.HeadRefOid,
		BaseRef:          raw.BaseRefName,
		ReviewDecision:   raw.ReviewDecision,
		MergeStateStatus: raw.MergeStateStatus,
		InMergeQueue:     raw.IsInMergeQueue,
		AutoMerge:        raw.AutoMergeRequest != nil,
	}
	if e := raw.MergeQueueEntry; e != nil {
		pr.QueueState, pr.QueuePosition = e.State, e.Position
		if e.HeadCommit != nil && e.HeadCommit.StatusCheckRollup != nil {
			pr.QueueChecks = e.HeadCommit.StatusCheckRollup.State
		}
	}
	if n := raw.LastCommit.Nodes; len(n) > 0 && n[0].Commit.StatusCheckRollup != nil {
		roll := n[0].Commit.StatusCheckRollup
		pr.ChecksState = roll.State
		pr.Checks = toChecks(roll.Contexts.Nodes)
		if roll.Contexts.PageInfo.HasNextPage {
			*warnings = append(*warnings, fmt.Sprintf("%s#%d: more than %d checks, showing the first %d", repo, raw.Number, maxChecks, maxChecks))
		}
	}

	requests, err := fetchAll(p, "reviewRequests", "requests", raw.ID, raw.ReviewRequests)
	if err != nil {
		return pr, nil, err
	}
	for _, n := range requests {
		rr := n.RequestedReviewer
		switch {
		case rr == nil:
		case rr.Typename == "Team" && rr.Organization != nil:
			pr.Requests = append(pr.Requests, domain.Request{TeamOrg: rr.Organization.Login, TeamSlug: rr.Slug})
		case rr.Login != "":
			pr.Requests = append(pr.Requests, domain.Request{User: rr.Login})
		}
	}

	reviews, err := fetchAll(p, "reviews", "reviews", raw.ID, raw.Reviews)
	if err != nil {
		return pr, nil, err
	}
	for _, n := range reviews {
		rv := domain.Review{Author: author(n.Author), State: n.State, Body: n.Body}
		if n.SubmittedAt != nil {
			rv.At = *n.SubmittedAt
		}
		if n.Commit != nil {
			rv.CommitOID = n.Commit.OID
		}
		if n.Comments != nil {
			rv.InlineComments = n.Comments.TotalCount
		}
		pr.Reviews = append(pr.Reviews, rv)
	}

	comments, err := fetchAll(p, "comments", "comments", raw.ID, raw.Comments)
	if err != nil {
		return pr, nil, err
	}
	pr.Comments = toComments(comments)

	threads, err := fetchAll(p, "reviewThreads", "threads", raw.ID, raw.ReviewThreads)
	if err != nil {
		return pr, nil, err
	}
	for _, t := range threads {
		tc, err := fetchAll(p, "threadComments", "threadComments", t.ID, t.Comments)
		if err != nil {
			return pr, nil, err
		}
		pr.Threads = append(pr.Threads, domain.Thread{
			Resolved: t.IsResolved,
			Outdated: t.IsOutdated,
			Comments: toComments(tc),
		})
	}

	var commitWarns []string
	if prev, ok := r.cachedCommits(raw.ID, raw.HeadRefOid); ok && raw.Commits.PageInfo.HasNextPage {
		pr.Commits, commitWarns = prev.pr.Commits, prev.commitWarns
	} else {
		cp := p
		cp.warnings = &commitWarns
		commits, err := fetchAll(cp, "commits", "commits", raw.ID, raw.Commits)
		if err != nil {
			return pr, nil, err
		}
		for _, c := range commits {
			pr.Commits = append(pr.Commits, domain.Commit{OID: c.Commit.OID, At: c.Commit.CommittedDate, Parents: c.Commit.Parents.TotalCount})
		}
	}
	*warnings = append(*warnings, commitWarns...)

	pushes, err := fetchAll(p, "timelineItems", "force", raw.ID, raw.TimelineItems)
	if err != nil {
		return pr, nil, err
	}
	for _, f := range pushes {
		if !f.CreatedAt.IsZero() {
			pr.ForcePushes = append(pr.ForcePushes, f.CreatedAt)
		}
	}
	return pr, commitWarns, nil
}

func (r *reader) cachedCommits(id, head string) (entry, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.cache[id]
	return e, ok && head != "" && e.pr.HeadOID == head
}

func toComments(in []rawComment) []domain.Comment {
	out := make([]domain.Comment, 0, len(in))
	for _, c := range in {
		out = append(out, domain.Comment{Author: author(c.Author), At: c.CreatedAt})
	}
	return out
}

func toChecks(in []rawContext) []domain.Check {
	var out []domain.Check
	for _, c := range in {
		switch c.Typename {
		case "CheckRun":
			ch := domain.Check{Name: c.Name, Kind: domain.CheckRun, Conclusion: c.Conclusion}
			if c.CheckSuite != nil && c.CheckSuite.WorkflowRun != nil {
				ch.RunID = c.CheckSuite.WorkflowRun.DatabaseID
			}
			out = append(out, ch)
		case "StatusContext":
			out = append(out, domain.Check{Name: c.Context, Kind: domain.StatusContext, Conclusion: c.State})
		}
	}
	return out
}
