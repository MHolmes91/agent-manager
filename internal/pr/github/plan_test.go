package github_test

import (
	"testing"

	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/github"
)

func TestPlanMergeTable(t *testing.T) {
	queueInfo := github.RepoInfo{MergeQueue: true, DefaultBranch: "main", DefaultMergeMethod: "merge", Allowed: []string{"merge", "squash"}}
	cases := []struct {
		name       string
		info       github.RepoInfo
		base, mode string
		cfg        string
		want       github.MergePlan
		wantErr    bool
	}{
		{"queue beats config", queueInfo, "main", "", "squash", github.MergePlan{Queue: true}, false},
		{"queue with auto", queueInfo, "main", "auto", "", github.MergePlan{Queue: true, Auto: true}, false},
		{"non-default base never queues", queueInfo, "stack-1", "", "squash", github.MergePlan{Method: "squash"}, false},
		{"empty base never queues", queueInfo, "", "", "", github.MergePlan{Method: "merge"}, false},
		{"base is case sensitive", queueInfo, "Main", "", "", github.MergePlan{Method: "merge"}, false},
		{"config beats repo default", github.RepoInfo{DefaultBranch: "main", DefaultMergeMethod: "merge", Allowed: []string{"merge", "squash"}}, "main", "", "squash", github.MergePlan{Method: "squash"}, false},
		{"config is case-insensitive", github.RepoInfo{DefaultBranch: "main", DefaultMergeMethod: "merge"}, "main", "", " Rebase ", github.MergePlan{Method: "rebase"}, false},
		{"repo default", github.RepoInfo{DefaultBranch: "main", DefaultMergeMethod: "squash", Allowed: []string{"merge", "squash", "rebase"}}, "main", "default", "", github.MergePlan{Method: "squash"}, false},
		{"repo default with auto", github.RepoInfo{DefaultBranch: "main", DefaultMergeMethod: "squash"}, "main", "auto", "", github.MergePlan{Method: "squash", Auto: true}, false},
		{"single allowed", github.RepoInfo{DefaultBranch: "main", Allowed: []string{"rebase"}}, "main", "", "", github.MergePlan{Method: "rebase"}, false},
		{"none known", github.RepoInfo{}, "main", "", "", github.MergePlan{}, true},
		{"several and no default", github.RepoInfo{Allowed: []string{"merge", "squash"}}, "main", "", "", github.MergePlan{}, true},
		{"config is not a method", github.RepoInfo{DefaultMergeMethod: "squash"}, "main", "", "fast-forward", github.MergePlan{}, true},
		{"config is a flag", github.RepoInfo{DefaultMergeMethod: "squash"}, "main", "", "--admin", github.MergePlan{}, true},
		{"unknown mode", github.RepoInfo{DefaultMergeMethod: "squash"}, "main", "yolo", "", github.MergePlan{}, true},
		{"non-default base without a method does not queue", github.RepoInfo{MergeQueue: true, DefaultBranch: "main"}, "stack-1", "auto", "", github.MergePlan{}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := github.PlanMerge(tc.info, tc.base, tc.mode, tc.cfg)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v (plan %+v)", err, tc.wantErr, got)
			}
			if got != tc.want {
				t.Errorf("plan = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func domainPlanAll() []int64 {
	run := func(name, status, conclusion string, id int64) domain.CheckDetail {
		return domain.CheckDetail{Check: domain.Check{Name: name, Kind: domain.CheckRun, Conclusion: conclusion, RunID: id}, Status: status}
	}
	return domain.PlanRerunAll([]domain.CheckDetail{
		run("build", "COMPLETED", "SUCCESS", 101),
		run("lint", "COMPLETED", "FAILURE", 102),
		run("test (1)", "COMPLETED", "SUCCESS", 103),
		run("test (2)", "IN_PROGRESS", "", 103),
		run("e2e", "QUEUED", "", 104),
		run("lint again", "COMPLETED", "FAILURE", 102),
	}).Runs
}
