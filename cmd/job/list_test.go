package job

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alecthomas/kong"
	"github.com/buildkite/cli/v3/internal/config"
	bkGraphQL "github.com/buildkite/cli/v3/internal/graphql"
	"github.com/buildkite/cli/v3/internal/pipeline"
	"github.com/buildkite/cli/v3/pkg/cmd/factory"
	"github.com/buildkite/cli/v3/pkg/output"
	buildkite "github.com/buildkite/go-buildkite/v5"
	git "github.com/go-git/go-git/v5"
	gitconfig "github.com/go-git/go-git/v5/config"
	"github.com/spf13/afero"
)

func TestJobListKeyFilterFlags(t *testing.T) {
	var cmd ListCmd
	parser, err := kong.New(&cmd, kong.Vars{"output_default_format": ""})
	if err != nil {
		t.Fatalf("kong.New() error = %v", err)
	}
	if _, err := parser.Parse([]string{"--build", "429", "--step-key", "test", "--group-key", "verification"}); err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	if cmd.StepKey != "test" {
		t.Fatalf("StepKey = %q, want test", cmd.StepKey)
	}
	if cmd.GroupKey != "verification" {
		t.Fatalf("GroupKey = %q, want verification", cmd.GroupKey)
	}
	for _, want := range []string{"--step-key", "--group-key", "Server-side filters"} {
		if !strings.Contains(cmd.Help(), want) {
			t.Fatalf("Help() does not contain %q", want)
		}
	}
}

func TestFetchJobListByBuildUsesJobsEndpoint(t *testing.T) {
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method != http.MethodGet {
			t.Fatalf("method = %s, want GET", r.Method)
		}
		if r.URL.Path != "/v2/organizations/test-org/pipelines/my-app/builds/429/jobs" {
			t.Fatalf("path = %s, want dedicated jobs endpoint", r.URL.Path)
		}
		if got := r.URL.Query()["state[]"]; fmt.Sprint(got) != "[failed timed_out]" {
			t.Fatalf("state[] = %v, want repeated failed and timed_out values", got)
		}
		if got := r.URL.Query().Get("include_retried_jobs"); got != "false" {
			t.Fatalf("include_retried_jobs = %q, want false", got)
		}
		if got := r.URL.Query().Get("step_key"); got != "test" {
			t.Fatalf("step_key = %q, want test", got)
		}
		if got := r.URL.Query().Get("group_key"); got != "verification" {
			t.Fatalf("group_key = %q, want verification", got)
		}
		if got := r.URL.Query().Get("per_page"); got != "20" {
			t.Fatalf("per_page = %q, want 20", got)
		}

		writeJobsPage(t, w, []buildkite.Job{{ID: "job-1", State: "failed"}}, "")
	}))
	t.Cleanup(server.Close)

	f := newJobListTestFactory(t, server.URL, nil)
	opts := jobListOptions{
		pipeline: "my-app",
		build:    "429",
		stepKey:  "test",
		groupKey: "verification",
		state:    []string{"failed", "timed_out"},
		limit:    20,
	}
	listOpts, err := jobListOptionsFromFlags(&opts)
	if err != nil {
		t.Fatalf("jobListOptionsFromFlags() error = %v", err)
	}

	jobs, resolvedPipeline, _, err := fetchJobList(context.Background(), f, "test-org", opts, listOpts)
	if err != nil {
		t.Fatalf("fetchJobList() error = %v", err)
	}
	if requests != 1 {
		t.Fatalf("requests = %d, want 1", requests)
	}
	if resolvedPipeline == nil || resolvedPipeline.Org != "test-org" || resolvedPipeline.Name != "my-app" {
		t.Fatalf("resolved pipeline = %#v", resolvedPipeline)
	}
	if len(jobs) != 1 || jobs[0].ID != "job-1" {
		t.Fatalf("jobs = %#v", jobs)
	}
}

