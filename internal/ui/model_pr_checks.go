package ui

import (
	"cmp"
	"context"
	"errors"
	"os"
	osexec "os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/YoanWai/agent-manager/internal/keybind"
	"github.com/YoanWai/agent-manager/internal/pr/action"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/exec"
	"github.com/YoanWai/agent-manager/internal/pr/github"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	uisurface "github.com/YoanWai/agent-manager/internal/ui/surface"
	uiterminal "github.com/YoanWai/agent-manager/internal/ui/terminal"
	tea "github.com/charmbracelet/bubbletea"
)

const (
	prHeadMoved      = "head moved: reopening"
	prNoCompleted    = "no completed runs to re-run"
	prChecksNotRead  = "checks not read yet"
	prChecksReading  = "reading checks..."
	prNoChecks       = "no checks on this commit"
	prPRLeft         = "PR left the list"
	prRateLimited    = "rate limited, polling paused"
	prFailedRunning  = "failed checks are still running; nothing to re-run yet"
	prJobRunning     = "job is still running"
	prRunRunning     = "run still has jobs running: wait for it to finish"
	prNoWorkflowRun  = "no workflow run for this check"
	prNotHTTPS       = "error: not an https URL"
	prChecksNoRead   = "could not read checks: not connected to GitHub yet"
	prChecksRetrying = "; retrying"
	prRerunVerb      = "re-running"
)

var (
	prChecksPollEvery = 15 * time.Second
	prChecksBackoff   = 60 * time.Second
	prRateLimitPause  = 5 * time.Minute
)

type prChecksKind int

const (
	prChecksJob prChecksKind = iota
	prChecksFailed
	prChecksAll
)

// prChecksPlan is what a re-run card asks and sends: the job or the runs it
// shows, and the head it was planned at, which a moved head cancels.
type prChecksPlan struct {
	kind prChecksKind
	job  domain.CheckDetail
	plan domain.RerunPlan
	line string
	head string
}

// prChecksSurface is the c popup. Its row is pinned: its repo, number and head
// are the ones the checks and any re-run belong to, until a refresh shows the
// head moved and the popup reopens on the new one. It holds every key while
// open, and its poll chain lapses with it.
type prChecksSurface struct {
	m    *Model
	id   uint64
	gen  uint64
	view list.View
	key  string
	pr   domain.PR

	set     *github.CheckSet
	readErr string
	note    string
	// readSeq fences the reads: only the latest answer counts. pollGen fences
	// the poll chain the same way.
	readSeq, pollGen uint64
	// cursor is the selected check, an index into rows; top the first body
	// line shown, moved only as far as the cursor needs.
	cursor, top int
	pendingG    bool
	// gone is a PR the list no longer has; failures counts the reads in a row
	// that failed or found another head; resetAt is when GitHub's points reset.
	gone     bool
	failures int
	resetAt  time.Time
	closed   bool
	card     *prConfirmSurface
	cardPlan prChecksPlan
	// hit maps each card body line, as painted last, to the row on it or -1.
	hit []int
}

type prChecksReadMsg struct {
	popup, gen, seq uint64
	set             github.CheckSet
	err             error
}

type prChecksPollMsg struct{ popup, gen, poll uint64 }

type prChecksRereadMsg struct{ popup, gen uint64 }

// prChecksWroteMsg is the result of a re-run from the popup: the shared write
// result, and the popup that asked.
type prChecksWroteMsg struct {
	prTrackedMsg
	popup uint64
}

func prRunChecks(m *Model, s prRowState) (tea.Cmd, bool) {
	pr := &m.workspace.pr
	pr.checksSeq++
	c := &prChecksSurface{m: m, id: pr.checksSeq, gen: pr.gen, view: pr.list.View(), key: list.RowKey(s.Item.PR), pr: s.Item.PR}
	m.push(c)
	return c.readCmd(), true
}

func (s *prChecksSurface) ref() string {
	return list.OneLine(s.pr.Repo) + "#" + strconv.Itoa(s.pr.Number)
}

func (s *prChecksSurface) close() {
	s.closed = true
	s.pollGen++
}

