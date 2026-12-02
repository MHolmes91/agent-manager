package github

import "time"

type pageInfo struct {
	HasNextPage bool   `json:"hasNextPage"`
	EndCursor   string `json:"endCursor"`
}

type conn[T any] struct {
	PageInfo pageInfo `json:"pageInfo"`
	Nodes    []T      `json:"nodes"`
}

type rawActor struct {
	Typename string `json:"__typename"`
	Login    string `json:"login"`
}

type rawReview struct {
	Author      *rawActor  `json:"author"`
	State       string     `json:"state"`
	SubmittedAt *time.Time `json:"submittedAt"`
	Body        string     `json:"body"`
	Commit      *struct {
		OID string `json:"oid"`
	} `json:"commit"`
	Comments *struct {
		TotalCount int `json:"totalCount"`
	} `json:"comments"`
}

type rawComment struct {
	Author    *rawActor `json:"author"`
	CreatedAt time.Time `json:"createdAt"`
}

type rawThread struct {
	ID         string           `json:"id"`
	IsResolved bool             `json:"isResolved"`
	IsOutdated bool             `json:"isOutdated"`
	Comments   conn[rawComment] `json:"comments"`
}

type rawCommit struct {
	Commit struct {
		OID           string    `json:"oid"`
		CommittedDate time.Time `json:"committedDate"`
		Parents       struct {
			TotalCount int `json:"totalCount"`
		} `json:"parents"`
	} `json:"commit"`
}

type rawForcePush struct {
	CreatedAt time.Time `json:"createdAt"`
}

type rawRequest struct {
	RequestedReviewer *struct {
		Typename     string `json:"__typename"`
		Login        string `json:"login"`
		Slug         string `json:"slug"`
		Organization *struct {
			Login string `json:"login"`
		} `json:"organization"`
	} `json:"requestedReviewer"`
}

type rawContext struct {
	Typename   string `json:"__typename"`
	Name       string `json:"name"`
	Conclusion string `json:"conclusion"`
	CheckSuite *struct {
		WorkflowRun *struct {
			DatabaseID int64 `json:"databaseId"`
		} `json:"workflowRun"`
	} `json:"checkSuite"`
	Context string `json:"context"`
	State   string `json:"state"`
}

// maxChecks is the contexts page size in pr.graphql; checks have no follow-up page.
const maxChecks = 100

type rawPR struct {
	ID               string    `json:"id"`
	Number           int       `json:"number"`
	Title            string    `json:"title"`
	URL              string    `json:"url"`
	IsDraft          bool      `json:"isDraft"`
	State            string    `json:"state"`
	CreatedAt        time.Time `json:"createdAt"`
	UpdatedAt        time.Time `json:"updatedAt"`
	Additions        int       `json:"additions"`
	Deletions        int       `json:"deletions"`
	HeadRefOid       string    `json:"headRefOid"`
	BaseRefName      string    `json:"baseRefName"`
	ReviewDecision   string    `json:"reviewDecision"`
	MergeStateStatus string    `json:"mergeStateStatus"`
	IsInMergeQueue   bool      `json:"isInMergeQueue"`
	AutoMergeRequest *struct {
		EnabledAt *time.Time `json:"enabledAt"`
	} `json:"autoMergeRequest"`
	MergeQueueEntry *struct {
		Position   int    `json:"position"`
		State      string `json:"state"`
		HeadCommit *struct {
			StatusCheckRollup *struct {
				State string `json:"state"`
			} `json:"statusCheckRollup"`
		} `json:"headCommit"`
	} `json:"mergeQueueEntry"`
	Author     *rawActor `json:"author"`
	LastCommit struct {
		Nodes []struct {
			Commit struct {
				StatusCheckRollup *struct {
					State    string `json:"state"`
					Contexts struct {
						PageInfo pageInfo     `json:"pageInfo"`
						Nodes    []rawContext `json:"nodes"`
					} `json:"contexts"`
				} `json:"statusCheckRollup"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"lastCommit"`
	ReviewRequests conn[rawRequest]   `json:"reviewRequests"`
	Reviews        conn[rawReview]    `json:"reviews"`
	Comments       conn[rawComment]   `json:"comments"`
	ReviewThreads  conn[rawThread]    `json:"reviewThreads"`
	Commits        conn[rawCommit]    `json:"commits"`
	TimelineItems  conn[rawForcePush] `json:"timelineItems"`
}

type rawRepo struct {
	ViewerDefaultMergeMethod string `json:"viewerDefaultMergeMethod"`
	MergeCommitAllowed       bool   `json:"mergeCommitAllowed"`
	SquashMergeAllowed       bool   `json:"squashMergeAllowed"`
	RebaseMergeAllowed       bool   `json:"rebaseMergeAllowed"`
	MergeQueue               *struct {
		ID string `json:"id"`
	} `json:"mergeQueue"`
	DefaultBranchRef *struct {
		Name string `json:"name"`
	} `json:"defaultBranchRef"`
}