func TestFetchJobsByBuildCursorPaginationAndLimits(t *testing.T) {
	tests := []struct {
		name           string
		totalJobs      int
		opts           jobListOptions
		fetchAll       bool
		wantJobs       int
		wantPageSizes  []int
		wantPageStarts []int
	}{
		{
			name:           "limit 20 requests and emits at most 20",
			totalJobs:      250,
			opts:           jobListOptions{limit: 20},
			wantJobs:       20,
			wantPageSizes:  []int{20},
			wantPageStarts: []int{0},
		},
		{
			name:           "limit 150 follows the next cursor",
			totalJobs:      250,
			opts:           jobListOptions{limit: 150},
			wantJobs:       150,
			wantPageSizes:  []int{100, 50},
			wantPageStarts: []int{0, 100},
		},
		{
			name:           "no limit follows every cursor",
			totalJobs:      205,
			opts:           jobListOptions{noLimit: true},
			fetchAll:       true,
			wantJobs:       205,
			wantPageSizes:  []int{100, 100, 100},
			wantPageStarts: []int{0, 100, 200},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var pageSizes []int
			var pageStarts []int
			var server *httptest.Server
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				perPage, err := strconv.Atoi(r.URL.Query().Get("per_page"))
				if err != nil {
					t.Fatalf("invalid per_page: %v", err)
				}
				if perPage > pageSize {
					t.Fatalf("per_page = %d, exceeds %d", perPage, pageSize)
				}
				start := 0
				if after := r.URL.Query().Get("after"); after != "" {
					start, err = strconv.Atoi(after)
					if err != nil {
						t.Fatalf("invalid after cursor: %v", err)
					}
				}
				pageSizes = append(pageSizes, perPage)
				pageStarts = append(pageStarts, start)
				if got := r.URL.Query().Get("step_key"); got != "test" {
					t.Fatalf("step_key = %q, want test on every page", got)
				}
				if got := r.URL.Query().Get("group_key"); got != "verification" {
					t.Fatalf("group_key = %q, want verification on every page", got)
				}

				end := min(start+perPage, tt.totalJobs)
				jobs := make([]buildkite.Job, 0, end-start)
				for i := start; i < end; i++ {
					jobs = append(jobs, buildkite.Job{ID: fmt.Sprintf("job-%03d", i)})
				}
				next := ""
				if end < tt.totalJobs {
					next = fmt.Sprintf("%s%s?after=%d&per_page=%d", server.URL, r.URL.Path, end, perPage)
				}
				writeJobsPage(t, w, jobs, next)
			}))
			t.Cleanup(server.Close)

			f := newJobListTestFactory(t, server.URL, nil)
			tt.opts.stepKey = "test"
			tt.opts.groupKey = "verification"
			jobs, err := fetchJobsByBuild(context.Background(), f.RestAPIClient, "test-org", "my-app", "429", tt.opts, tt.fetchAll)
			if err != nil {
				t.Fatalf("fetchJobsByBuild() error = %v", err)
			}
			if len(jobs) != tt.wantJobs {
				t.Fatalf("jobs = %d, want %d", len(jobs), tt.wantJobs)
			}
			if fmt.Sprint(pageSizes) != fmt.Sprint(tt.wantPageSizes) {
				t.Fatalf("page sizes = %v, want %v", pageSizes, tt.wantPageSizes)
			}
			if fmt.Sprint(pageStarts) != fmt.Sprint(tt.wantPageStarts) {
				t.Fatalf("page starts = %v, want %v", pageStarts, tt.wantPageStarts)
			}
		})
	}
}

func TestBuildJobListFetchesAllPagesBeforeClientFilteringAndOrdering(t *testing.T) {
	started := time.Now().Add(-30 * time.Minute)
	firstPage := []buildkite.Job{
		{ID: "wrong-queue", State: "failed", ClusterQueueID: "other-queue-id", StartedAt: &buildkite.Timestamp{Time: started}, FinishedAt: &buildkite.Timestamp{Time: started.Add(20 * time.Minute)}},
	}
	secondPage := []buildkite.Job{
		{ID: "short", State: "failed", ClusterQueueID: "test-queue-id", StartedAt: &buildkite.Timestamp{Time: started}, FinishedAt: &buildkite.Timestamp{Time: started.Add(2 * time.Minute)}},
		{ID: "long", State: "failed", ClusterQueueID: "test-queue-id", StartedAt: &buildkite.Timestamp{Time: started}, FinishedAt: &buildkite.Timestamp{Time: started.Add(15 * time.Minute)}},
	}

	var restRequests int
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveClusterLookup(w, r, "test") {
			return
		}

		restRequests++
		if restRequests == 1 {
			writeJobsPage(t, w, firstPage, server.URL+r.URL.Path+"?after=next&per_page=100")
			return
		}
		writeJobsPage(t, w, secondPage, "")
	}))
	t.Cleanup(server.Close)

	f := newJobListTestFactory(t, server.URL, nil)
	opts := jobListOptions{pipeline: "my-app", build: "429", queue: "test", duration: ">1m", orderBy: "duration", limit: 1}
	listOpts, err := jobListOptionsFromFlags(&opts)
	if err != nil {
		t.Fatalf("jobListOptionsFromFlags() error = %v", err)
	}
	jobs, _, queueIDs, err := fetchJobList(context.Background(), f, "test-org", opts, listOpts)
	if err != nil {
		t.Fatalf("fetchJobList() error = %v", err)
	}
	jobs, err = applyClientSideFilters(jobs, opts, queueIDs)
	if err != nil {
		t.Fatalf("applyClientSideFilters() error = %v", err)
	}
	jobs = sortJobs(jobs, opts.orderBy)
	if len(jobs) > opts.limit {
		jobs = jobs[:opts.limit]
	}

	if restRequests != 2 {
		t.Fatalf("REST requests = %d, want all 2 pages", restRequests)
	}
	if len(jobs) != 1 || jobs[0].ID != "long" {
		t.Fatalf("jobs = %#v, want longest matching job", jobs)
	}
}