func (s *prChecksSurface) live() bool {
	pr := &s.m.workspace.pr
	return !s.closed && s.gen == pr.gen && pr.on
}

// prChecksDrop takes the popup and its card off the stack, wherever they
// sit: leaving the PR view does, and nothing of it outlives the view.
func (m *Model) prChecksDrop() {
	for _, sf := range slices.Clone(m.surfaces) {
		if s, ok := sf.(*prChecksSurface); ok {
			if s.card != nil {
				m.prDropSurface(s.card)
				s.card = nil
			}
			m.prDropSurface(s)
			s.close()
		}
	}
}

// readCmd reads the popup's checks under the refresh clock; only the latest
// read counts. The popup's read is not a refresh: it says nothing when it
// answers.
func (s *prChecksSurface) readCmd() tea.Cmd {
	m, pr := s.m, &s.m.workspace.pr
	if pr.poller == nil {
		s.readErr = prChecksNoRead
		return nil
	}
	s.readSeq++
	p, id, gen, seq, repo, node := pr.poller, s.id, s.gen, s.readSeq, s.pr.Repo, s.pr.ID
	return tea.Batch(m.prClockStart(), func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), prFetchTimeout)
		defer cancel()
		set, err := p.Checks(ctx, repo, node)
		return prChecksReadMsg{popup: id, gen: gen, seq: seq, set: set, err: err}
	})
}

// prChecksRoute takes the popup's own messages. Each is dropped when its
// visit, popup or read is not the live one, and none starts anything while
// the app quits.
func (m *Model) prChecksRoute(msg tea.Msg) tea.Cmd {
	pr := &m.workspace.pr
	switch msg := msg.(type) {
	case prChecksReadMsg:
		if msg.gen != pr.gen || !pr.on {
			return nil
		}
		m.prClockStop()
		s, ok := m.prChecksOf(msg.popup)
		if !ok || s.readSeq != msg.seq {
			return nil
		}
		return s.answered(msg)
	case prChecksPollMsg:
		s, ok := m.prChecksOf(msg.popup)
		if !ok || msg.gen != pr.gen || s.pollGen != msg.poll || s.gone {
			return nil
		}
		return s.readCmd()
	case prChecksRereadMsg:
		s, ok := m.prChecksOf(msg.popup)
		if !ok || msg.gen != pr.gen || s.gone {
			return nil
		}
		return s.readCmd()
	case prChecksWroteMsg:
		return m.prChecksWrote(msg)
	}
	return nil
}

func (m *Model) prChecksOf(id uint64) (*prChecksSurface, bool) {
	s, ok := surfaceOf[*prChecksSurface](m)
	return s, ok && s.id == id && s.live() && !m.effects.Quitting
}

func prChecksBackoffFor(failures int) time.Duration {
	return min(prChecksBackoff, prChecksPollEvery<<max(0, min(failures-1, 3)))
}

// answered is prr's onChecksRead.
func (s *prChecksSurface) answered(msg prChecksReadMsg) tea.Cmd {
	m := s.m
	retry := prChecksRetrying
	if s.gone {
		retry = ""
	}
	switch {
	case errors.Is(msg.err, github.ErrRateLimited):
		s.readErr = prRateLimited
		return s.arm(s.rateLimitWait(), false)
	case msg.err != nil:
		s.failures++
		s.readErr = "could not read checks: " + list.OneLine(prErrText(msg.err)) + retry
		return s.arm(prChecksBackoffFor(s.failures), true)
	case msg.set.Head != "" && msg.set.Head != s.pr.HeadOID:
		s.dropCard(prChanged)
		s.set, s.readErr, s.note, s.cursor, s.top = nil, "", prHeadMoved, 0, 0
		s.failures++
		poll := s.arm(prChecksBackoffFor(s.failures), true)
		return tea.Batch(m.prRereadCmd(prTargetOf(s.pr), false, false), poll)
	}
	set := msg.set
	s.cursor = prKeepCursor(s.set, s.cursor, &set)
	s.set, s.readErr, s.note, s.failures = &set, "", "", 0
	if s.gone {
		s.note = prPRLeft
	}
	if !set.ResetAt.IsZero() {
		s.resetAt = set.ResetAt
	}
	s.rebuildCard()
	if !slices.ContainsFunc(set.Checks, domain.CheckDetail.Running) {
		return nil
	}
	return s.arm(prChecksPollEvery, true)
}

