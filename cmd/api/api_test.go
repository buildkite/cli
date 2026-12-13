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
	var bodies []string
	server := setupAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(body))
		if len(bodies) == 1 {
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
	if len(bodies) != 2 || bodies[0] == "" || bodies[1] != bodies[0] {
		t.Errorf("request bodies = %q, want the same query twice", bodies)
	}
}

func TestParseFields(t *testing.T) {
	t.Parallel()

	file := t.TempDir() + "/body.txt"
	if err := os.WriteFile(file, []byte("from file\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := parseFields(
		[]string{"raw=3", "rawbool=true", "empty[]"},
		[]string{
			"num=3", "yes=true", "no=false", "nothing=null", "text=hello", "org=at-{org}",
			"env[A]=1", "env[B]=two", "tags[]=x", "tags[]=y",
			"steps[][label]=a", "steps[][key]=k", "steps[][label]=b",
			"file=@" + file, "stdin=@-",
		},
		"acme", strings.NewReader("from stdin"),
	)
	if err != nil {
		t.Fatal(err)
	}

	gotJSON, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	// encoding/json sorts map keys, so the expected value is in key order.
	want := `{"empty":[],"env":{"A":1,"B":"two"},"file":"from file\n","no":false,"nothing":null,"num":3,"org":"at-acme","raw":"3","rawbool":"true","stdin":"from stdin","steps":[{"key":"k","label":"a"},{"label":"b"}],"tags":["x","y"],"text":"hello","yes":true}`
	if string(gotJSON) != want {
		t.Errorf("parseFields() =\n%s\nwant\n%s", gotJSON, want)
	}
}

func TestParseFieldsErrors(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		fields  []string
		wantErr string
	}{
		"missing value":      {[]string{"name"}, "requires a value"},
		"empty key":          {[]string{"=x"}, "invalid field key"},
		"unclosed bracket":   {[]string{"a[b=x"}, "invalid field key"},
		"text after bracket": {[]string{"a[b]c=x"}, "invalid field key"},
		"object over scalar": {[]string{"a=1", "a[b]=2"}, "conflicts"},
		"array over object":  {[]string{"a[b]=1", "a[]=2"}, "conflicts"},
		"scalar over object": {[]string{"a[b]=1", "a=2"}, "conflicts"},
		"scalar over array":  {[]string{"a[]=1", "a=2"}, "conflicts"},
		"missing file":       {[]string{"a=@/does/not/exist"}, "reading @/does/not/exist"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := parseFields(nil, tc.fields, "acme", strings.NewReader(""))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("parseFields(%q) error = %v, want %q", tc.fields, err, tc.wantErr)
			}
		})
	}
}

func TestApiFieldsGoInQueryForGET(t *testing.T) {
	var gotMethod, gotQuery string
	var gotBody []byte
	setupAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotQuery = r.Method, r.URL.RawQuery
		gotBody, _ = io.ReadAll(r.Body)
		_, _ = w.Write([]byte(`[]`))
	})

	if _, err := runAPI(t, "/builds?per_page=5", "-X", "get", "-f", "state=running", "-F", "branch[]=main", "-F", "branch[]=dev"); err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodGet || len(gotBody) != 0 {
		t.Errorf("request = %s with body %q, want GET with no body", gotMethod, gotBody)
	}
	q, _ := url.ParseQuery(gotQuery)
	if q.Get("per_page") != "5" || q.Get("state") != "running" || strings.Join(q["branch[]"], ",") != "main,dev" {
		t.Errorf("query = %q, want per_page, state and two branch[] values", gotQuery)
	}
}

func TestApiFieldsGoInJSONBodyAndDefaultToPOST(t *testing.T) {
	var gotMethod, gotType, gotQuery string
	var gotBody []byte
	setupAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotType, gotQuery = r.Method, r.Header.Get("Content-Type"), r.URL.RawQuery
		gotBody, _ = io.ReadAll(r.Body)
		_, _ = w.Write([]byte(`{}`))
	})

	if _, err := runAPI(t, "/pipelines/app/builds", "-f", "commit=HEAD", "-F", "clean_checkout=true", "-F", "env[N]=3"); err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodPost || gotType != "application/json" || gotQuery != "" {
		t.Errorf("request = %s %q query %q, want POST application/json with no query", gotMethod, gotType, gotQuery)
	}
	if want := `{"clean_checkout":true,"commit":"HEAD","env":{"N":3}}`; string(gotBody) != want {
		t.Errorf("body = %s, want %s", gotBody, want)
	}
}

