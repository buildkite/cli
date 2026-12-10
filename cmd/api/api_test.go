package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/alecthomas/kong"
	"github.com/buildkite/cli/v3/internal/cli"
	"github.com/buildkite/cli/v3/pkg/keyring"
)

func TestBuildFullEndpoint(t *testing.T) {
	t.Parallel()

	testcases := map[string]struct {
		endpoint     string
		orgSlug      string
		isAnalytics  bool
		wantEndpoint string
	}{
		"endpoint with leading slash": {
			endpoint:     "/pipelines/dummy/builds/5085",
			orgSlug:      "test-org",
			isAnalytics:  false,
			wantEndpoint: "v2/organizations/test-org/pipelines/dummy/builds/5085",
		},
		"endpoint without leading slash": {
			endpoint:     "pipelines/dummy/builds/5085",
			orgSlug:      "test-org",
			isAnalytics:  false,
			wantEndpoint: "v2/organizations/test-org/pipelines/dummy/builds/5085",
		},
		"empty endpoint": {
			endpoint:     "",
			orgSlug:      "test-org",
			isAnalytics:  false,
			wantEndpoint: "v2/organizations/test-org/",
		},
		"root endpoint": {
			endpoint:     "/",
			orgSlug:      "test-org",
			isAnalytics:  false,
			wantEndpoint: "v2/organizations/test-org/",
		},
		"analytics endpoint with leading slash": {
			endpoint:     "/suites",
			orgSlug:      "test-org",
			isAnalytics:  false,
			wantEndpoint: "v2/analytics/organizations/test-org/suites",
		},
		"analytics endpoint without leading slash": {
			endpoint:     "suites",
			orgSlug:      "test-org",
			isAnalytics:  false,
			wantEndpoint: "v2/analytics/organizations/test-org/suites",
		},
		"pipeline endpoint without leading slash": {
			endpoint:     "pipelines",
			orgSlug:      "acme-inc",
			isAnalytics:  false,
			wantEndpoint: "v2/organizations/acme-inc/pipelines",
		},
	}

	for name, tc := range testcases {
		tc := tc
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := buildFullEndpoint(tc.endpoint, tc.orgSlug, tc.isAnalytics)

			if got != tc.wantEndpoint {
				t.Errorf("buildFullEndpoint(%q, %q, %v) = %q, want %q",
					tc.endpoint, tc.orgSlug, tc.isAnalytics, got, tc.wantEndpoint)
			}
		})
	}
}

func TestApiRefreshesExpiredToken(t *testing.T) {
	keyring.MockForTesting()
	defer keyring.ResetForTesting()

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/token":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"new-token","refresh_token":"new-refresh-token","token_type":"Bearer","expires_in":3600}`))
		case "/v2/organizations/test-org/test":
			if r.Header.Get("Authorization") == "Bearer old-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	origTransport := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	defer func() { http.DefaultTransport = origTransport }()

	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Chdir(t.TempDir())
	t.Setenv("BUILDKITE_API_TOKEN", "")
	t.Setenv("BUILDKITE_ORGANIZATION_SLUG", "test-org")
	t.Setenv("BUILDKITE_REST_API_ENDPOINT", server.URL)
	t.Setenv("BUILDKITE_HOST", strings.TrimPrefix(server.URL, "https://"))

	kr := keyring.New()
	if err := kr.Set("test-org", "old-token"); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	if err := kr.SetRefreshToken("test-org", "old-refresh-token"); err != nil {
		t.Fatalf("SetRefreshToken() error = %v", err)
	}

	out, err := runAPI(t, "/test")
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if out != "{\"ok\":true}\n" {
		t.Fatalf("stdout = %q, want refreshed response", out)
	}

	if got, _ := kr.Get("test-org"); got != "new-token" {
		t.Fatalf("expected refreshed access token in keyring, got %q", got)
	}
	if got, _ := kr.GetRefreshToken("test-org"); got != "new-refresh-token" {
		t.Fatalf("expected rotated refresh token in keyring, got %q", got)
	}
}