// arm schedules the next read, the latest one only; stretch applies the
// throttle's factor. A popup whose PR left the list never polls.
func (s *prChecksSurface) arm(d time.Duration, stretch bool) tea.Cmd {
	pr := &s.m.workspace.pr
	if s.gone || s.closed {
		return nil
	}
	if stretch && pr.poller != nil {
		d = pr.poller.ChecksEvery(d)
	}
	s.pollGen++
	id, gen, poll := s.id, s.gen, s.pollGen
	return prTick(d, func(time.Time) tea.Msg { return prChecksPollMsg{popup: id, gen: gen, poll: poll} })
}

// rateLimitWait is the time until GitHub's points reset as the last read said,
// else prRateLimitPause.
func (s *prChecksSurface) rateLimitWait() time.Duration {
	if d := s.resetAt.Sub(prNow()); d > 0 {
		return d + time.Second
	}
	return prRateLimitPause
}

// prChecksFollow runs after every message of the PR view: it follows the
// pinned row through whatever the list just did. A moved head reopens the
// popup on the new head and drops the old head's checks; a PR that left the
// list stops the polling and the writes until it is back.
func (m *Model) prChecksFollow() tea.Cmd {
	s, ok := surfaceOf[*prChecksSurface](m)
	if !ok || !s.live() || m.effects.Quitting {
		return nil
	}
	pr := &m.workspace.pr
	item, onlyHidden, found := pr.list.Find(s.view, s.key)
	if !found || (onlyHidden && !pr.list.ShowHidden()) {
		if !s.gone {
			s.gone, s.note = true, prPRLeft
			s.pollGen++
			s.readErr = strings.TrimSuffix(s.readErr, prChecksRetrying)
			s.dropCard(prChanged)
		}
		return nil
	}
	back := s.gone
	if back {
		s.gone, s.note = false, ""
	}
	if item.PR.HeadOID != s.pr.HeadOID {
		s.dropCard(prChanged)
		s.pr, s.set, s.readErr, s.note, s.cursor, s.top = item.PR, nil, "", prHeadMoved, 0, 0
		return s.readCmd()
	}
	s.pr = item.PR
	if pr.banner.Stale {
		s.dropCard(prStaleCancel)
	}
	if back {
		return s.readCmd()
	}
	return nil
}

func (s *prChecksSurface) cardOpen() bool {
	return s.card != nil && slices.Contains(s.m.surfaces, uisurface.Surface(s.card))
}

func (s *prChecksSurface) dropCard(say string) {
	if s.cardOpen() {
		s.m.prDropSurface(s.card)
		s.m.prSay(say)
	}
	s.card = nil
}

// cardRefresh is the confirm card's Refresh: the card is dropped when the data
// is stale, the PR left or its head moved, or the visit is over.
func (s *prChecksSurface) cardRefresh(*prConfirm) (bool, string) {
	pr := &s.m.workspace.pr
	switch {
	case !s.live() || pr.cfg.ReadOnly:
		return true, ""
	case pr.banner.Stale:
		return true, prStaleCancel
	}
	item, onlyHidden, found := pr.list.Find(s.view, s.key)
	switch {
	case !found || (onlyHidden && !pr.list.ShowHidden()) || item.PR.HeadOID != s.pr.HeadOID:
		return true, prChanged
	case pr.unreadable[s.key]:
		return true, prStaleCancel
	}
	return false, ""
}

// rebuildCard redraws an open card from the latest checks; it is dropped when
// nothing is left to re-run.
func (s *prChecksSurface) rebuildCard() {
	if !s.cardOpen() {
		return
	}
	if s.set == nil {
		s.dropCard(prChanged)
		return
	}
	if s.cardPlan.kind == prChecksJob {
		if prJobBlocked(*s.set, s.cardPlan.job.JobID) != "" {
			s.dropCard(prChanged)
		}
		return
	}
	p := s.plan(s.cardPlan.kind == prChecksAll)
	if len(p.plan.Runs) == 0 {
		s.dropCard(prChanged)
		return
	}
	s.cardPlan = p
	s.card.c.Text = p.line
}