func TestApiInputSendsFileWithFieldsInQuery(t *testing.T) {
	const input = "{\"name\": \"from input\"}\n"
	file := t.TempDir() + "/input.json"
	if err := os.WriteFile(file, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	var gotMethod, gotQuery string
	var gotBody []byte
	setupAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotQuery = r.Method, r.URL.RawQuery
		gotBody, _ = io.ReadAll(r.Body)
		_, _ = w.Write([]byte(`{}`))
	})

	if _, err := runAPI(t, "/pipelines", "--input", file, "-f", "dry_run=1"); err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodPost || gotQuery != "dry_run=1" || string(gotBody) != input {
		t.Errorf("request = %s ?%s body %q, want POST ?dry_run=1 with the file unchanged", gotMethod, gotQuery, gotBody)
	}
}

func TestApiFlagErrors(t *testing.T) {
	setupAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("request sent for invalid flags: %s %s", r.Method, r.URL)
	})

	for _, tc := range []struct {
		args    []string
		wantErr string
	}{
		{[]string{"/x", "--data", "{}", "--input", "f"}, "cannot be used together"},
		{[]string{"/x", "--data", "{}", "-f", "a=b"}, "--data cannot be used with fields"},
		{[]string{"/x", "--slurp"}, "--slurp requires --paginate"},
		{[]string{"/x", "--paginate", "--slurp", "--jq", "."}, "--slurp cannot be used with --jq"},
		{[]string{"/x", "--input", "-", "-F", "a=@-"}, "only one of"},
		{[]string{"/x", "--paginate", "-X", "POST"}, "--paginate only works with GET"},
		{[]string{"/x", "--jq", ".["}, "invalid --jq expression"},
		{[]string{"/x", "--paginate", "--slurp", "--include"}, "--slurp cannot be used with --include"},
		{[]string{"graphql", "-X", "GET", "-f", "query={x}"}, "GraphQL requests always use POST"},
		{[]string{"graphql", "--analytics", "-f", "query={x}"}, "--analytics cannot be used with GraphQL"},
		{[]string{"graphql", "--input", "q.json", "-f", "a=b"}, "--input sends the whole GraphQL request"},
		{[]string{"graphql", "--data", "{}", "-f", "a=b"}, "--data sends the whole GraphQL request"},
		{[]string{"graphql", "--paginate", "--data", "{}"}, "--paginate needs the GraphQL query in fields"},
		{[]string{"/pipelines", "--file", "q.graphql"}, "cannot be used with the endpoint"},
		{[]string{"--file", "q.graphql", "--data", "{}"}, "--file cannot be used with --data or --input"},
	} {
		if _, err := runAPI(t, tc.args...); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("runAPI(%q) error = %v, want %q", tc.args, err, tc.wantErr)
		}
	}
}

// paginatedServer serves two pages of a list. The first page links to the
// second with a rel="next" Link header, as the Buildkite API does.
func paginatedServer(t *testing.T) (requests *[]string) {
	t.Helper()
	var paths []string
	var server *httptest.Server
	server = setupAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.RequestURI())
		if r.URL.Query().Get("page") == "2" {
			w.Header().Set("Link", `<`+server.URL+r.URL.Path+`?page=1>; rel="first", <`+server.URL+r.URL.Path+`?page=1>; rel="prev"`)
			_, _ = w.Write([]byte(`[{"n":3}]`))
			return
		}
		w.Header().Set("Link", `<`+server.URL+r.URL.Path+`?page=2>; rel="next", <`+server.URL+r.URL.Path+`?page=2>; rel="last"`)
		_, _ = w.Write([]byte(`[{"n":1},{"n":2}]`))
	})
	return &paths
}

func TestApiPaginateMergesArrayPages(t *testing.T) {
	requests := paginatedServer(t)

	out, err := runAPI(t, "/pipelines", "--paginate")
	if err != nil {
		t.Fatal(err)
	}
	if want := `[{"n":1},{"n":2},{"n":3}]`; out != want {
		t.Errorf("stdout = %q, want %q", out, want)
	}
	if want := "/v2/organizations/test-org/pipelines,/v2/organizations/test-org/pipelines?page=2"; strings.Join(*requests, ",") != want {
		t.Errorf("requests = %q, want %q", *requests, want)
	}
}

