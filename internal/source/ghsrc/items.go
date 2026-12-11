package ghsrc

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"time"
)

// item is one decoded list entry, reduced to what an observation needs: a
// stable identifier, the timestamp used for ordering, a canonical body and the
// event-specific annotations.
type item struct {
	id   string
	at   time.Time
	body []byte
	meta map[string]string
}

// user is the sliver of a GitHub user we keep.
type user struct {
	Login string `json:"login"`
}

// checkRun is one check run from the rollup endpoint.
type checkRun struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	HeadSHA    string `json:"head_sha"`
}

// checkSummary is the canonical body emitted for [EventChecks].
type checkSummary struct {
	Repo       string            `json:"repo"`
	PR         int               `json:"pr"`
	State      string            `json:"state"`
	Conclusion string            `json:"conclusion"`
	HeadSHA    string            `json:"head_sha,omitempty"`
	Total      int               `json:"total"`
	Pending    int               `json:"pending"`
	Succeeded  int               `json:"succeeded"`
	Failed     int               `json:"failed"`
	Runs       []checkRunSummary `json:"runs"`
}

// checkRunSummary is one check run as it appears in a [checkSummary].
type checkRunSummary struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
}

// failing lists the conclusions that make a completed check run a failure.
// Anything else that completed — success, neutral, skipped — is treated as not
// blocking, matching how GitHub presents a green pull request.
var failing = map[string]bool{
	"failure":         true,
	"timed_out":       true,
	"cancelled":       true,
	"action_required": true,
	"startup_failure": true,
	"stale":           true,
	"":                false,
	"success":         false,
	"neutral":         false,
	"skipped":         false,
}

// rollup reduces a page of check runs to a single state.
//
// Any run still going makes the whole thing pending, because the answer is not
// in yet. Otherwise one failing run makes it a failure, and its conclusion is
// reported as the rollup's. A pull request with no check runs at all counts as
// success: there is nothing to wait for.
func rollup(repo string, pr int, runs []checkRun) checkSummary {
	sum := checkSummary{
		Repo:  repo,
		PR:    pr,
		Total: len(runs),
		Runs:  make([]checkRunSummary, 0, len(runs)),
	}
	worst := ""
	for _, r := range runs {
		if sum.HeadSHA == "" {
			sum.HeadSHA = r.HeadSHA
		}
		switch {
		case r.Status != "completed":
			sum.Pending++
		case failing[r.Conclusion]:
			sum.Failed++
			if worst == "" {
				worst = r.Conclusion
			}
		default:
			sum.Succeeded++
		}
		sum.Runs = append(sum.Runs, checkRunSummary{
			Name:       r.Name,
			Status:     r.Status,
			Conclusion: r.Conclusion,
		})
	}
	// Sorted by name so the body is stable across pages that come back in
	// a different order.
	sort.SliceStable(sum.Runs, func(i, j int) bool { return sum.Runs[i].Name < sum.Runs[j].Name })

	switch {
	case sum.Pending > 0:
		sum.State, sum.Conclusion = StatePending, ""
	case sum.Failed > 0:
		sum.State, sum.Conclusion = StateFailure, worst
	default:
		sum.State, sum.Conclusion = StateSuccess, "success"
	}
	return sum
}

// review is one submitted pull-request review.
type review struct {
	ID          int64     `json:"id"`
	User        user      `json:"user"`
	State       string    `json:"state"`
	Body        string    `json:"body"`
	HTMLURL     string    `json:"html_url"`
	CommitID    string    `json:"commit_id"`
	SubmittedAt time.Time `json:"submitted_at"`
}

func decodeReviews(data []byte) ([]item, error) {
	var list []review
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("ghsrc: decode reviews: %w", err)
	}
	items := make([]item, 0, len(list))
	for _, r := range list {
		body, err := json.Marshal(r)
		if err != nil {
			return nil, fmt.Errorf("ghsrc: encode review %d: %w", r.ID, err)
		}
		items = append(items, item{
			id:   strconv.FormatInt(r.ID, 10),
			at:   r.SubmittedAt,
			body: body,
			meta: map[string]string{
				"review_id": strconv.FormatInt(r.ID, 10),
				"state":     r.State,
				"user":      r.User.Login,
			},
		})
	}
	return items, nil
}