// prJobBlocked says why the job with this id cannot be re-run now, or "" when
// it can: GitHub refuses a job still running and a job whose run still has jobs
// in progress.
func prJobBlocked(set github.CheckSet, jobID int64) string {
	for _, c := range set.Checks {
		if c.Kind != domain.CheckRun || c.JobID != jobID || jobID <= 0 {
			continue
		}
		switch {
		case !c.Rerunnable():
			return "not re-runnable: " + list.OneLine(c.Name)
		case c.Running():
			return prJobRunning
		case domain.RunningRuns(set.Checks)[c.RunID]:
			return prRunRunning
		}
		return ""
	}
	return prChanged
}

func (s *prChecksSurface) Key(h uisurface.Host, msg tea.KeyMsg) (bool, tea.Cmd) {
	m := s.m
	m.takeForeground()
	if !s.live() {
		m.prChecksDrop()
		return true, nil
	}
	name := keybind.Normalize(msg.String())
	g := s.pendingG
	s.pendingG = false
	pr := &m.workspace.pr
	readOnly := pr.cfg.ReadOnly
	if pr.busy[s.key] == "" {
		pr.list.SetStatus("")
	}
	room := s.frame(h).room
	switch name {
	case "x", "esc":
		h.Pop()
		return true, nil
	case "j", "down":
		s.cursor++
	case "k", "up":
		s.cursor--
	case "ctrl+d":
		s.cursor += max(1, room/2)
	case "ctrl+u":
		s.cursor -= max(1, room/2)
	case "g":
		if g {
			s.cursor = 0
		} else {
			s.pendingG = true
		}
	case "G":
		s.cursor = len(s.rows())
	case "enter", "f", "r":
		if !readOnly {
			return true, s.openRerun(name)
		}
	case "o", "O":
		return true, s.openPage(name == "O")
	}
	s.cursor = max(0, min(s.cursor, len(s.rows())-1))
	return true, nil
}

func (s *prChecksSurface) Click(_ uisurface.Host, line int) tea.Cmd {
	if line >= 0 && line < len(s.hit) && s.hit[line] >= 0 {
		s.cursor = s.hit[line]
	}
	return nil
}

func (s *prChecksSurface) Wheel(h uisurface.Host, arrow tea.KeyMsg) tea.Cmd {
	s.Key(h, arrow)
	return nil
}

// Footer is empty: the card names its keys on its bottom edge.
func (s *prChecksSurface) Footer() [][2]string { return nil }

func (s *prChecksSurface) Owner() uisurface.Owner { return uisurface.Manager }

func (s *prChecksSurface) Dismissible() bool { return true }

func (s *prChecksSurface) Leave(uisurface.Host) { s.close() }

func (s *prChecksSurface) say(text string) tea.Cmd {
	s.m.prSay(text)
	return nil
}

// writeBlocked is the gate every popup write shares, the list f's: "" when a
// card may open.
func (s *prChecksSurface) writeBlocked() string {
	pr := &s.m.workspace.pr
	switch {
	case s.gone:
		return prPRLeft
	case pr.banner.Stale:
		return prStaleWrite
	case pr.unreadable[s.key]:
		return "could not re-read " + s.ref() + ": writes on it wait for a read"
	case s.set == nil:
		return prChecksNotRead
	}
	return ""
}

// openRerun is enter, f and r: the gates, the plan and the y card. Nothing is
// sent until y.
func (s *prChecksSurface) openRerun(key string) tea.Cmd {
	if s.m.workspace.pr.busy[s.key] != "" {
		return nil
	}
	if why := s.writeBlocked(); why != "" {
		return s.say(why)
	}
	if key == "enter" {
		return s.openJob()
	}
	all := key == "r"
	p := s.plan(all)
	switch {
	case all && len(p.plan.Runs) == 0:
		return s.say(prNoCompleted)
	case !all && p.plan.Failed == 0:
		return s.say(prNoFailed)
	case !all && len(p.plan.Runs) == 0 && p.plan.Running > 0:
		return s.say(prFailedRunning)
	case !all && len(p.plan.Runs) == 0:
		return s.say(prNoRerunnable)
	}
	s.openCard(p)
	return nil
}