func TestLookupQueuesPagesClustersAndQueues(t *testing.T) {
	// Two pages of clusters and two pages of queues per cluster. The key
	// matches regardless of case, and only matching queues come back.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		next := func() {
			w.Header().Set("Link", `<`+r.URL.Path+`?page=2&per_page=100>; rel="next"`)
		}
		page2 := r.URL.Query().Get("page") == "2"
		switch r.URL.Path {
		case "/v2/organizations/test-org/clusters":
			if !page2 {
				next()
				_, _ = w.Write([]byte(`[{"id":"c1","name":"One"}]`))
				return
			}
			_, _ = w.Write([]byte(`[{"id":"c2","name":"Two"}]`))
		case "/v2/organizations/test-org/clusters/c1/queues", "/v2/organizations/test-org/clusters/c2/queues":
			cluster := strings.Split(r.URL.Path, "/")[5]
			if !page2 {
				next()
				_, _ = w.Write([]byte(`[{"id":"` + cluster + `-other","key":"other"}]`))
				return
			}
			_, _ = w.Write([]byte(`[{"id":"` + cluster + `-deploy","graphql_id":"gql-` + cluster + `","key":"Deploy"}]`))
		default:
			t.Errorf("unexpected request %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	f := newJobListTestFactory(t, server.URL, nil)
	queues, err := lookupQueues(context.Background(), f.RestAPIClient, "test-org", "deploy")
	if err != nil {
		t.Fatalf("lookupQueues() error = %v", err)
	}

	var got []string
	for _, q := range queues {
		got = append(got, q.ID+"/"+q.GraphQLID)
	}
	sort.Strings(got)
	if fmt.Sprint(got) != "[c1-deploy/gql-c1 c2-deploy/gql-c2]" {
		t.Fatalf("queues = %v, want the deploy queue from both clusters", got)
	}
}

func TestResolveJobListPipeline(t *testing.T) {
	t.Run("from pipeline flag", func(t *testing.T) {
		f := newJobListTestFactory(t, "http://127.0.0.1", nil)
		got, err := resolveJobListPipeline(context.Background(), f, "other-org/my-app")
		if err != nil {
			t.Fatalf("resolveJobListPipeline() error = %v", err)
		}
		if got.Org != "other-org" || got.Name != "my-app" {
			t.Fatalf("pipeline = %#v", got)
		}
	})

	t.Run("from config", func(t *testing.T) {
		f := newJobListTestFactory(t, "http://127.0.0.1", nil)
		if err := f.Config.SetPreferredPipelines([]pipeline.Pipeline{{Org: "test-org", Name: "configured-app"}}); err != nil {
			t.Fatalf("SetPreferredPipelines() error = %v", err)
		}
		got, err := resolveJobListPipeline(context.Background(), f, "")
		if err != nil {
			t.Fatalf("resolveJobListPipeline() error = %v", err)
		}
		if got.Org != "test-org" || got.Name != "configured-app" {
			t.Fatalf("pipeline = %#v", got)
		}
	})

	t.Run("from repository", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v2/organizations/test-org/pipelines" {
				t.Fatalf("path = %s, want pipelines endpoint", r.URL.Path)
			}
			_, _ = w.Write([]byte(`[{"slug":"repo-app","repository":"git@github.com:buildkite/cli.git"}]`))
		}))
		t.Cleanup(server.Close)

		f := newJobListTestFactory(t, server.URL, jobListTestRepository(t, "https://github.com/buildkite/cli.git"))
		got, err := resolveJobListPipeline(context.Background(), f, "")
		if err != nil {
			t.Fatalf("resolveJobListPipeline() error = %v", err)
		}
		if got.Org != "test-org" || got.Name != "repo-app" {
			t.Fatalf("pipeline = %#v", got)
		}
	})

	t.Run("missing pipeline context", func(t *testing.T) {
		t.Chdir(t.TempDir())
		f := newJobListTestFactory(t, "http://127.0.0.1", nil)
		_, err := resolveJobListPipeline(context.Background(), f, "")
		if err == nil || !strings.Contains(err.Error(), "--build requires a pipeline") || !strings.Contains(err.Error(), "--pipeline") {
			t.Fatalf("error = %v, want useful pipeline guidance", err)
		}
	})
}

func TestFetchJobListWithoutBuildRetainsCrossBuildEndpoint(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/organizations/test-org/builds" {
			t.Fatalf("path = %s, want cross-build endpoint", r.URL.Path)
		}
		_, _ = w.Write([]byte(`[{"jobs":[{"id":"cross-build-job"}]}]`))
	}))
	t.Cleanup(server.Close)

	f := newJobListTestFactory(t, server.URL, nil)
	opts := jobListOptions{limit: 100}
	listOpts, err := jobListOptionsFromFlags(&opts)
	if err != nil {
		t.Fatalf("jobListOptionsFromFlags() error = %v", err)
	}
	jobs, resolvedPipeline, _, err := fetchJobList(context.Background(), f, "test-org", opts, listOpts)
	if err != nil {
		t.Fatalf("fetchJobList() error = %v", err)
	}
	if resolvedPipeline != nil {
		t.Fatalf("resolved pipeline = %#v, want nil for cross-build path", resolvedPipeline)
	}
	if len(jobs) != 1 || jobs[0].ID != "cross-build-job" {
		t.Fatalf("jobs = %#v", jobs)
	}
}

func TestJobListOptionsRejectBuildWithBuildTimeFilters(t *testing.T) {
	tests := []jobListOptions{
		{build: "429", since: "1h"},
		{build: "429", until: "30m"},
	}

	for _, opts := range tests {
		_, err := jobListOptionsFromFlags(&opts)
		if err == nil || !strings.Contains(err.Error(), "cannot be used with --build") {
			t.Fatalf("jobListOptionsFromFlags(%+v) error = %v, want incompatible flags error", opts, err)
		}
	}
}

