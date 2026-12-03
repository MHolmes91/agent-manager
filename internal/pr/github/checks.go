package github

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"runtime"
	"strings"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/exec"
)

//go:embed checks.graphql
var checksQuery string

var truncatedChecks = fmt.Sprintf("showing the first %d checks", maxChecks)

// maxNodeID bounds a GraphQL node id; GitHub's are far shorter.
const maxNodeID = 255

// CheckSet is the checks of one PR's head commit as the checks popup shows them. Head is the PR's
// head sha at the read; Warnings are GraphQL errors and the truncation warning; ResetAt is when
// GitHub's GraphQL points reset, zero when the answer did not say.
type CheckSet struct {
	Head     string
	Checks   []domain.CheckDetail
	Warnings []string
	ResetAt  time.Time
}

type rawCheckDetail struct {
	Typename    string     `json:"__typename"`
	DatabaseID  int64      `json:"databaseId"`
	Name        string     `json:"name"`
	Status      string     `json:"status"`
	Conclusion  string     `json:"conclusion"`
	StartedAt   *time.Time `json:"startedAt"`
	CompletedAt *time.Time `json:"completedAt"`
	DetailsURL  string     `json:"detailsUrl"`
	URL         string     `json:"url"`
	CheckSuite  *struct {
		WorkflowRun *struct {
			DatabaseID int64  `json:"databaseId"`
			URL        string `json:"url"`
			Workflow   *struct {
				Name string `json:"name"`
			} `json:"workflow"`
		} `json:"workflowRun"`
	} `json:"checkSuite"`
	Context   string     `json:"context"`
	State     string     `json:"state"`
	TargetURL string     `json:"targetUrl"`
	CreatedAt *time.Time `json:"createdAt"`
}

// validNodeID keeps an id one GraphQL variable value: the base64 alphabets GitHub's global ids use.
func validNodeID(id string) bool {
	if id == "" || len(id) > maxNodeID {
		return false
	}
	for _, c := range id {
		if !(c == '_' || c == '-' || c == '=' || c == '+' || c == '/' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			return false
		}
	}
	return true
}

// Checks reads the head commit's checks of the PR with this node id, in one query. The id goes in as
// a variable, never in the query text, and both it and the repo are checked before any call.
func (r *reader) Checks(ctx context.Context, repo, id string) (CheckSet, error) {
	switch {
	case !validRepo(repo):
		return CheckSet{}, fmt.Errorf("cannot read checks of %q: not owner/name", repo)
	case id == "":
		return CheckSet{}, errors.New("PR node id unknown, refresh first")
	case !validNodeID(id):
		return CheckSet{}, errors.New("PR node id is not a GitHub id, refresh first")
	}
	data, errs, err := r.graphql(ctx, "-f", "query="+checksQuery, "-f", "id="+id)
	if err != nil {
		return CheckSet{}, err
	}
	var body struct {
		Node *struct {
			HeadRefOid string `json:"headRefOid"`
			Commits    struct {
				Nodes []*struct {
					Commit struct {
						OID               string `json:"oid"`
						StatusCheckRollup *struct {
							Contexts struct {
								PageInfo pageInfo          `json:"pageInfo"`
								Nodes    []*rawCheckDetail `json:"nodes"`
							} `json:"contexts"`
						} `json:"statusCheckRollup"`
					} `json:"commit"`
				} `json:"nodes"`
			} `json:"commits"`
		} `json:"node"`
		RateLimit *struct {
			ResetAt *time.Time `json:"resetAt"`
		} `json:"rateLimit"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return CheckSet{}, fmt.Errorf("decode checks: %w", err)
	}
	if body.Node == nil {
		return CheckSet{}, fmt.Errorf("%s: PR not found", repo)
	}
	set := CheckSet{Head: body.Node.HeadRefOid, Warnings: warnTexts("", errs)}
	if rl := body.RateLimit; rl != nil && rl.ResetAt != nil {
		set.ResetAt = *rl.ResetAt
	}
	for _, n := range body.Node.Commits.Nodes {
		if n == nil || n.Commit.StatusCheckRollup == nil {
			continue
		}
		if set.Head == "" {
			set.Head = n.Commit.OID
		}
		roll := n.Commit.StatusCheckRollup.Contexts
		for _, c := range roll.Nodes {
			if c != nil {
				if d, ok := c.detail(); ok {
					set.Checks = append(set.Checks, d)
				}
			}
		}
		if roll.PageInfo.HasNextPage {
			set.Warnings = append(set.Warnings, truncatedChecks)
		}
	}
	return set, nil
}

func (c rawCheckDetail) detail() (domain.CheckDetail, bool) {
	at := func(t *time.Time) time.Time {
		if t == nil {
			return time.Time{}
		}
		return *t
	}
	switch c.Typename {
	case "CheckRun":
		d := domain.CheckDetail{
			Check:     domain.Check{Name: c.Name, Kind: domain.CheckRun, Conclusion: c.Conclusion},
			JobID:     c.DatabaseID,
			Status:    c.Status,
			StartedAt: at(c.StartedAt), CompletedAt: at(c.CompletedAt),
			URL: c.DetailsURL,
		}
		if d.URL == "" {
			d.URL = c.URL
		}
		if c.CheckSuite != nil && c.CheckSuite.WorkflowRun != nil {
			run := c.CheckSuite.WorkflowRun
			d.RunID, d.RunURL = run.DatabaseID, run.URL
			if run.Workflow != nil {
				d.Workflow = run.Workflow.Name
			}
		}
		return d, true
	case "StatusContext":
		return domain.CheckDetail{
			Check:     domain.Check{Name: c.Context, Kind: domain.StatusContext, Conclusion: c.State},
			CreatedAt: at(c.CreatedAt),
			URL:       c.TargetURL,
		}, true
	}
	return domain.CheckDetail{}, false
}

// ErrNotHTTPS is OpenURL's refusal of a URL that is not an absolute https URL.
var ErrNotHTTPS = errors.New("not an https URL")

// maxOpenURL bounds a URL handed to the opener.
const maxOpenURL = 2048

// OpenableURL reports whether OpenURL would open u: an https URL with a host and nothing that could
// turn it into an option, a second argument or a control sequence for the opener.
func OpenableURL(u string) bool {
	if len(u) > maxOpenURL || !strings.HasPrefix(strings.ToLower(u), "https://") {
		return false
	}
	if strings.ContainsFunc(u, func(r rune) bool { return r <= ' ' || r == 0x7f || r == '\\' }) {
		return false
	}
	p, err := url.Parse(u)
	return err == nil && p.Scheme == "https" && p.Host != "" && p.Opaque == ""
}

func opener() string {
	if runtime.GOOS == "darwin" {
		return "open"
	}
	return "xdg-open"
}

// OpenURL opens an https page with the system opener, never through a shell. The URL begins with
// https://, so the opener cannot read it as a flag, and it is the only argument.
func OpenURL(ctx context.Context, run exec.Runner, u string) error {
	if !OpenableURL(u) {
		return ErrNotHTTPS
	}
	_, err := run.Run(ctx, opener(), u)
	if err == nil {
		return nil
	}
	return failText("", err)
}
