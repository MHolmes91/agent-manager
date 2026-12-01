package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/pr/prdiff"
)

type recordingMailbox struct{ calls []string }

func (m *recordingMailbox) ReviewRepo(sessionID, target string) (string, error) {
	m.calls = append(m.calls, "repo "+sessionID)
	return "", nil
}

func (m *recordingMailbox) ReviewBase(sessionID, _, ref string) (string, error) {
	m.calls = append(m.calls, "base "+sessionID+" "+ref)
	return "", nil
}

func (m *recordingMailbox) ReviewScope(sessionID, scope string) (string, error) {
	m.calls = append(m.calls, "scope "+sessionID+" "+scope)
	return "", nil
}

func TestPRDiffUsageErrors(t *testing.T) {
	cases := map[string][]string{
		"no operand":   {},
		"zero":         {"0"},
		"negative":     {"-1"},
		"not a number": {"abc"},
		"non-hex last": {"12", "--last", "xyz1234"},
		"short last":   {"12", "--last", "abc12"},
	}
	for label, args := range cases {
		err := runPRDiff(&bytes.Buffer{}, prdiff.Deps{}, args, "abcd1234", t.TempDir())
		if err == nil || !strings.HasPrefix(err.Error(), "usage: agent-manager pr diff") {
			t.Errorf("%s: err = %v", label, err)
		}
	}
}

func prGit(t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestPRDiffCallsReview(t *testing.T) {
	root := t.TempDir()
	prGit(t, root, "init", "-q", "-b", "main")
	commit := func(content string) string {
		if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		prGit(t, root, "add", "-A")
		prGit(t, root, "commit", "-q", "-m", content)
		return prGit(t, root, "rev-parse", "HEAD")
	}
	last := commit("a")
	head := commit("b")

	var gotNumber int
	mailbox := &recordingMailbox{}
	deps := prdiff.Deps{
		Info: func(_ context.Context, _ string, number int) (prdiff.Info, error) {
			gotNumber = number
			return prdiff.Info{BaseBranch: "main", HeadSHA: head}, nil
		},
		Fetch: func(_ context.Context, repoRoot string, number int, _ string) (prdiff.Refs, error) {
			refs := prdiff.Refs{Head: fmt.Sprintf("refs/am-pr/%d/head", number), Base: fmt.Sprintf("refs/am-pr/%d/base", number)}
			prGit(t, repoRoot, "update-ref", refs.Head, head)
			prGit(t, repoRoot, "update-ref", refs.Base, last)
			return refs, nil
		},
		Mailbox: mailbox,
	}

	out := &bytes.Buffer{}
	if err := runPRDiff(out, deps, []string{"12", "--last", last}, "abcd1234", root); err != nil {
		t.Fatalf("runPRDiff: %v", err)
	}
	if gotNumber != 12 {
		t.Fatalf("number = %d, want 12", gotNumber)
	}
	if want := "since your last review at " + last[:7]; !strings.Contains(out.String(), want) {
		t.Fatalf("output = %q, want %q", out.String(), want)
	}
	if len(mailbox.calls) != 3 || mailbox.calls[2] != "scope abcd1234 branch" {
		t.Fatalf("mailbox calls = %q", mailbox.calls)
	}
}

func TestHelpListsPR(t *testing.T) {
	if got := Help("test", false); !strings.Contains(got, "agent-manager pr diff <number> [--last <sha>]") {
		t.Fatalf("help lacks pr diff:\n%s", got)
	}
}