func TestApiDataRequestBody(t *testing.T) {
	largeJSON := `{"grants":[{"name":"` + strings.Repeat("grant-value", 4000) + `"}]}`
	if len(largeJSON) <= 32*1024 {
		t.Fatal("fixture must exceed 32 KiB")
	}

	for _, tc := range []struct {
		name, data, stdin, wantBody string
	}{
		{"stdin JSON", "-", largeJSON, largeJSON},
		{"inline JSON", largeJSON, "", largeJSON},
		{"inline non-JSON", "plain text", "", "plain text"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("BUILDKITE_ORGANIZATION_SLUG", "test-org")
			t.Setenv("BUILDKITE_API_TOKEN", "test-token")

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v2/organizations/test-org/test" {
					t.Errorf("request = %s %s, want POST /v2/organizations/test-org/test", r.Method, r.URL.Path)
				}
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Errorf("read request body: %v", err)
				}
				if string(body) != tc.wantBody {
					t.Errorf("request body length = %d, want %d; body matches: %v", len(body), len(tc.wantBody), string(body) == tc.wantBody)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"ok":true}`))
			}))
			defer server.Close()
			t.Setenv("BUILDKITE_REST_API_ENDPOINT", server.URL)

			stdin, writer, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer stdin.Close()
			writeResult := make(chan error, 1)
			go func() {
				_, err := io.WriteString(writer, tc.stdin)
				if closeErr := writer.Close(); err == nil {
					err = closeErr
				}
				writeResult <- err
			}()
			oldStdin := os.Stdin
			os.Stdin = stdin
			defer func() { os.Stdin = oldStdin }()

			if _, err := runAPI(t, "/test", "--data", tc.data); err != nil {
				t.Fatal(err)
			}
			if err := <-writeResult; err != nil {
				t.Fatalf("writing stdin: %v", err)
			}
		})
	}
}

func TestApiDataStdinReadError(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("BUILDKITE_ORGANIZATION_SLUG", "test-org")
	t.Setenv("BUILDKITE_API_TOKEN", "test-token")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request sent after stdin read error")
	}))
	defer server.Close()
	t.Setenv("BUILDKITE_REST_API_ENDPOINT", server.URL)

	stdin, err := os.CreateTemp(t.TempDir(), "stdin")
	if err != nil {
		t.Fatal(err)
	}
	if err := stdin.Close(); err != nil {
		t.Fatal(err)
	}
	oldStdin := os.Stdin
	os.Stdin = stdin
	defer func() { os.Stdin = oldStdin }()

	var command struct {
		Api ApiCmd `cmd:""`
	}
	parser, err := kong.New(&command)
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := parser.Parse([]string{"api", "/test", "--data", "-"})
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Api.Run(ctx, cli.Globals{}); err == nil || !strings.Contains(err.Error(), "reading request body from stdin") {
		t.Fatalf("Run() error = %v, want stdin read error", err)
	}
}

func TestApiHeaders(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("BUILDKITE_ORGANIZATION_SLUG", "test-org")
	t.Setenv("BUILDKITE_API_TOKEN", "test-token")

	var got http.Header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	t.Setenv("BUILDKITE_REST_API_ENDPOINT", server.URL)

	if _, err := runAPI(t, "/test", "--headers", "X-Custom: one", "-H", "x-custom:two", "-H", "Accept: text/plain, application/json"); err != nil {
		t.Fatal(err)
	}

	if values := got.Values("X-Custom"); strings.Join(values, ",") != "one,two" {
		t.Errorf("X-Custom = %q, want [one two]", values)
	}
	if accept := got.Get("Accept"); accept != "text/plain, application/json" {
		t.Errorf("Accept = %q, want %q", accept, "text/plain, application/json")
	}
}

func TestApiInvalidHeader(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("BUILDKITE_ORGANIZATION_SLUG", "test-org")
	t.Setenv("BUILDKITE_API_TOKEN", "test-token")

	var command struct {
		Api ApiCmd `cmd:""`
	}
	parser, err := kong.New(&command)
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := parser.Parse([]string{"api", "/test", "-H", "no-colon"})
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Api.Run(ctx, cli.Globals{}); err == nil || !strings.Contains(err.Error(), "invalid header") {
		t.Fatalf("Run() error = %v, want invalid header error", err)
	}
}

// runAPI runs bk api with args and returns what it wrote to stdout.
func runAPI(t *testing.T, args ...string) (string, error) {
	t.Helper()

	var out strings.Builder
	oldStdout, oldIsTerminal := stdout, stdoutIsTerminal
	stdout = func() io.Writer { return &out }
	stdoutIsTerminal = func() bool { return false }
	defer func() { stdout, stdoutIsTerminal = oldStdout, oldIsTerminal }()

	var command struct {
		Api ApiCmd `cmd:""`
	}
	parser, err := kong.New(&command)
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := parser.Parse(append([]string{"api"}, args...))
	if err != nil {
		t.Fatal(err)
	}
	err = command.Api.Run(ctx, cli.Globals{})
	return out.String(), err
}

func setupAPIServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	t.Chdir(t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("BUILDKITE_ORGANIZATION_SLUG", "test-org")
	t.Setenv("BUILDKITE_API_TOKEN", "test-token")
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	t.Setenv("BUILDKITE_REST_API_ENDPOINT", server.URL)
	return server
}

func TestResolveEndpoint(t *testing.T) {
	t.Parallel()

	base, err := url.Parse("https://api.buildkite.com/")
	if err != nil {
		t.Fatal(err)
	}

	testcases := map[string]struct {
		endpoint, want, wantErr string
	}{
		"organization path":         {endpoint: "/pipelines", want: "v2/organizations/test-org/pipelines"},
		"analytics path":            {endpoint: "suites", want: "v2/analytics/organizations/test-org/suites"},
		"API root path":             {endpoint: "/v2/user", want: "v2/user"},
		"API root path, no slash":   {endpoint: "v2/access-token", want: "v2/access-token"},
		"API root path with query":  {endpoint: "/v2?x=1", want: "v2?x=1"},
		"path that starts with v2x": {endpoint: "/v2x", want: "v2/organizations/test-org/v2x"},
		"full URL on API host": {
			endpoint: "https://api.buildkite.com/v2/organizations/acme/pipelines?page=2",
			want:     "https://api.buildkite.com/v2/organizations/acme/pipelines?page=2",
		},
		"full URL on other host":   {endpoint: "https://example.com/v2/user", wantErr: "not on the configured REST API host"},
		"full URL with plain http": {endpoint: "http://api.buildkite.com/v2/user", wantErr: "not on the configured REST API host"},
		"lookalike host suffix":    {endpoint: "https://api.buildkite.com.evil.com/v2/user", wantErr: "not on the configured REST API host"},
		"lookalike host userinfo":  {endpoint: "https://api.buildkite.com@evil.com/v2/user", wantErr: "not on the configured REST API host"},
	}

	for name, tc := range testcases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := resolveEndpoint(tc.endpoint, "test-org", false, base)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("resolveEndpoint(%q) error = %v, want %q", tc.endpoint, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveEndpoint(%q) error = %v", tc.endpoint, err)
			}
			if got != tc.want {
				t.Errorf("resolveEndpoint(%q) = %q, want %q", tc.endpoint, got, tc.want)
			}
		})
	}
}

func TestApiWritesResponseBodyUnchanged(t *testing.T) {
	// Decoding into Go values would sort the keys and round the integer.
	const body = `{"zeta":1,"alpha":12345678901234567890}`
	setupAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/user" {
			t.Errorf("path = %q, want /v2/user", r.URL.Path)
		}
		_, _ = w.Write([]byte(body))
	})

	out, err := runAPI(t, "/v2/user")
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if out != body {
		t.Errorf("stdout = %q, want %q", out, body)
	}
}

func TestApiIndentsJSONForTerminal(t *testing.T) {
	var out strings.Builder
	oldStdout, oldIsTerminal := stdout, stdoutIsTerminal
	stdout = func() io.Writer { return &out }
	stdoutIsTerminal = func() bool { return true }
	defer func() { stdout, stdoutIsTerminal = oldStdout, oldIsTerminal }()

	if err := writeBody([]byte(`{"zeta":1,"alpha":2}`)); err != nil {
		t.Fatal(err)
	}
	if want := "{\n  \"zeta\": 1,\n  \"alpha\": 2\n}\n"; out.String() != want {
		t.Errorf("stdout = %q, want %q", out.String(), want)
	}
}

func TestApiNoContent(t *testing.T) {
	setupAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	out, err := runAPI(t, "-X", "DELETE", "/pipelines/example")
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if out != "" {
		t.Errorf("stdout = %q, want no output", out)
	}
}

func TestApiHTTPErrorWritesBodyToStdout(t *testing.T) {
	// The body is longer than the old 200 character limit, so an agent
	// must get all of it to correct its request.
	body := `{"message":"Validation Failed","errors":[{"field":"name","code":"` + strings.Repeat("x", 300) + `"}]}`
	setupAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(body))
	})

	out, err := runAPI(t, "/pipelines", "--data", `{}`)
	if err == nil {
		t.Fatal("Run() error = nil, want HTTP error")
	}
	if want := "HTTP 422 Unprocessable Entity: Validation Failed (POST "; !strings.HasPrefix(err.Error(), want) {
		t.Errorf("error = %q, want prefix %q", err, want)
	}
	if out != body {
		t.Errorf("stdout = %q, want full error body", out)
	}
}

func TestApiHTTPErrorWithPlainTextBody(t *testing.T) {
	setupAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("upstream unavailable"))
	})

	out, err := runAPI(t, "/pipelines")
	if err == nil || !strings.HasPrefix(err.Error(), "HTTP 502 Bad Gateway (GET ") {
		t.Fatalf("Run() error = %v, want HTTP 502 summary", err)
	}
	if out != "upstream unavailable" {
		t.Errorf("stdout = %q, want error body", out)
	}
}

func TestApiFullURL(t *testing.T) {
	var gotPath, gotQuery, gotAuth string
	server := setupAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery, gotAuth = r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`[]`))
	})

	if _, err := runAPI(t, server.URL+"/v2/organizations/other-org/pipelines?page=2"); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if gotPath != "/v2/organizations/other-org/pipelines" || gotQuery != "page=2" {
		t.Errorf("request = %s?%s, want /v2/organizations/other-org/pipelines?page=2", gotPath, gotQuery)
	}
	if gotAuth != "Bearer test-token" {
		t.Errorf("Authorization = %q, want the API token", gotAuth)
	}
}

func TestApiFullURLOnOtherHostSendsNoRequest(t *testing.T) {
	setupAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("request sent to the API host")
	})
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("request sent to another host with Authorization %q", r.Header.Get("Authorization"))
	}))
	defer other.Close()

	_, err := runAPI(t, other.URL+"/v2/user")
	if err == nil || !strings.Contains(err.Error(), "not on the configured REST API host") {
		t.Fatalf("Run() error = %v, want host error", err)
	}
}

func TestApiRetriesRateLimitWithSameBody(t *testing.T) {
	var bodies []string
	setupAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(body))
		if len(bodies) == 1 {
			w.Header().Set("RateLimit-Reset", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	})

	out, err := runAPI(t, "/pipelines", "--data", `{"name":"retry"}`)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if out != `{"ok":true}` {
		t.Errorf("stdout = %q, want response after retry", out)
	}
	if len(bodies) != 2 || bodies[0] != `{"name":"retry"}` || bodies[1] != bodies[0] {
		t.Errorf("request bodies = %q, want the same body twice", bodies)
	}
}

func TestApiNotModifiedIsSuccess(t *testing.T) {
	setupAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotModified)
	})

	out, err := runAPI(t, "/pipelines/example", "-H", `If-None-Match: "etag"`)
	if err != nil {
		t.Fatalf("Run() error = %v, want success for 304", err)
	}
	if out != "" {
		t.Errorf("stdout = %q, want no output", out)
	}
}

func TestApiGraphQLFileRetriesRateLimit(t *testing.T) {
	requests := 0
	server := setupAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		if requests == 1 {
			w.Header().Set("RateLimit-Reset", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"viewer":{"id":"1"}}}`))
	})
	t.Setenv("BUILDKITE_GRAPHQL_ENDPOINT", server.URL+"/graphql")

	queryFile := t.TempDir() + "/query.graphql"
	if err := os.WriteFile(queryFile, []byte("query Viewer { viewer { id } }"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := runAPI(t, "--file", queryFile); err != nil {
		t.Fatalf("Run() error = %v, want success after retry", err)
	}
	if requests != 2 {
		t.Errorf("requests = %d, want 2", requests)
	}
}