func TestJobListOptionsRequireBuildForKeyFilters(t *testing.T) {
	tests := []jobListOptions{
		{stepKey: "test"},
		{groupKey: "verification"},
		{stepKey: "test", groupKey: "verification"},
	}

	for _, opts := range tests {
		_, err := jobListOptionsFromFlags(&opts)
		if err == nil || !strings.Contains(err.Error(), "require --build") {
			t.Fatalf("jobListOptionsFromFlags(%+v) error = %v, want build requirement", opts, err)
		}
	}
}

func TestDisplayJobsOutputCompatibility(t *testing.T) {
	job := buildkite.Job{ID: "job-1", State: "failed", Label: "Test", WebURL: "https://buildkite.com/example#job-1"}

	tests := []struct {
		name   string
		format output.Format
		want   []string
	}{
		{name: "text", format: output.FormatText, want: []string{"STATE", "failed", "Test", job.WebURL}},
		{name: "json", format: output.FormatJSON, want: []string{`"id": "job-1"`, `"state": "failed"`}},
		{name: "yaml", format: output.FormatYAML, want: []string{"id: job-1", "state: failed"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := displayJobs([]buildkite.Job{job}, tt.format, &buf); err != nil {
				t.Fatalf("displayJobs() error = %v", err)
			}
			for _, want := range tt.want {
				if !strings.Contains(buf.String(), want) {
					t.Fatalf("output does not contain %q:\n%s", want, buf.String())
				}
			}
		})
	}
}

func newJobListTestFactory(t *testing.T, serverURL string, repo *git.Repository) *factory.Factory {
	t.Helper()
	client, err := buildkite.NewOpts(buildkite.WithBaseURL(serverURL))
	if err != nil {
		t.Fatalf("new Buildkite client: %v", err)
	}
	conf := config.New(afero.NewMemMapFs(), nil)
	if err := conf.SelectOrganization("test-org", true); err != nil {
		t.Fatalf("SelectOrganization() error = %v", err)
	}
	return &factory.Factory{
		Config:        conf,
		GitRepository: repo,
		RestAPIClient: client,
		Quiet:         true,
		NoInput:       true,
	}
}

func jobListTestRepository(t *testing.T, remoteURL string) *git.Repository {
	t.Helper()
	repo, err := git.PlainInit(t.TempDir(), false)
	if err != nil {
		t.Fatalf("init repository: %v", err)
	}
	if _, err := repo.CreateRemote(&gitconfig.RemoteConfig{Name: "origin", URLs: []string{remoteURL}}); err != nil {
		t.Fatalf("create remote: %v", err)
	}
	return repo
}

func writeJobsPage(t *testing.T, w http.ResponseWriter, jobs []buildkite.Job, next string) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(buildkite.JobsList{
		Items: jobs,
		Links: buildkite.JobsListLinks{Next: buildkite.JobsListLink(next)},
	}); err != nil {
		t.Fatalf("encode jobs page: %v", err)
	}
}

func TestDisplayJobs_EmptyJSON(t *testing.T) {
	var buf bytes.Buffer
	err := displayJobs([]buildkite.Job{}, output.FormatJSON, &buf)
	if err != nil {
		t.Fatalf("displayJobs failed: %v", err)
	}

	got := strings.TrimSpace(buf.String())
	if got != "[]" {
		t.Errorf("Expected empty JSON array '[]', got %q", got)
	}
}

func TestDisplayJobs_EmptyYAML(t *testing.T) {
	var buf bytes.Buffer
	err := displayJobs([]buildkite.Job{}, output.FormatYAML, &buf)
	if err != nil {
		t.Fatalf("displayJobs failed: %v", err)
	}

	got := strings.TrimSpace(buf.String())
	if got != "[]" {
		t.Errorf("Expected empty YAML array '[]', got %q", got)
	}
}

func TestFilterJobs(t *testing.T) {
	now := time.Now()
	jobs := []buildkite.Job{
		{
			ID:              "job-1",
			State:           "running",
			AgentQueryRules: []string{"queue=test-queue"},
			StartedAt:       &buildkite.Timestamp{Time: now.Add(-5 * time.Minute)},
			FinishedAt:      &buildkite.Timestamp{Time: now.Add(-4 * time.Minute)}, // 1 minute
		},
		{
			ID:              "job-2",
			State:           "passed",
			AgentQueryRules: []string{"queue=other-queue"},
			StartedAt:       &buildkite.Timestamp{Time: now.Add(-30 * time.Minute)},
			FinishedAt:      &buildkite.Timestamp{Time: now.Add(-10 * time.Minute)}, // 20 minutes
		},
	}

	opts := jobListOptions{duration: ">10m"}
	filtered, err := applyClientSideFilters(jobs, opts, nil)
	if err != nil {
		t.Fatalf("applyClientSideFilters failed: %v", err)
	}

	if len(filtered) != 1 {
		t.Errorf("Expected 1 job >= 10m, got %d", len(filtered))
	}

	opts = jobListOptions{queue: "test-queue"}
	filtered, err = applyClientSideFilters(jobs, opts, nil)
	if err != nil {
		t.Fatalf("applyClientSideFilters failed: %v", err)
	}

	if len(filtered) != 1 {
		t.Errorf("Expected 1 job with 'test-queue', got %d", len(filtered))
	}
}