// comment is one issue or pull-request comment.
type comment struct {
	ID        int64     `json:"id"`
	User      user      `json:"user"`
	Body      string    `json:"body"`
	HTMLURL   string    `json:"html_url"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func decodeComments(data []byte) ([]item, error) {
	var list []comment
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("ghsrc: decode comments: %w", err)
	}
	items := make([]item, 0, len(list))
	for _, c := range list {
		body, err := json.Marshal(c)
		if err != nil {
			return nil, fmt.Errorf("ghsrc: encode comment %d: %w", c.ID, err)
		}
		items = append(items, item{
			id:   strconv.FormatInt(c.ID, 10),
			at:   c.CreatedAt,
			body: body,
			meta: map[string]string{
				"comment_id": strconv.FormatInt(c.ID, 10),
				"user":       c.User.Login,
			},
		})
	}
	return items, nil
}

// workflowRun is one Actions workflow run.
type workflowRun struct {
	ID         int64     `json:"id"`
	Name       string    `json:"name"`
	Path       string    `json:"path"`
	Status     string    `json:"status"`
	Conclusion string    `json:"conclusion"`
	RunNumber  int       `json:"run_number"`
	HeadBranch string    `json:"head_branch"`
	HeadSHA    string    `json:"head_sha"`
	HTMLURL    string    `json:"html_url"`
	Event      string    `json:"event"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// decodeRuns keeps only completed runs, and only those matching filter when
// one is set. A run that is still going is not an answer, so it is left for a
// later poll to pick up once it finishes — the seen-set means finishing does
// not depend on having observed it mid-flight.
func decodeRuns(data []byte, filter string) ([]item, error) {
	var payload struct {
		TotalCount int           `json:"total_count"`
		Runs       []workflowRun `json:"workflow_runs"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, fmt.Errorf("ghsrc: decode workflow runs: %w", err)
	}
	items := make([]item, 0, len(payload.Runs))
	for _, r := range payload.Runs {
		if r.Status != "completed" {
			continue
		}
		if filter != "" && !matchesWorkflow(r, filter) {
			continue
		}
		body, err := json.Marshal(r)
		if err != nil {
			return nil, fmt.Errorf("ghsrc: encode workflow run %d: %w", r.ID, err)
		}
		items = append(items, item{
			id:   strconv.FormatInt(r.ID, 10),
			at:   r.UpdatedAt,
			body: body,
			meta: map[string]string{
				"run_id":     strconv.FormatInt(r.ID, 10),
				"conclusion": r.Conclusion,
				"workflow":   r.Name,
				"run_number": strconv.Itoa(r.RunNumber),
				"branch":     r.HeadBranch,
			},
		})
	}
	return items, nil
}

// matchesWorkflow accepts the workflow's display name, its path or just its
// file name, so a config may say either "CI" or "ci.yml".
func matchesWorkflow(r workflowRun, filter string) bool {
	if r.Name == filter || r.Path == filter {
		return true
	}
	if i := lastSlash(r.Path); i >= 0 {
		return r.Path[i+1:] == filter
	}
	return false
}

func lastSlash(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '/' {
			return i
		}
	}
	return -1
}

// release is one repository release.
type release struct {
	ID          int64     `json:"id"`
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	Body        string    `json:"body"`
	HTMLURL     string    `json:"html_url"`
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
	CreatedAt   time.Time `json:"created_at"`
	PublishedAt time.Time `json:"published_at"`
}

func decodeReleases(data []byte) ([]item, error) {
	var list []release
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("ghsrc: decode releases: %w", err)
	}
	items := make([]item, 0, len(list))
	for _, r := range list {
		body, err := json.Marshal(r)
		if err != nil {
			return nil, fmt.Errorf("ghsrc: encode release %d: %w", r.ID, err)
		}
		at := r.PublishedAt
		if at.IsZero() {
			at = r.CreatedAt
		}
		// A draft release has no id-less identity problem, but a
		// hand-rolled API stub might omit the id; the tag is the
		// fallback identifier.
		id := strconv.FormatInt(r.ID, 10)
		if r.ID == 0 {
			id = r.TagName
		}
		items = append(items, item{
			id:   id,
			at:   at,
			body: body,
			meta: map[string]string{
				"release_id": strconv.FormatInt(r.ID, 10),
				"tag":        r.TagName,
				"name":       r.Name,
				"draft":      strconv.FormatBool(r.Draft),
				"prerelease": strconv.FormatBool(r.Prerelease),
			},
		})
	}
	return items, nil
}

// seenSet is a bounded, insertion-ordered set of item identifiers.
//
// It is the package's answer to out-of-order list endpoints: membership, not a
// timestamp watermark, decides whether an item is new, so an item that surfaces
// late is still reported. Once the set is full the oldest insertion is dropped,
// which is the only way an item can be missed.
type seenSet struct {
	limit int
	ids   map[string]struct{}
	order []string
}

func newSeenSet(limit int) *seenSet {
	return &seenSet{limit: limit, ids: make(map[string]struct{}, limit)}
}

// add records id and reports whether it was new.
func (s *seenSet) add(id string) bool {
	if _, ok := s.ids[id]; ok {
		return false
	}
	s.ids[id] = struct{}{}
	s.order = append(s.order, id)
	if len(s.order) > s.limit {
		drop := len(s.order) - s.limit
		for _, old := range s.order[:drop] {
			delete(s.ids, old)
		}
		s.order = append([]string(nil), s.order[drop:]...)
	}
	return true
}