func (s *prChecksSurface) openJob() tea.Cmd {
	rows := s.rows()
	if len(rows) == 0 {
		return s.say(prNoChecks)
	}
	c := rows[max(0, min(s.cursor, len(rows)-1))].CheckDetail
	if c.Kind != domain.CheckRun || !c.Rerunnable() || c.JobID <= 0 {
		return s.say("not re-runnable: " + list.OneLine(c.Name))
	}
	if why := prJobBlocked(*s.set, c.JobID); why != "" {
		return s.say(why)
	}
	s.openCard(prChecksPlan{kind: prChecksJob, job: c, line: action.RerunJobLine(s.pr, c.Name), head: s.pr.HeadOID})
	return nil
}

// plan is the re-run of the failed checks or of every completed run, from the
// checks as read now.
func (s *prChecksSurface) plan(all bool) prChecksPlan {
	var checks []domain.CheckDetail
	if s.set != nil {
		checks = s.set.Checks
	}
	if all {
		p := domain.PlanRerunAll(checks)
		return prChecksPlan{kind: prChecksAll, plan: p, line: action.RerunChecksLine(s.pr, p, true), head: s.pr.HeadOID}
	}
	p := domain.PlanRerunFailedDone(checks)
	return prChecksPlan{kind: prChecksFailed, plan: p, line: action.RerunChecksLine(s.pr, p, false), head: s.pr.HeadOID}
}

func (s *prChecksSurface) openCard(p prChecksPlan) {
	s.cardPlan = p
	s.m.prOpenConfirm(prConfirm{
		Kind: ConfirmY, Text: p.line, Hints: [][2]string{{"y", "confirm"}, {"n/esc", "cancel"}},
		Run:     func() tea.Cmd { s.card = nil; return s.start(s.cardPlan) },
		Cancel:  func() { s.card = nil },
		Refresh: s.cardRefresh,
	})
	s.card, _ = surfaceOf[*prConfirmSurface](s.m)
}

// start is y on the card: the write runs on the row, head and runs the card
// captured, and only while the list still shows that head.
func (s *prChecksSurface) start(p prChecksPlan) tea.Cmd {
	m := s.m
	pr := &m.workspace.pr
	switch {
	case pr.cfg.ReadOnly:
		return nil
	case !s.live():
		m.reportWarn("the PR view changed: nothing was sent")
		return nil
	case pr.banner.Stale:
		return s.say(prStaleCancel)
	}
	item, onlyHidden, found := pr.list.Find(s.view, s.key)
	switch {
	case !found || (onlyHidden && !pr.list.ShowHidden()) || item.PR.HeadOID != p.head:
		return s.say(prChanged)
	case pr.unreadable[s.key]:
		return s.say("could not re-read " + s.ref() + ": writes on it wait for a read")
	case pr.busy[s.key] != "":
		return nil
	}
	return m.prRunChecksWrite(s, p)
}

// prRunChecksWrite sends the re-run through the write path of the list's
// writes: the same busy row, tracking, reads after it and error texts.
func (m *Model) prRunChecksWrite(s *prChecksSurface, p prChecksPlan) tea.Cmd {
	pr := &m.workspace.pr
	wr := github.NewWriter(prNewRunner())
	ref, repo := s.ref(), s.pr.Repo
	var what string
	var call func(context.Context) error
	switch p.kind {
	case prChecksJob:
		what = list.OneLine(p.job.Name)
		call = func(ctx context.Context) error { return wr.RerunJob(ctx, repo, p.job.JobID) }
	case prChecksFailed:
		what = strconv.Itoa(len(p.plan.Runs)) + " runs"
		call = func(ctx context.Context) error { return wr.RerunFailed(ctx, repo, p.plan.Runs) }
	default:
		what = strconv.Itoa(len(p.plan.Runs)) + " runs"
		call = func(ctx context.Context) error { return wr.RerunAll(ctx, repo, p.plan.Runs) }
	}
	if pr.busy == nil {
		pr.busy = map[string]string{}
	}
	pr.busy[s.key] = prRerunVerb
	m.prSetData()
	target := prTargetOf(s.pr)
	text := prRerunVerb + " " + what + " on " + ref
	inner := m.prTrackWrite(text+"...", text, &target, func(ctx context.Context) error {
		return prWriteFailed("re-run", call(ctx))
	})
	id := s.id
	return func() tea.Msg {
		done, _ := inner().(prTrackedMsg)
		return prChecksWroteMsg{prTrackedMsg: done, popup: id}
	}
}