func TestFilterJobsByDurationOperator(t *testing.T) {
	now := time.Now()
	finishedJob := func(id string, d time.Duration) buildkite.Job {
		return buildkite.Job{
			ID:         id,
			StartedAt:  &buildkite.Timestamp{Time: now.Add(-d)},
			FinishedAt: &buildkite.Timestamp{Time: now},
		}
	}
	jobs := []buildkite.Job{
		finishedJob("5m", 5*time.Minute),
		finishedJob("10m", 10*time.Minute),
		finishedJob("20m", 20*time.Minute),
	}

	tests := []struct {
		duration string
		want     []string
	}{
		{">10m", []string{"20m"}},
		{">=10m", []string{"10m", "20m"}},
		{"<10m", []string{"5m"}},
		{"<=10m", []string{"5m", "10m"}},
		{"10m", []string{"10m", "20m"}},
	}

	for _, tt := range tests {
		t.Run(tt.duration, func(t *testing.T) {
			filtered, err := applyClientSideFilters(jobs, jobListOptions{duration: tt.duration}, nil)
			if err != nil {
				t.Fatalf("applyClientSideFilters(%q) failed: %v", tt.duration, err)
			}

			got := make([]string, len(filtered))
			for i, job := range filtered {
				got[i] = job.ID
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("applyClientSideFilters(%q) = %v, want %v", tt.duration, got, tt.want)
			}
		})
	}
}

func TestFilterJobsByQueueMatchesWholeQueueName(t *testing.T) {
	jobs := []buildkite.Job{
		{ID: "test", AgentQueryRules: []string{"queue=test"}},
		{ID: "test-arm64", AgentQueryRules: []string{"queue=test-arm64"}},
		{ID: "mytest", AgentQueryRules: []string{"myqueue=test"}},
		{ID: "agent-test", Agent: buildkite.Agent{Metadata: []string{"queue=TEST"}}},
		{ID: "agent-testing", Agent: buildkite.Agent{Metadata: []string{"queue=testing"}}},
	}

	filtered, err := applyClientSideFilters(jobs, jobListOptions{queue: "test"}, nil)
	if err != nil {
		t.Fatalf("applyClientSideFilters failed: %v", err)
	}

	got := make([]string, len(filtered))
	for i, job := range filtered {
		got[i] = job.ID
	}
	if want := []string{"test", "agent-test"}; !slices.Equal(got, want) {
		t.Errorf("applyClientSideFilters(queue=test) = %v, want %v", got, want)
	}
}

func TestGraphQLStatesFor(t *testing.T) {
	tests := []struct {
		name      string
		states    []string
		want      []string
		wantExact bool
	}{
		{name: "empty", states: nil, want: nil, wantExact: true},
		{name: "running", states: []string{"running"}, want: []string{"RUNNING"}, wantExact: true},
		{name: "mixed case", states: []string{"ScHeDuLeD"}, want: []string{"SCHEDULED"}, wantExact: true},
		{name: "distinct states are not collapsed", states: []string{"assigned", "accepted"}, want: []string{"ASSIGNED", "ACCEPTED"}, wantExact: true},
		{name: "states with no generated constant still map", states: []string{"platform_limited"}, want: []string{"PLATFORM_LIMITED"}, wantExact: true},
		{name: "passed narrows to finished", states: []string{"passed"}, want: []string{"FINISHED"}, wantExact: false},
		{name: "failed narrows to finished", states: []string{"failed"}, want: []string{"FINISHED"}, wantExact: false},
		{name: "passed and failed dedupe", states: []string{"passed", "failed"}, want: []string{"FINISHED"}, wantExact: false},
		{name: "one inexact state taints the set", states: []string{"running", "passed"}, want: []string{"RUNNING", "FINISHED"}, wantExact: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, exact := graphQLStatesFor(tt.states)
			if fmt.Sprint(got) != fmt.Sprint(tt.want) {
				t.Fatalf("states = %v, want %v", got, tt.want)
			}
			if exact != tt.wantExact {
				t.Fatalf("exact = %v, want %v", exact, tt.wantExact)
			}
		})
	}
}

func TestMapGraphQLStateKeepsDistinctStates(t *testing.T) {
	tests := []struct {
		graphqlState string
		exitStatus   string
		want         string
	}{
		{graphqlState: "RUNNING", want: "running"},
		{graphqlState: "SCHEDULED", want: "scheduled"},
		{graphqlState: "ASSIGNED", want: "assigned"},
		{graphqlState: "ACCEPTED", want: "accepted"},
		{graphqlState: "CANCELING", want: "canceling"},
		{graphqlState: "CANCELED", want: "canceled"},
		{graphqlState: "TIMING_OUT", want: "timing_out"},
		{graphqlState: "TIMED_OUT", want: "timed_out"},
		{graphqlState: "FINISHED", exitStatus: "0", want: "passed"},
		{graphqlState: "FINISHED", exitStatus: "1", want: "failed"},
		{graphqlState: "FINISHED", want: "failed"},
	}

	for _, tt := range tests {
		t.Run(tt.graphqlState+"/"+tt.exitStatus, func(t *testing.T) {
			if got := mapGraphQLState(tt.graphqlState, tt.exitStatus); got != tt.want {
				t.Fatalf("mapGraphQLState(%q, %q) = %q, want %q", tt.graphqlState, tt.exitStatus, got, tt.want)
			}
		})
	}
}

