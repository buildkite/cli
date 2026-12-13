package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClusterListMaintainers(t *testing.T) {
	setupListTest(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `[{"maintainers":{
			"users":[{"actor":{"id":"user-1"}}],
			"teams":[{"actor":{"id":"team-2"}}]
		}}]`)
	}))
	defer server.Close()
	t.Setenv("BUILDKITE_REST_API_ENDPOINT", server.URL)

	for _, format := range []string{"json", "yaml"} {
		code, stdout, stderr := runCLI(t, "cluster", "list", "--"+format, "--quiet", "--no-pager")
		if code != 0 {
			t.Fatalf("%s: exit=%d stderr=%s", format, code, stderr)
		}
		if !strings.Contains(stdout, "user-1") || !strings.Contains(stdout, "team-2") {
			t.Errorf("%s output lost cluster maintainers:\n%s", format, stdout)
		}
	}
}

func TestListEmptyResults(t *testing.T) {
	for _, command := range []struct {
		name     string
		args     []string
		endpoint string
		path     string
		text     string
		requests int
	}{
		{name: "artifacts", args: []string{"artifacts", "list", "42", "--pipeline", "widgets"}, endpoint: "/v2/organizations/acme/pipelines/widgets/builds/42/artifacts", requests: 1},
		{name: "filtered artifacts", args: []string{"artifacts", "list", "42", "--pipeline", "widgets", "--path", "logs/*.json"}, endpoint: "/v2/organizations/acme/pipelines/widgets/builds/42/artifacts", path: "logs/*.json", requests: 1},
		{name: "queues", args: []string{"queue", "list", "cluster"}, endpoint: "/v2/organizations/acme/clusters/cluster/queues", requests: 1},
		{name: "zero queue limit", args: []string{"queue", "list", "cluster", "--limit", "0"}},
		{name: "clusters", args: []string{"cluster", "list"}, endpoint: "/v2/organizations/acme/clusters", text: "No clusters found.", requests: 1},
		{name: "secrets", args: []string{"secret", "list", "--cluster-uuid", "cluster"}, endpoint: "/v2/organizations/acme/clusters/cluster/secrets", text: "No secrets found.", requests: 1},
	} {
		for _, format := range []string{"json", "yaml", "text"} {
			if format == "text" && command.text == "" {
				continue
			}
			t.Run(command.name+"/"+format, func(t *testing.T) {
				setupListTest(t)
				requests := 0
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					requests++
					if r.Method != http.MethodGet || r.URL.Path != command.endpoint {
						t.Errorf("unexpected request: %s %s", r.Method, r.URL)
					}
					if got := r.URL.Query().Get("path"); got != command.path {
						t.Errorf("path filter = %q, want %q", got, command.path)
					}
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, "[]")
				}))
				defer server.Close()
				t.Setenv("BUILDKITE_REST_API_ENDPOINT", server.URL)

				args := append([]string{}, command.args...)
				args = append(args, "--"+format, "--no-input", "--quiet", "--no-pager")
				code, stdout, stderr := runCLI(t, args...)
				if code != 0 || requests != command.requests || stderr != "" {
					t.Fatalf("exit=%d requests=%d (want %d) stderr=%s", code, requests, command.requests, stderr)
				}
				want := "[]"
				if format == "text" {
					want = command.text
				}
				if got := strings.TrimSpace(stdout); got != want {
					t.Errorf("output = %q, want %q", got, want)
				}
			})
		}
	}
}

func TestListAPIErrors(t *testing.T) {
	for _, command := range []struct {
		name string
		args []string
	}{
		{name: "artifacts", args: []string{"artifacts", "list", "42", "--pipeline", "widgets"}},
		{name: "queues", args: []string{"queue", "list", "cluster"}},
		{name: "clusters", args: []string{"cluster", "list"}},
		{name: "secrets", args: []string{"secret", "list", "--cluster-uuid", "cluster"}},
	} {
		for _, status := range []int{http.StatusForbidden, http.StatusNotFound} {
			for _, format := range []string{"json", "yaml", "text"} {
				t.Run(fmt.Sprintf("%s/%d/%s", command.name, status, format), func(t *testing.T) {
					setupListTest(t)
					requests := 0
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						requests++
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(status)
						fmt.Fprintf(w, `{"message":%q}`, http.StatusText(status))
					}))
					defer server.Close()
					t.Setenv("BUILDKITE_REST_API_ENDPOINT", server.URL)

					args := append([]string{}, command.args...)
					args = append(args, "--"+format, "--no-input", "--quiet", "--no-pager")
					code, stdout, stderr := runCLI(t, args...)
					if code == 0 || stdout != "" || requests != 1 || !strings.Contains(stderr, http.StatusText(status)) {
						t.Fatalf("exit=%d requests=%d stdout=%q stderr=%s", code, requests, stdout, stderr)
					}
				})
			}
		}
	}
}

func setupListTest(t *testing.T) {
	t.Helper()
	t.Chdir(t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("BUILDKITE_ORGANIZATION_SLUG", "acme")
	t.Setenv("BUILDKITE_API_TOKEN", "test-token")
	t.Setenv("BK_TELEMETRY", "false")
}