func TestApiPaginateSendsFieldsInQueryWithGET(t *testing.T) {
	var methods []string
	var server *httptest.Server
	server = setupAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method+" "+r.URL.RequestURI())
		if r.URL.Query().Get("page") != "2" {
			w.Header().Set("Link", `<`+server.URL+r.URL.Path+`?state=running&page=2>; rel="next"`)
		}
		_, _ = w.Write([]byte(`[1]`))
	})

	out, err := runAPI(t, "/builds", "--paginate", "-f", "state=running")
	if err != nil {
		t.Fatal(err)
	}
	want := "GET /v2/organizations/test-org/builds?state=running,GET /v2/organizations/test-org/builds?state=running&page=2"
	if strings.Join(methods, ",") != want || out != "[1,1]" {
		t.Errorf("requests = %q, stdout = %q, want %q and [1,1]", methods, out, want)
	}
}

func TestApiPaginateWritesObjectPagesOnePerLine(t *testing.T) {
	var server *httptest.Server
	server = setupAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			_, _ = w.Write([]byte(`{"page": 2}`))
			return
		}
		w.Header().Set("Link", `<`+server.URL+r.URL.Path+`?page=2>; rel="next"`)
		_, _ = w.Write([]byte("{\n  \"page\": 1\n}"))
	})

	out, err := runAPI(t, "/thing", "--paginate")
	if err != nil {
		t.Fatal(err)
	}
	if want := "{\"page\":1}\n{\"page\":2}"; out != want {
		t.Errorf("stdout = %q, want %q", out, want)
	}
}

func TestApiWithoutPaginateGetsOnePage(t *testing.T) {
	requests := paginatedServer(t)

	out, err := runAPI(t, "/pipelines")
	if err != nil {
		t.Fatal(err)
	}
	if out != `[{"n":1},{"n":2}]` || len(*requests) != 1 {
		t.Errorf("stdout = %q after %d requests, want only the first page", out, len(*requests))
	}
}

func TestApiPaginateSlurp(t *testing.T) {
	paginatedServer(t)

	out, err := runAPI(t, "/pipelines", "--paginate", "--slurp")
	if err != nil {
		t.Fatal(err)
	}
	if want := `[[{"n":1},{"n":2}],[{"n":3}]]`; out != want {
		t.Errorf("stdout = %q, want %q", out, want)
	}
}

func TestApiPaginateJQRunsOnEachPage(t *testing.T) {
	paginatedServer(t)

	out, err := runAPI(t, "/pipelines", "--paginate", "--jq", "length")
	if err != nil {
		t.Fatal(err)
	}
	if out != "2\n1\n" {
		t.Errorf("stdout = %q, want one length per page", out)
	}
}

func TestApiPaginateRefusesLinkToOtherHost(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("request sent to another host with Authorization %q", r.Header.Get("Authorization"))
	}))
	defer other.Close()
	setupAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Link", `<`+other.URL+`/v2/next?page=2>; rel="next"`)
		_, _ = w.Write([]byte(`[1]`))
	})

	out, err := runAPI(t, "/pipelines", "--paginate")
	if err == nil || !strings.Contains(err.Error(), "not on the configured REST API host") {
		t.Fatalf("Run() error = %v, want host error", err)
	}
	if out != "[1]" {
		t.Errorf("stdout = %q, want the pages fetched before the error", out)
	}
}

func TestApiJQ(t *testing.T) {
	setupAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"name":"app","id":12345678901234567890,"tags":["a","b"],"meta":{"z":1,"a":2}}`))
	})

	out, err := runAPI(t, "/pipelines/app", "--jq", ".name, .id, .tags, .meta")
	if err != nil {
		t.Fatal(err)
	}
	// Strings are raw, and the large integer keeps all its digits.
	if want := "app\n12345678901234567890\n[\"a\",\"b\"]\n{\"a\":2,\"z\":1}\n"; out != want {
		t.Errorf("stdout = %q, want %q", out, want)
	}
}

func TestApiJQRuntimeError(t *testing.T) {
	setupAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"name":"app"}`))
	})

	if _, err := runAPI(t, "/pipelines/app", "--jq", ".name | keys"); err == nil || !strings.Contains(err.Error(), "--jq") {
		t.Fatalf("Run() error = %v, want jq error", err)
	}
}