// serveClusterLookup answers the REST cluster and queue lookup with one
// cluster holding one queue with the given key. It reports whether it
// handled the request.
func serveClusterLookup(w http.ResponseWriter, r *http.Request, queueKey string) bool {
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/v2/organizations/test-org/clusters":
		_, _ = w.Write([]byte(`[{"id":"cluster-uuid","graphql_id":"cluster-graphql-id","name":"Test"}]`))
	case "/v2/organizations/test-org/clusters/cluster-uuid/queues":
		_, _ = w.Write([]byte(`[{"id":"test-queue-id","graphql_id":"test-queue-graphql-id","key":"` + queueKey + `"}]`))
	default:
		return false
	}
	return true
}

// jobListGraphQLServer serves the cluster/queue lookup plus one page of jobs,
// recording the variables each job query was called with.
func jobListGraphQLServer(t *testing.T, jobs string, calls *[]map[string]any) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveClusterLookup(w, r, "packages-on-origin") {
			return
		}
		var request struct {
			OperationName string         `json:"operationName"`
			Variables     map[string]any `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatalf("decode GraphQL request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		switch request.OperationName {
		case "ListJobsByQueue", "ListJobsByAgentQueryRules":
			*calls = append(*calls, request.Variables)
			_, _ = w.Write([]byte(`{"data":{"organization":{"jobs":{"edges":` + jobs + `,"pageInfo":{"hasNextPage":false}}}}}`))
		default:
			t.Fatalf("unexpected GraphQL operation %q", request.OperationName)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestQueueJobListOutputsPublicUUID(t *testing.T) {
	const uuid = "0190046e-e199-453b-a302-a21a4d649d31"
	const agentUUID = "0198d108-a532-4a62-9bd7-b2e744bf5c45"
	for _, queue := range []string{"packages-on-origin", "unclustered-queue"} {
		t.Run(queue, func(t *testing.T) {
			var calls []map[string]any
			page := `[{"node":{"__typename":"JobTypeCommand","id":"graphql-node-id","uuid":"` + uuid + `","state":"RUNNING","agent":{"id":"graphql-agent-id","uuid":"` + agentUUID + `","name":"test-agent"}}}]`
			server := jobListGraphQLServer(t, page, &calls)
			f := newJobListTestFactory(t, server.URL, nil)
			f.GraphQLClient = bkGraphQL.NewClient(server.URL, server.Client())

			jobs, err := fetchJobsWithQueueFilter(context.Background(), f, "test-org", jobListOptions{queue: queue, limit: 1})
			if err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			if err := displayJobs(jobs, output.FormatJSON, &buf); err != nil {
				t.Fatal(err)
			}
			var result []struct {
				ID    string `json:"id"`
				Agent struct {
					ID string `json:"id"`
				} `json:"agent"`
			}
			if err := json.Unmarshal(buf.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if len(result) != 1 || result[0].ID != uuid {
				t.Fatalf("JSON jobs = %s, want one job with public UUID %s", buf.String(), uuid)
			}
			if result[0].Agent.ID != agentUUID {
				t.Fatalf("agent ID = %q, want public UUID %s", result[0].Agent.ID, agentUUID)
			}
		})
	}
}

func TestQueueJobListKeepsNonCommandJobsAsUnknown(t *testing.T) {
	// The jobs connection also returns block, wait and trigger jobs, which
	// carry no command fields.
	for _, queue := range []string{"packages-on-origin", "unclustered-queue"} {
		t.Run(queue, func(t *testing.T) {
			var calls []map[string]any
			page := `[{"node":{"__typename":"JobTypeBlock"}},{"node":{"__typename":"JobTypeCommand","uuid":"uuid-1","state":"FINISHED","exitStatus":"0","command":"make"}}]`
			server := jobListGraphQLServer(t, page, &calls)
			f := newJobListTestFactory(t, server.URL, nil)
			f.GraphQLClient = bkGraphQL.NewClient(server.URL, server.Client())

			jobs, err := fetchJobsWithQueueFilter(context.Background(), f, "test-org", jobListOptions{queue: queue, limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			if len(jobs) != 2 || jobs[0].ID != "unknown" || jobs[0].State != "unknown" {
				t.Fatalf("jobs = %#v, want an unknown row first", jobs)
			}
			if jobs[1].ID != "uuid-1" || jobs[1].State != "passed" || jobs[1].Command != "make" {
				t.Fatalf("command job = %#v, want uuid-1, passed, make", jobs[1])
			}
		})
	}
}

func TestQueueJobListSendsStateFilterToServer(t *testing.T) {
	var calls []map[string]any
	page := `[{"node":{"__typename":"JobTypeCommand","id":"job-1","uuid":"uuid-1","state":"RUNNING"}}]`
	server := jobListGraphQLServer(t, page, &calls)

	f := newJobListTestFactory(t, server.URL, nil)
	f.GraphQLClient = bkGraphQL.NewClient(server.URL, server.Client())

	opts := jobListOptions{queue: "packages-on-origin", state: []string{"running"}, limit: 100}
	jobs, err := fetchJobsWithQueueFilter(context.Background(), f, "test-org", opts)
	if err != nil {
		t.Fatalf("fetchJobsWithQueueFilter() error = %v", err)
	}

	if len(calls) != 1 {
		t.Fatalf("job queries = %d, want a single page", len(calls))
	}
	if fmt.Sprint(calls[0]["clusterQueue"]) != "[test-queue-graphql-id]" {
		t.Fatalf("clusterQueue = %v, want the queue's GraphQL ID", calls[0]["clusterQueue"])
	}
	got, ok := calls[0]["state"]
	if !ok {
		t.Fatalf("state was not sent to the server; variables = %v", calls[0])
	}
	if fmt.Sprint(got) != "[RUNNING]" {
		t.Fatalf("state = %v, want [RUNNING]", got)
	}
	if len(jobs) != 1 || jobs[0].State != "running" {
		t.Fatalf("jobs = %#v, want the single running job", jobs)
	}
}

func TestQueueJobListSendsCreationWindowToServer(t *testing.T) {
	tests := []struct {
		name     string
		since    string
		until    string
		wantFrom time.Duration // how long ago createdAtFrom is; 0 means omitted
		wantTo   time.Duration // how long ago createdAtTo is; 0 means omitted
	}{
		{name: "since", since: "1h", wantFrom: time.Hour},
		{name: "since and until", since: "3h", until: "1h", wantFrom: 3 * time.Hour, wantTo: time.Hour},
	}

	// A cluster queue uses ListJobsByQueue; any other name falls back to
	// ListJobsByAgentQueryRules.
	for _, queue := range []string{"packages-on-origin", "unclustered-queue"} {
		for _, tt := range tests {
			t.Run(queue+"/"+tt.name, func(t *testing.T) {
				var calls []map[string]any
				server := jobListGraphQLServer(t, `[]`, &calls)
				f := newJobListTestFactory(t, server.URL, nil)
				f.GraphQLClient = bkGraphQL.NewClient(server.URL, server.Client())

				before := time.Now()
				opts := jobListOptions{queue: queue, since: tt.since, until: tt.until, limit: 100}
				listOpts, err := jobListOptionsFromFlags(&opts)
				if err != nil {
					t.Fatalf("jobListOptionsFromFlags() error = %v", err)
				}
				if _, _, _, err := fetchJobList(context.Background(), f, "test-org", opts, listOpts); err != nil {
					t.Fatalf("fetchJobList() error = %v", err)
				}
				after := time.Now()

				if len(calls) != 1 {
					t.Fatalf("job queries = %d, want 1", len(calls))
				}
				for name, age := range map[string]time.Duration{"createdAtFrom": tt.wantFrom, "createdAtTo": tt.wantTo} {
					value, sent := calls[0][name]
					if age == 0 {
						if sent {
							t.Fatalf("%s = %v, want it omitted", name, value)
						}
						continue
					}
					s, _ := value.(string)
					got, err := time.Parse(time.RFC3339, s)
					if err != nil || s != got.UTC().Format(time.RFC3339) {
						t.Fatalf("%s = %v, want a whole-second UTC timestamp", name, value)
					}
					earliest, latest := before.Add(-age).Truncate(time.Second), after.Add(-age)
					if got.Before(earliest) || got.After(latest) {
						t.Fatalf("%s = %s, want between %s and %s", name, s, earliest.UTC().Format(time.RFC3339), latest.UTC().Format(time.RFC3339))
					}
				}
			})
		}
	}
}

func TestQueueJobListStopsPagingWhenServerFiltersState(t *testing.T) {
	// The reported hang, against a server that honours the state variable. A
	// busy queue with few running jobs used to page forever chasing --limit.
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveClusterLookup(w, r, "packages-on-origin") {
			return
		}
		var request struct {
			OperationName string         `json:"operationName"`
			Variables     map[string]any `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatalf("decode GraphQL request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		switch request.OperationName {
		case "ListJobsByQueue":
			calls++
			if calls > 50 {
				t.Fatalf("pager walked the queue's history; %d job queries and counting", calls)
			}
			if state, ok := request.Variables["state"]; ok && state != nil {
				// Filtered: two running jobs, no more.
				_, _ = w.Write([]byte(`{"data":{"organization":{"jobs":{"edges":[` +
					`{"node":{"__typename":"JobTypeCommand","id":"job-1","uuid":"uuid-1","state":"RUNNING"}},` +
					`{"node":{"__typename":"JobTypeCommand","id":"job-2","uuid":"uuid-2","state":"RUNNING"}}` +
					`],"pageInfo":{"hasNextPage":false}}}}}`))
				return
			}
			// Unfiltered: endless history, nothing running.
			_, _ = w.Write([]byte(`{"data":{"organization":{"jobs":{"edges":[{"node":{"__typename":"JobTypeCommand","id":"old","uuid":"uuid-old","state":"FINISHED","exitStatus":"0"}}],"pageInfo":{"hasNextPage":true,"endCursor":"next"}}}}}`))
		default:
			t.Fatalf("unexpected GraphQL operation %q", request.OperationName)
		}
	}))
	t.Cleanup(server.Close)

	f := newJobListTestFactory(t, server.URL, nil)
	f.GraphQLClient = bkGraphQL.NewClient(server.URL, server.Client())

	opts := jobListOptions{queue: "packages-on-origin", state: []string{"running"}, limit: 100}
	jobs, err := fetchJobsWithQueueFilter(context.Background(), f, "test-org", opts)
	if err != nil {
		t.Fatalf("fetchJobsWithQueueFilter() error = %v", err)
	}

	if calls != 1 {
		t.Fatalf("job queries = %d, want a single filtered page", calls)
	}
	if len(jobs) != 2 {
		t.Fatalf("jobs = %d, want the 2 running jobs", len(jobs))
	}
}