// prChecksWrote settles the write as every write is, and after a success asks
// for the one extra read of the popup's checks 3 s later, once GitHub has
// registered the new runs.
func (m *Model) prChecksWrote(msg prChecksWroteMsg) tea.Cmd {
	settled := m.prTracked(msg.prTrackedMsg)
	pr := &m.workspace.pr
	s, ok := surfaceOf[*prChecksSurface](m)
	if msg.err != nil || msg.gen != pr.gen || !pr.on || m.effects.Quitting || !ok || s.id != msg.popup || !s.live() {
		return settled
	}
	id, gen := s.id, s.gen
	return tea.Batch(settled, prTick(prRereadAfter, func(time.Time) tea.Msg { return prChecksRereadMsg{popup: id, gen: gen} }))
}

// openPage is o and O: the job page or the workflow run of the selected
// check, https only. Both are reads, so neither read_only nor stale data stops
// them.
func (s *prChecksSurface) openPage(run bool) tea.Cmd {
	rows := s.rows()
	switch {
	case s.set == nil:
		return s.say(prChecksNotRead)
	case len(rows) == 0:
		return s.say(prNoChecks)
	}
	c := rows[max(0, min(s.cursor, len(rows)-1))].CheckDetail
	name, url, what := list.OneLine(c.Name), c.URL, "job"
	if run {
		name, url, what = list.OneLine(cmp.Or(c.Workflow, c.Name)), c.RunURL, "run"
		if url == "" {
			return s.say(prNoWorkflowRun + ": " + list.OneLine(c.Name))
		}
	}
	switch {
	case url == "":
		return s.say("no page for this check: " + list.OneLine(c.Name))
	case !github.OpenableURL(url):
		return s.say(prNotHTTPS)
	}
	s.say("opened " + name + " " + what)
	gen, runner := s.m.workspace.pr.gen, prNewRunner()
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), prTrackTimeout)
		defer cancel()
		return prTrackedMsg{gen: gen, prefix: "open: ", err: prOpenURL(ctx, runner, runtime.GOOS, os.Getenv("BROWSER"), url)}
	}
}

// prOpenerArgv is the commands that may open a page on goos, in the order they
// are tried: the platform's opener, or $BROWSER's candidates and then xdg-open.
func prOpenerArgv(goos, browser, url string) [][]string {
	var out [][]string
	for _, cmd := range uiterminal.BrowserCommands(goos, browser, url) {
		out = append(out, cmd.Args)
	}
	return out
}

// prOpenURL opens an https page through the runner, never a shell, and tries
// each candidate until one starts. Its errors name the opener, never gh.
func prOpenURL(ctx context.Context, run exec.Runner, goos, browser, url string) error {
	if !github.OpenableURL(url) {
		return github.ErrNotHTTPS
	}
	var last error
	missing := true
	for _, argv := range prOpenerArgv(goos, browser, url) {
		_, err := run.Run(ctx, argv[0], argv[1:]...)
		if err == nil {
			return nil
		}
		if !errors.Is(err, osexec.ErrNotFound) {
			missing = false
		}
		last = err
	}
	if missing || last == nil {
		return errors.New("no browser opener found")
	}
	if text := prFirstLine(exec.Stderr(last)); text != "" {
		return errors.New(text)
	}
	return errors.New("the browser opener failed")
}