func TestApiIncludeAndSilent(t *testing.T) {
	setupAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("RateLimit-Remaining", "199")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})

	out, err := runAPI(t, "/v2/user", "--include")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "HTTP/1.1 201 Created\n") || !strings.Contains(out, "\nRatelimit-Remaining: 199\n") || !strings.HasSuffix(out, "\n\n{\"ok\":true}") {
		t.Errorf("stdout = %q, want status line, headers, blank line, then body", out)
	}

	out, err = runAPI(t, "/v2/user", "--silent")
	if err != nil || out != "" {
		t.Errorf("--silent: stdout = %q, error = %v, want no output", out, err)
	}
}

func TestApiOrgPlaceholderInEndpoint(t *testing.T) {
	var gotPath string
	setupAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_, _ = w.Write([]byte(`{}`))
	})

	if _, err := runAPI(t, "/v2/organizations/{org}/pipelines"); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v2/organizations/test-org/pipelines" {
		t.Errorf("path = %q, want {org} replaced", gotPath)
	}
}

func TestParseFieldsRejectsMixedObjectArrays(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ raw, typed string }{
		{"items[][name]=a", "items[][count]=1"},
		{"tags[]=x", "tags[]=1"},
	} {
		_, err := parseFields([]string{tc.raw}, []string{tc.typed}, "acme", strings.NewReader(""))
		if err == nil || !strings.Contains(err.Error(), "use only -f or only -F") {
			t.Errorf("parseFields(%q, %q) error = %v, want mixed flag error", tc.raw, tc.typed, err)
		}
	}
}

func TestAddQuery(t *testing.T) {
	t.Parallel()

	got, err := addQuery("v2/builds?a=1;b=2&x=%2F", map[string]any{
		"state":     "running",
		"meta_data": map[string]any{"release": int64(1)},
	})
	if err != nil {
		t.Fatal(err)
	}
	// The existing query is kept as written, and the fields are added after it.
	if want := "v2/builds?a=1;b=2&x=%2F&meta_data%5Brelease%5D=1&state=running"; got != want {
		t.Errorf("addQuery() = %q, want %q", got, want)
	}

	if got, _ := addQuery("v2/builds?a=1", map[string]any{"empty": []any{}}); got != "v2/builds?a=1" {
		t.Errorf("addQuery() with only an empty array = %q, want the query unchanged", got)
	}

	if _, err := addQuery("v2/builds", map[string]any{"a": map[string]any{"b": []any{"c"}}}); err == nil {
		t.Error("addQuery() with two levels of nesting succeeded, want error")
	}
}

func TestNextLink(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		headers []string
		want    string
	}{
		"next first":         {[]string{`<https://a/x?page=2>; rel="next", <https://a/x?page=9>; rel="last"`}, "https://a/x?page=2"},
		"next last":          {[]string{`<https://a/x?page=1>; rel="prev", <https://a/x?page=3>; rel="next"`}, "https://a/x?page=3"},
		"comma in URL":       {[]string{`<https://a/x?branch=main,dev&page=2>; rel="next"`}, "https://a/x?branch=main,dev&page=2"},
		"unquoted rel":       {[]string{`<https://a/x?page=2>; rel=next`}, "https://a/x?page=2"},
		"rel list":           {[]string{`<https://a/x?page=2>; rel="next last"`}, "https://a/x?page=2"},
		"second header line": {[]string{`<https://a/x?page=1>; rel="prev"`, `<https://a/x?page=3>; rel="next"`}, "https://a/x?page=3"},
		"no next":            {[]string{`<https://a/x?page=1>; rel="prev", <https://a/x?page=1>; rel="first"`}, ""},
		"no header":          {nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := nextLink(tc.headers); got != tc.want {
				t.Errorf("nextLink(%q) = %q, want %q", tc.headers, got, tc.want)
			}
		})
	}
}

func TestApiPaginateStopsOnLinkCycle(t *testing.T) {
	requests := 0
	var server *httptest.Server
	server = setupAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		if requests > 5 {
			t.Error("pagination did not stop")
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		next := "2"
		if r.URL.Query().Get("page") == "2" {
			next = "1"
		}
		w.Header().Set("Link", `<`+server.URL+r.URL.Path+`?page=`+next+`>; rel="next"`)
		_, _ = w.Write([]byte(`[` + next + `]`))
	})

	out, err := runAPI(t, "/pipelines?page=1", "--paginate")
	if err != nil {
		t.Fatal(err)
	}
	if requests != 2 || out != "[2,1]" {
		t.Errorf("stdout = %q after %d requests, want [2,1] after 2", out, requests)
	}
}