func TestQueueJobListKeepsClientFilterForPassed(t *testing.T) {
	// passed and failed both narrow to FINISHED, so the client pass still has
	// to split them by exit status.
	var calls []map[string]any
	page := `[` +
		`{"node":{"__typename":"JobTypeCommand","id":"ok","uuid":"uuid-ok","state":"FINISHED","exitStatus":"0"}},` +
		`{"node":{"__typename":"JobTypeCommand","id":"bad","uuid":"uuid-bad","state":"FINISHED","exitStatus":"1"}}` +
		`]`
	server := jobListGraphQLServer(t, page, &calls)

	f := newJobListTestFactory(t, server.URL, nil)
	f.GraphQLClient = bkGraphQL.NewClient(server.URL, server.Client())

	opts := jobListOptions{queue: "packages-on-origin", state: []string{"passed"}, limit: 100}
	jobs, err := fetchJobsWithQueueFilter(context.Background(), f, "test-org", opts)
	if err != nil {
		t.Fatalf("fetchJobsWithQueueFilter() error = %v", err)
	}

	if fmt.Sprint(calls[0]["state"]) != "[FINISHED]" {
		t.Fatalf("state = %v, want [FINISHED]", calls[0]["state"])
	}
	if len(jobs) != 1 || jobs[0].ID != "uuid-ok" {
		t.Fatalf("jobs = %#v, want only the passed job", jobs)
	}
}

