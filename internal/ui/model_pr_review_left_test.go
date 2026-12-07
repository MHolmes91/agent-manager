package ui

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/store"
	uiquicksend "github.com/YoanWai/agent-manager/internal/ui/quick/send"
)

// prAddOwned adds a worktree of repo at path and claims it as the prepare
// does, with a marker in its registration.
func prAddOwned(t *testing.T, repo, path string) {
	t.Helper()
	prGitRun(t, repo, "worktree", "add", "--detach", path, "HEAD")
	gitDir := prGitRun(t, path, "rev-parse", "--absolute-git-dir")
	head := prGitRun(t, path, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(gitDir, "am-pr-owned"), []byte(head+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestClosingAReviewKeepsAnEditSavedInItsWorktreeAndSaysSo(t *testing.T) {
	r := prSessionlessSetup(t)
	r.opened(t)
	edit := filepath.Join(r.worktree(), "f.txt")
	if err := os.WriteFile(edit, []byte("my edit"), 0o644); err != nil {
		t.Fatal(err)
	}

	msg := r.closeAndClear(t)
	if msg.err == nil || !strings.HasPrefix(msg.err.Error(), "left "+r.worktree()+": ") {
		t.Fatalf("clear err = %v, want it to name the tree it left", msg.err)
	}
	if body, err := os.ReadFile(edit); err != nil || string(body) != "my edit" {
		t.Fatalf("the edit is %q, %v", body, err)
	}
	if n := prWorktreeCount(t, r.repo); n != 2 {
		t.Fatalf("the clone has %d worktrees, want the registration kept", n)
	}
	r.m.handleMsg(msg)
	got := r.m.errBar.text
	if !strings.HasPrefix(got, "clearing the PR review: left ") || !strings.Contains(got, r.worktree()) || strings.Contains(got, "\n") {
		t.Fatalf("notice %q", got)
	}
}

func TestEnteringThePRViewKeepsAnEditedWorktreeAndSaysSo(t *testing.T) {
	r := prSweepRig(t)
	leaked := r.worktree()
	prAddOwned(t, r.repo, leaked)
	edit := filepath.Join(leaked, "f.txt")
	if err := os.WriteFile(edit, []byte("my edit"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.m.prLeave()
	msg := prMsgOf[prSweepMsg](t, r.m.prEnter())
	if msg.err == nil || !strings.HasPrefix(msg.err.Error(), "left "+leaked+": ") {
		t.Fatalf("sweep err = %v", msg.err)
	}
	if body, err := os.ReadFile(edit); err != nil || string(body) != "my edit" {
		t.Fatalf("the edit is %q, %v", body, err)
	}
	r.m.handleMsg(msg)
	if got := r.m.errBar.text; !strings.HasPrefix(got, "clearing the PR worktrees: left "+leaked+": ") || strings.Contains(got, "\n") {
		t.Fatalf("notice %q", got)
	}
}

func TestASendFromAnotherCheckoutIsRefusedRolledBackAndNeverSpawns(t *testing.T) {
	r := prSendSetup(t)
	r.comment(t, "rename this")
	r.runLane(t)
	begin := r.m.review.BeginSend()
	if begin.Requests.Send == nil {
		t.Fatalf("BeginSend sent nothing: %q", begin.Error)
	}
	req := *begin.Requests.Send
	sibling := filepath.Join(filepath.Dir(r.worktree()), "sibling-checkout")
	if err := os.MkdirAll(sibling, 0o755); err != nil {
		t.Fatal(err)
	}
	r.m.workspace.pr.review.path = sibling

	cmd, ok := r.m.prReviewSend(req)
	if !ok || cmd != nil {
		t.Fatalf("handled %t, cmd %v", ok, cmd != nil)
	}
	want := "this review is on another checkout: press esc, then ctrl+r to reopen the PR's own worktree, then send"
	if r.m.errBar.text != want || !r.m.errBar.warned() {
		t.Fatalf("notice %q (warned %t), want %q", r.m.errBar.text, r.m.errBar.warned(), want)
	}
	pr := &r.m.workspace.pr
	if pr.round.pending() || r.m.form() != nil || prHasEffect[uiquicksend.SendRequest](r.m) {
		t.Fatalf("a round, a form or a send was started: %+v", pr.round)
	}
	r.runLane(t)
	r.wantDrafts(t, "rename this")
	if got := r.m.review.SavedState(); len(got.Comments) != 1 || got.Comments[0].Round != 0 {
		t.Fatalf("the review's own drafts are %+v", got.Comments)
	}
}

func TestTheSendRootGuardComparesTextAndNeverResolvesAPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	r := prSendSetup(t)
	r.comment(t, "rename this")
	r.runLane(t)
	begin := r.m.review.BeginSend()
	if begin.Requests.Send == nil {
		t.Fatalf("BeginSend sent nothing: %q", begin.Error)
	}
	req := *begin.Requests.Send
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(req.RepoRoot, alias); err != nil {
		t.Fatal(err)
	}
	req.RepoRoot = alias

	cmd, ok := r.m.prReviewSend(req)
	if !ok || cmd != nil || !strings.Contains(r.m.errBar.text, "this review is on another checkout") {
		t.Fatalf("handled %t, cmd %v, notice %q: a symlinked spelling of the root must not be resolved", ok, cmd != nil, r.m.errBar.text)
	}
	if r.m.workspace.pr.round.pending() {
		t.Fatal("a round started for a root that is not the stored one")
	}
	r.runLane(t)
	r.wantDrafts(t, "rename this")
}

func TestAdoptingARoundNeverReplacesAMessageAlreadyWaiting(t *testing.T) {
	r := prSendSetup(t)
	r.diverted(t)
	pr := &r.m.workspace.pr
	waiting := &prAwait{name: "pr-web-101", prompt: "an accepted revive-and-send", phase: prPhaseRevive, left: prSendTicks, key: pr.round.key}
	pr.awaitingSend = map[string]*prAwait{"adopted-id": waiting}

	cmd := r.m.prRoundAdopt(store.Session{ID: "adopted-id", Name: "pr-web-101"})
	if cmd != nil || pr.awaitingSend["adopted-id"] != waiting || waiting.prompt != "an accepted revive-and-send" || waiting.done != nil {
		t.Fatalf("the waiting message was replaced: cmd %v, %+v", cmd != nil, pr.awaitingSend["adopted-id"])
	}
	want := "round not sent: pr-web-101 already has a message waiting; the comments stay as drafts"
	if r.m.errBar.text != want || !r.m.errBar.warned() {
		t.Fatalf("notice %q (warned %t), want %q", r.m.errBar.text, r.m.errBar.warned(), want)
	}
	if pr.round.pending() || prHasEffect[uiquicksend.SendRequest](r.m) {
		t.Fatalf("the round was not dropped: %+v", pr.round)
	}
	r.runLane(t)
	r.wantDrafts(t, "rename this")
}

func TestSendForAPRThatGotASessionNamesTheWayToTheDrafts(t *testing.T) {
	r := prSendSetup(t)
	r.comment(t, "rename this")
	r.runLane(t)
	r.m.workspace.pr.links = map[string]string{"acme/web#101": prLinkedID}
	r.m.prSetData()

	cmd := r.confirmSend(t)
	want := "PR 101 has a session: the comments stay as drafts; after esc, u unlinks it and ctrl+r reopens them (this changes the link)"
	if cmd != nil && prHasMsg[prSpawnReadyMsg](cmd) || r.m.errBar.text != want || r.m.base != baseReview {
		t.Fatalf("notice %q, base %v, want %q with the review open", r.m.errBar.text, r.m.base, want)
	}
	r.runLane(t)
	r.wantDrafts(t, "rename this")
}

func TestClosingAReviewKeepsAnUntrackedFileGitStatusHidesAndSaysSo(t *testing.T) {
	r := prSessionlessSetup(t)
	r.opened(t)
	prGitRun(t, r.repo, "config", "status.showUntrackedFiles", "no")
	keep := filepath.Join(r.worktree(), "scratch.txt")
	if err := os.WriteFile(keep, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}

	msg := r.closeAndClear(t)
	if msg.err == nil || !strings.HasPrefix(msg.err.Error(), "left "+r.worktree()+": ") {
		t.Fatalf("clear err = %v, want it to name the tree it left", msg.err)
	}
	if body, err := os.ReadFile(keep); err != nil || string(body) != "mine" {
		t.Fatalf("the file is %q, %v", body, err)
	}
}