func TestApiIncludeWithPaginateKeepsHeadersWithEachPage(t *testing.T) {
	paginatedServer(t)

	out, err := runAPI(t, "/pipelines", "--paginate", "--include")
	if err != nil {
		t.Fatal(err)
	}
	first := strings.Index(out, `[{"n":1},{"n":2}]`)
	second := strings.LastIndex(out, "HTTP/1.1 200 OK")
	if strings.Count(out, "HTTP/1.1 200 OK") != 2 || first < 0 || second < first || !strings.HasSuffix(out, `[{"n":3}]`) {
		t.Errorf("stdout = %q, want each page body after its own headers", out)
	}
}

func TestApiIncludeAndSilentOnHTTPError(t *testing.T) {
	setupAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"Not Found"}`))
	})

	out, err := runAPI(t, "/pipelines/x", "--include")
	if err == nil || !strings.HasPrefix(out, "HTTP/1.1 404 Not Found\n") || !strings.HasSuffix(out, "\n\n{\"message\":\"Not Found\"}") {
		t.Errorf("--include: stdout = %q, error = %v, want headers then error body, and an error", out, err)
	}

	out, err = runAPI(t, "/pipelines/x", "--silent")
	if err == nil || out != "" {
		t.Errorf("--silent: stdout = %q, error = %v, want no output and an error", out, err)
	}
}

func TestApiJQErrors(t *testing.T) {
	setupAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"name":"app"}`))
	})

	out, err := runAPI(t, "/pipelines/app", "--jq", `.name, error("boom")`)
	if err == nil || !strings.Contains(err.Error(), "boom") || out != "app\n" {
		t.Errorf("error(): stdout = %q, error = %v, want the result before the error, then the error", out, err)
	}

	out, err = runAPI(t, "/pipelines/app", "--jq", `"no name\n" | halt_error`)
	if err == nil || err.Error() != "no name" || out != "" {
		t.Errorf("halt_error: stdout = %q, error = %v, want the halt message as the error", out, err)
	}

	out, err = runAPI(t, "/pipelines/app", "--jq", `null | halt_error(1)`)
	if err == nil || !strings.Contains(err.Error(), "exit code 1") || out != "" {
		t.Errorf("null halt_error: stdout = %q, error = %v, want a failure", out, err)
	}

	var errOut strings.Builder
	oldStderr := stderr
	stderr = func() io.Writer { return &errOut }
	out, err = runAPI(t, "/pipelines/app", "--jq", `"done\n" | halt_error(0)`)
	stderr = oldStderr
	if err != nil || out != "" || errOut.String() != "done\n" {
		t.Errorf("halt_error(0): stdout = %q, stderr = %q, error = %v, want the message on stderr and success", out, errOut.String(), err)
	}

	out, err = runAPI(t, "/pipelines/app", "--jq", `.name, halt, .name`)
	if err != nil || out != "app\n" {
		t.Errorf("halt: stdout = %q, error = %v, want the result before halt and success", out, err)
	}
}

func TestApiPaginateStopsOnRelativeLinkCycle(t *testing.T) {
	requests := 0
	setupAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		if requests > 5 {
			t.Error("pagination did not stop")
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Link", `<`+r.URL.Path+`?page=1>; rel="next"`)
		_, _ = w.Write([]byte(`[1]`))
	})

	out, err := runAPI(t, "/pipelines?page=1", "--paginate")
	if err != nil {
		t.Fatal(err)
	}
	if requests != 1 || out != "[1]" {
		t.Errorf("stdout = %q after %d requests, want [1] after 1", out, requests)
	}
}

// graphQLServer serves GraphQL requests with handler and records each
// request body.
func graphQLServer(t *testing.T, handler func(w http.ResponseWriter, body []byte)) (bodies *[]string) {
	t.Helper()
	var got []string
	server := setupAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/graphql" {
			t.Errorf("request = %s %s, want POST /graphql", r.Method, r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		got = append(got, string(body))
		handler(w, body)
	})
	t.Setenv("BUILDKITE_GRAPHQL_ENDPOINT", server.URL+"/graphql")
	return &got
}