func TestQueueJobListBoundsPagingForClientSideFilters(t *testing.T) {
	// --duration has no server-side equivalent, so the pager has to give up
	// rather than walk the whole queue.
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveClusterLookup(w, r, "busy") {
			return
		}
		var request struct {
			OperationName string `json:"operationName"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatalf("decode GraphQL request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		switch request.OperationName {
		case "ListJobsByQueue":
			calls++
			if calls > maxClientFilterPages*2 {
				t.Fatalf("pager did not stop; %d job queries and counting", calls)
			}
			// A job that never satisfies --duration, on an endless cursor.
			_, _ = w.Write([]byte(`{"data":{"organization":{"jobs":{"edges":[{"node":{"__typename":"JobTypeCommand","id":"job","uuid":"uuid","state":"FINISHED","exitStatus":"0"}}],"pageInfo":{"hasNextPage":true,"endCursor":"next"}}}}}`))
		default:
			t.Fatalf("unexpected GraphQL operation %q", request.OperationName)
		}
	}))
	t.Cleanup(server.Close)

	f := newJobListTestFactory(t, server.URL, nil)
	f.GraphQLClient = bkGraphQL.NewClient(server.URL, server.Client())

	opts := jobListOptions{queue: "busy", duration: ">10m", limit: 100}
	jobs, err := fetchJobsWithQueueFilter(context.Background(), f, "test-org", opts)
	if err != nil {
		t.Fatalf("fetchJobsWithQueueFilter() error = %v", err)
	}

	if calls != maxClientFilterPages {
		t.Fatalf("job queries = %d, want to stop at %d", calls, maxClientFilterPages)
	}
	if len(jobs) != 0 {
		t.Fatalf("jobs = %d, want none matching", len(jobs))
	}
}

func TestQueueJobListDoesNotBoundPagingWhenServerFiltersEverything(t *testing.T) {
	// No client-side filter left, so the pager runs until it has --limit jobs.
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveClusterLookup(w, r, "busy") {
			return
		}
		var request struct {
			OperationName string `json:"operationName"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatalf("decode GraphQL request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		switch request.OperationName {
		case "ListJobsByQueue":
			calls++
			_, _ = w.Write([]byte(`{"data":{"organization":{"jobs":{"edges":[{"node":{"__typename":"JobTypeCommand","id":"job","uuid":"uuid","state":"RUNNING"}}],"pageInfo":{"hasNextPage":true,"endCursor":"next"}}}}}`))
		default:
			t.Fatalf("unexpected GraphQL operation %q", request.OperationName)
		}
	}))
	t.Cleanup(server.Close)

	f := newJobListTestFactory(t, server.URL, nil)
	f.GraphQLClient = bkGraphQL.NewClient(server.URL, server.Client())

	opts := jobListOptions{queue: "busy", state: []string{"running"}, limit: 25}
	jobs, err := fetchJobsWithQueueFilter(context.Background(), f, "test-org", opts)
	if err != nil {
		t.Fatalf("fetchJobsWithQueueFilter() error = %v", err)
	}

	if len(jobs) != 25 {
		t.Fatalf("jobs = %d, want the full --limit", len(jobs))
	}
	if calls != 25 {
		t.Fatalf("job queries = %d, want one per job until the limit", calls)
	}
}