func TestApiGraphQLQueryAndVariables(t *testing.T) {
	// Key order and the large integer show that the body is not re-encoded.
	const response = `{"data":{"zeta":1,"pipeline":{"id":12345678901234567890}}}`
	bodies := graphQLServer(t, func(w http.ResponseWriter, body []byte) {
		_, _ = w.Write([]byte(response))
	})

	const query = `query($slug: ID!, $first: Int) { pipeline(slug: $slug) { id } }`
	out, err := runAPI(t, "graphql", "-f", "query="+query, "-F", "slug={org}/app", "-F", "first=5")
	if err != nil {
		t.Fatal(err)
	}
	if out != response {
		t.Errorf("stdout = %q, want %q", out, response)
	}
	want := `{"query":"query($slug: ID!, $first: Int) { pipeline(slug: $slug) { id } }","variables":{"first":5,"slug":"test-org/app"}}`
	if len(*bodies) != 1 || (*bodies)[0] != want {
		t.Errorf("request bodies = %q, want %q", *bodies, want)
	}
}

func TestApiGraphQLFileIsQueryField(t *testing.T) {
	bodies := graphQLServer(t, func(w http.ResponseWriter, body []byte) {
		_, _ = w.Write([]byte(`{"data":{}}`))
	})
	file := t.TempDir() + "/q.graphql"
	if err := os.WriteFile(file, []byte("{ viewer { id } }\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// An unnamed query is sent as written.
	if _, err := runAPI(t, "--file", file, "-F", "n=1"); err != nil {
		t.Fatal(err)
	}
	if want := `{"query":"{ viewer { id } }\n","variables":{"n":1}}`; len(*bodies) != 1 || (*bodies)[0] != want {
		t.Errorf("request bodies = %q, want %q", *bodies, want)
	}

	if _, err := runAPI(t, "--file", file, "-f", "query={ x }"); err == nil || !strings.Contains(err.Error(), "--file and a query field") {
		t.Errorf("--file with query field: error = %v, want conflict", err)
	}
}

func TestApiGraphQLNeedsQuery(t *testing.T) {
	graphQLServer(t, func(w http.ResponseWriter, body []byte) {
		t.Error("request sent without a query")
	})

	if _, err := runAPI(t, "graphql", "-f", "slug=x"); err == nil || !strings.Contains(err.Error(), "need a query") {
		t.Fatalf("Run() error = %v, want missing query error", err)
	}
}

func TestApiGraphQLDataIsSentUnchanged(t *testing.T) {
	const request = `{"query": "{ viewer { id } }", "operationName": null}`
	bodies := graphQLServer(t, func(w http.ResponseWriter, body []byte) {
		_, _ = w.Write([]byte(`{"data":{}}`))
	})

	if _, err := runAPI(t, "graphql", "--data", request); err != nil {
		t.Fatal(err)
	}
	if len(*bodies) != 1 || (*bodies)[0] != request {
		t.Errorf("request bodies = %q, want %q", *bodies, request)
	}
}

func TestApiGraphQLErrors(t *testing.T) {
	const body = `{"data":{"pipeline":null},"errors":[{"message":"Pipeline not found"},{"message":"second"}]}`
	graphQLServer(t, func(w http.ResponseWriter, _ []byte) {
		_, _ = w.Write([]byte(body))
	})

	out, err := runAPI(t, "graphql", "-f", "query={ pipeline(slug: \"x\") { id } }", "--jq", ".data")
	if err == nil || !strings.HasPrefix(err.Error(), "GraphQL error: Pipeline not found (and 1 more) (POST ") {
		t.Errorf("error = %v, want GraphQL error summary", err)
	}
	// The whole response is written, data included, even with --jq.
	if out != body {
		t.Errorf("stdout = %q, want the full response", out)
	}
}

func TestApiGraphQLHTTPError(t *testing.T) {
	const body = `{"errors":[{"message":"Authentication required"}]}`
	graphQLServer(t, func(w http.ResponseWriter, _ []byte) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(body))
	})

	out, err := runAPI(t, "graphql", "-f", "query={ viewer { id } }")
	if err == nil || !strings.HasPrefix(err.Error(), "HTTP 401 Unauthorized: Authentication required (POST ") {
		t.Errorf("error = %v, want HTTP 401 summary", err)
	}
	if out != body {
		t.Errorf("stdout = %q, want the error body", out)
	}
}

const paginatedQuery = `query($endCursor: String) { pipelines(first: 2, after: $endCursor) { pageInfo { hasNextPage endCursor } edges { node { slug } } } }`

// pagedGraphQL answers the first request with a page that has a next cursor
// and the request for that cursor with the last page.
func pagedGraphQL(t *testing.T) (bodies *[]string) {
	t.Helper()
	return graphQLServer(t, func(w http.ResponseWriter, body []byte) {
		var req struct {
			Variables map[string]any `json:"variables"`
		}
		_ = json.Unmarshal(body, &req)
		if req.Variables["endCursor"] == "c1" {
			_, _ = w.Write([]byte(`{"data":{"pipelines":{"pageInfo":{"hasNextPage":false,"endCursor":"c2"},"edges":[{"node":{"slug":"c"}}]}}}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":{"pipelines":{"pageInfo":{"hasNextPage":true,"endCursor":"c1"},"edges":[{"node":{"slug":"a"}},{"node":{"slug":"b"}}]}}}`))
	})
}

func TestApiGraphQLPaginate(t *testing.T) {
	bodies := pagedGraphQL(t)

	out, err := runAPI(t, "graphql", "--paginate", "-f", "query="+paginatedQuery, "--jq", ".data.pipelines.edges[].node.slug")
	if err != nil {
		t.Fatal(err)
	}
	if out != "a\nb\nc\n" {
		t.Errorf("stdout = %q, want the slugs from both pages", out)
	}
	if len(*bodies) != 2 || strings.Contains((*bodies)[0], "endCursor\":") || !strings.Contains((*bodies)[1], `"variables":{"endCursor":"c1"}`) {
		t.Errorf("request bodies = %q, want no cursor, then endCursor c1", *bodies)
	}
}

func TestApiGraphQLPaginateWritesPagesOnePerLine(t *testing.T) {
	pagedGraphQL(t)

	out, err := runAPI(t, "graphql", "--paginate", "-f", "query="+paginatedQuery)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(out, "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"slug":"a"`) || !strings.Contains(lines[1], `"slug":"c"`) {
		t.Fatalf("stdout = %q, want one page per line", out)
	}
	for _, line := range lines {
		if !json.Valid([]byte(line)) {
			t.Errorf("line %q is not valid JSON", line)
		}
	}
}

func TestApiGraphQLPaginateSlurp(t *testing.T) {
	pagedGraphQL(t)

	out, err := runAPI(t, "graphql", "--paginate", "--slurp", "-f", "query="+paginatedQuery)
	if err != nil {
		t.Fatal(err)
	}
	var pages []json.RawMessage
	if err := json.Unmarshal([]byte(out), &pages); err != nil || len(pages) != 2 {
		t.Errorf("stdout = %q, want an array of the 2 pages", out)
	}
}

func TestApiGraphQLPaginateErrors(t *testing.T) {
	graphQLServer(t, func(w http.ResponseWriter, _ []byte) {
		_, _ = w.Write([]byte(`{"data":{"viewer":{"id":"1"}}}`))
	})

	for _, query := range []string{"{ viewer { id } }", "query($endCursorX: String) { viewer { id } }"} {
		if _, err := runAPI(t, "graphql", "--paginate", "-f", "query="+query); err == nil || !strings.Contains(err.Error(), "declare $endCursor") {
			t.Errorf("query %q: error = %v, want missing $endCursor error", query, err)
		}
	}

	out, err := runAPI(t, "graphql", "--paginate", "-f", "query=query($endCursor: String) { viewer { id } }")
	if err == nil || !strings.Contains(err.Error(), "found no pageInfo") || out != `{"data":{"viewer":{"id":"1"}}}` {
		t.Errorf("response without pageInfo: stdout = %q, error = %v, want the page and an error", out, err)
	}
}

func TestApiGraphQLPaginateStopsOnRepeatedCursor(t *testing.T) {
	var bodies *[]string
	bodies = graphQLServer(t, func(w http.ResponseWriter, _ []byte) {
		if len(*bodies) > 5 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"data":{"p":{"pageInfo":{"hasNextPage":true,"endCursor":"same"}}}}`))
	})

	out, err := runAPI(t, "graphql", "--paginate", "-f", "query="+paginatedQuery, "--jq", ".data.p.pageInfo.endCursor")
	if err != nil {
		t.Fatal(err)
	}
	// The second response repeats the first, so it is not written.
	if len(*bodies) != 2 || out != "same\n" {
		t.Errorf("stdout = %q after %d requests, want one page after 2", out, len(*bodies))
	}

	// With --include, the repeated page's headers are not written either.
	*bodies = nil
	out, err = runAPI(t, "graphql", "--paginate", "--include", "-f", "query="+paginatedQuery)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(out, "HTTP/1.1 200 OK") != 1 || !strings.HasSuffix(out, `"endCursor":"same"}}}}`) {
		t.Errorf("stdout = %q, want one header block and one page", out)
	}
}

func TestFindPageInfo(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		body           string
		hasNext, found bool
		cursor         string
	}{
		"first in document order": {`{"data":{"a":[{"x":1},{"pageInfo":{"hasNextPage":true,"endCursor":"first"}}],"b":{"pageInfo":{"hasNextPage":false,"endCursor":"second"}}}}`, true, true, "first"},
		"first of two siblings":   {`{"data":{"a":{"pageInfo":{"hasNextPage":true,"endCursor":"first"}},"b":{"pageInfo":{"hasNextPage":false,"endCursor":"second"}}}}`, true, true, "first"},
		"last page":               {`{"data":{"p":{"pageInfo":{"hasNextPage":false,"endCursor":"x"}}}}`, false, true, "x"},
		"missing":                 {`{"data":{"p":{"edges":[]}}}`, false, false, ""},
		"not JSON":                {`not json`, false, false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			hasNext, cursor, found := findPageInfo([]byte(tc.body))
			if hasNext != tc.hasNext || cursor != tc.cursor || found != tc.found {
				t.Errorf("findPageInfo() = %v, %q, %v, want %v, %q, %v", hasNext, cursor, found, tc.hasNext, tc.cursor, tc.found)
			}
		})
	}
}

func TestApiGraphQLOperationName(t *testing.T) {
	bodies := graphQLServer(t, func(w http.ResponseWriter, _ []byte) {
		_, _ = w.Write([]byte(`{"data":{}}`))
	})
	const doc = "query First { viewer { id } }\nquery Second { viewer { id } }\n"
	file := t.TempDir() + "/q.graphql"
	if err := os.WriteFile(file, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}

	// --file with several operations runs the first one, as it did before.
	if _, err := runAPI(t, "--file", file); err != nil {
		t.Fatal(err)
	}
	// An operationName field picks another one and is not a variable.
	if _, err := runAPI(t, "graphql", "-F", "query=@"+file, "-f", "operationName=Second"); err != nil {
		t.Fatal(err)
	}
	// One operation needs no name.
	if _, err := runAPI(t, "graphql", "-f", "query={ viewer { id } }"); err != nil {
		t.Fatal(err)
	}

	var got []map[string]any
	for _, b := range *bodies {
		var req map[string]any
		_ = json.Unmarshal([]byte(b), &req)
		got = append(got, req)
	}
	if len(got) != 3 || got[0]["operationName"] != "First" || got[1]["operationName"] != "Second" || got[1]["variables"] != nil {
		t.Errorf("request bodies = %q, want First, then Second with no variables", *bodies)
	}
	if _, ok := got[2]["operationName"]; ok {
		t.Errorf("single operation request = %q, want no operationName", (*bodies)[2])
	}
}

func TestApiGraphQLPaginateReportsErrorsOnRepeatedCursor(t *testing.T) {
	const second = `{"data":{"p":{"pageInfo":{"hasNextPage":true,"endCursor":"same"}}},"errors":[{"message":"partial failure"}]}`
	var bodies *[]string
	bodies = graphQLServer(t, func(w http.ResponseWriter, _ []byte) {
		if len(*bodies) > 1 {
			_, _ = w.Write([]byte(second))
			return
		}
		_, _ = w.Write([]byte(`{"data":{"p":{"pageInfo":{"hasNextPage":true,"endCursor":"same"}}}}`))
	})

	out, err := runAPI(t, "graphql", "--paginate", "-f", "query="+paginatedQuery)
	if err == nil || !strings.Contains(err.Error(), "partial failure") || !strings.HasSuffix(out, second) {
		t.Errorf("stdout = %q, error = %v, want the error response and a failure", out, err)
	}
}
