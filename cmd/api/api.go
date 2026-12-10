package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Khan/genqlient/graphql"
	"github.com/alecthomas/kong"
	"github.com/buildkite/cli/v3/internal/cli"
	httpClient "github.com/buildkite/cli/v3/internal/http"
	"github.com/buildkite/cli/v3/pkg/cmd/factory"
	"github.com/buildkite/cli/v3/pkg/cmd/validation"
	buildkite "github.com/buildkite/go-buildkite/v5"
	"github.com/mattn/go-isatty"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
)

type ApiCmd struct {
	Endpoint  string   `arg:"" optional:"" help:"API endpoint to call"`
	Method    string   `help:"HTTP method to use" short:"X"`
	Headers   []string `help:"Headers to include in the request" short:"H" sep:"none"`
	Data      string   `help:"Data to send in the request body; use - to read from stdin" short:"d"`
	Analytics bool     `help:"Use the Test Analytics endpoint"`
	File      string   `help:"File containing GraphQL query" short:"f"`
}

func (c *ApiCmd) Help() string {
	return `
Interact with either the REST or GraphQL Buildkite APIs.

The endpoint is one of:
  - a path in the current organization, such as /pipelines
    (paths that start with /suites use the Test Engine API)
  - a path from the API root, such as /v2/user or /v2/access-token
  - a full URL on the configured REST API host, such as a "url" value
    from an earlier response

The response body is written to stdout unchanged. JSON is indented when
stdout is a terminal. When the API returns an HTTP error, the error body is
written to stdout, a summary is written to stderr, and the exit code is 1.

Examples:
  # To get a build
  $ bk api /pipelines/example-pipeline/builds/420

  # To get the current user
  $ bk api /v2/user

  # To create a pipeline
  $ bk api --method POST /pipelines --data '
  {
    "name": "My Cool Pipeline",
    "repository": "git@github.com:acme-inc/my-pipeline.git",
    "configuration": "steps:\n - command: env"
  }
  '

  # To create a pipeline with a body from stdin
  $ cat pipeline.json | bk api /pipelines --data -

  # To update a cluster
  $ bk api --method PUT /clusters/CLUSTER_UUID --data '
  {
    "name": "My Updated Cluster"
  }
  '

  # To get all test suites
  $ bk api --analytics /suites

  # Run GraphQL query from file
  $ bk api --file get_build.graphql
`
}

// stdout and stdoutIsTerminal are variables so that tests can capture output.
// stdout is a function so that it gets the current os.Stdout.
var (
	stdout           = func() io.Writer { return os.Stdout }
	stdoutIsTerminal = func() bool {
		return isatty.IsTerminal(os.Stdout.Fd()) || isatty.IsCygwinTerminal(os.Stdout.Fd())
	}
)

// buildFullEndpoint constructs the full API endpoint path with organization prefix
func buildFullEndpoint(endpoint, orgSlug string, isAnalytics bool) string {
	// Default to root if empty
	if endpoint == "" {
		endpoint = "/"
	}

	// Ensure endpoint starts with a leading slash
	if !strings.HasPrefix(endpoint, "/") {
		endpoint = "/" + endpoint
	}

	// Analytics endpoints begin with /suites
	isAnalytics = isAnalytics || strings.HasPrefix(endpoint, "/suites")

	var endpointPrefix string
	if isAnalytics {
		endpointPrefix = fmt.Sprintf("v2/analytics/organizations/%s", orgSlug)
	} else {
		endpointPrefix = fmt.Sprintf("v2/organizations/%s", orgSlug)
	}

	return endpointPrefix + endpoint
}

// resolveEndpoint returns the URL or API-root-relative path to request.
// A full URL must use the configured REST API origin, because the token is
// sent with every request.
func resolveEndpoint(endpoint, orgSlug string, isAnalytics bool, baseURL *url.URL) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", fmt.Errorf("invalid endpoint %q: %w", endpoint, err)
	}
	if u.IsAbs() {
		if u.Scheme != baseURL.Scheme || u.Host != baseURL.Host {
			return "", fmt.Errorf("endpoint %q is not on the configured REST API host %s://%s", endpoint, baseURL.Scheme, baseURL.Host)
		}
		return endpoint, nil
	}

	path := strings.TrimPrefix(endpoint, "/")
	if path == "v2" || strings.HasPrefix(path, "v2/") || strings.HasPrefix(path, "v2?") {
		return path, nil
	}

	return buildFullEndpoint(endpoint, orgSlug, isAnalytics), nil
}

func (c *ApiCmd) Run(kongCtx *kong.Context, globals cli.GlobalFlags) error {
	notify := func(attempt int, delay time.Duration) {
		if !globals.EnableDebug() {
			return
		}
		// go-buildkite reports a zero delay when it has no retries left.
		if delay == 0 {
			fmt.Fprintf(os.Stderr, "WARNING: Rate limit exceeded, no retries left (attempt %d)\n", attempt)
			return
		}
		delay = delay.Round(time.Millisecond)
		fmt.Fprintf(os.Stderr, "WARNING: Rate limit exceeded, retrying in %v @ %q (attempt %d)\n", delay, time.Now().Add(delay).Format(time.RFC3339), attempt)
	}

	opts := []factory.FactoryOpt{
		factory.WithDebug(globals.EnableDebug()),
		factory.WithRESTClientOptions(buildkite.WithRateLimitNotify(notify)),
	}
	// The GraphQL client has no retry of its own, so file queries keep the
	// rate limit transport. REST requests use the go-buildkite retry only.
	if c.File != "" {
		rl := httpClient.NewRateLimitTransport(nil)
		rl.MaxRetryDelay = 60 * time.Second
		rl.OnRateLimit = func(attempt int, delay time.Duration) {
			if globals.EnableDebug() {
				fmt.Fprintf(os.Stderr, "WARNING: Rate limit exceeded, retrying in %v @ %q (attempt %d)\n", delay, time.Now().Add(delay).Format(time.RFC3339), attempt+1)
			}
		}
		opts = append(opts, factory.WithTransport(rl))
	}

	f, err := factory.New(opts...)
	if err != nil {
		return err
	}

	f.SkipConfirm = globals.SkipConfirmation()
	f.NoInput = globals.DisableInput()
	f.Quiet = globals.IsQuiet()

	if err := validation.ValidateConfiguration(f.Config, kongCtx.Command()); err != nil {
		return err
	}

	// Handle GraphQL file queries
	if c.File != "" {
		return c.handleGraphQLQuery(context.Background(), f)
	}

	// Determine HTTP method: default to GET, but use POST if data is provided and method not explicitly set
	method := c.Method
	if method == "" {
		if c.Data != "" {
			method = "POST"
		} else {
			method = "GET"
		}
	}

	customHeaders := make(http.Header)
	for _, header := range c.Headers {
		key, value, ok := strings.Cut(header, ":")
		if !ok || strings.TrimSpace(key) == "" {
			return fmt.Errorf("invalid header %q: expected format \"Key: Value\"", header)
		}
		customHeaders.Add(strings.TrimSpace(key), strings.TrimSpace(value))
	}

	endpoint, err := resolveEndpoint(c.Endpoint, f.Config.OrganizationSlug(), c.Analytics, f.RestAPIClient.BaseURL)
	if err != nil {
		return err
	}

	// The body is sent unchanged. A bytes.Reader lets the client replay it
	// when it retries after a rate limit response.
	var body io.Reader
	if c.Data != "" {
		data := []byte(c.Data)
		if c.Data == "-" {
			data, err = io.ReadAll(os.Stdin)
			if err != nil {
				return fmt.Errorf("error reading request body from stdin: %w", err)
			}
		}
		body = bytes.NewReader(data)
	}

	req, err := f.RestAPIClient.NewRequest(context.Background(), method, endpoint, body)
	if err != nil {
		return fmt.Errorf("error creating request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for key, values := range customHeaders {
		req.Header[key] = values
	}

	var response bytes.Buffer
	if _, err := f.RestAPIClient.Do(req, &response); err != nil {
		var apiErr *buildkite.ErrorResponse
		if !errors.As(err, &apiErr) || apiErr.Response == nil {
			return fmt.Errorf("error making request: %w", err)
		}
		if err := writeBody(apiErr.RawBody); err != nil {
			return err
		}
		// go-buildkite treats every status outside 2xx as an error, but a
		// 3xx that was not followed, such as 304 Not Modified, is a success.
		if apiErr.Response.StatusCode < 400 {
			return nil
		}
		summary := "HTTP " + apiErr.Response.Status
		if apiErr.Message != "" {
			summary += ": " + apiErr.Message
		}
		// RawBody is nil only when reading the error body failed.
		if apiErr.RawBody == nil {
			return fmt.Errorf("%s (%s %s): %w", summary, method, req.URL.Redacted(), err)
		}
		return fmt.Errorf("%s (%s %s)", summary, method, req.URL.Redacted())
	}

	return writeBody(response.Bytes())
}

// writeBody writes a response body to stdout. The body is unchanged unless
// stdout is a terminal, where JSON is indented for people to read.
func writeBody(body []byte) error {
	if len(body) == 0 {
		return nil
	}
	if stdoutIsTerminal() {
		var pretty bytes.Buffer
		if json.Indent(&pretty, body, "", "  ") == nil {
			body = pretty.Bytes()
		}
		if !bytes.HasSuffix(body, []byte("\n")) {
			body = append(body, '\n')
		}
	}
	if _, err := stdout().Write(body); err != nil {
		return fmt.Errorf("error writing response: %w", err)
	}
	return nil
}

func (c *ApiCmd) handleGraphQLQuery(ctx context.Context, f *factory.Factory) error {
	// Read the GraphQL query from file
	queryBytes, err := os.ReadFile(c.File)
	if err != nil {
		return fmt.Errorf("error reading GraphQL query file %s: %w", c.File, err)
	}

	// Validate and parse GraphQL query
	query := strings.TrimSpace(string(queryBytes))
	if query == "" {
		return fmt.Errorf("GraphQL query file %s is empty", c.File)
	}

	doc, err := parser.ParseQuery(&ast.Source{Input: query})
	if err != nil {
		return fmt.Errorf("invalid GraphQL query: %w", err)
	}

	// Validate that we have at least one operation
	if len(doc.Operations) == 0 {
		return fmt.Errorf("GraphQL query must contain at least one operation (query, mutation, or subscription)")
	}

	// Extract and validate operation name (Buildkite GraphQL API requires named operations)
	opName := doc.Operations[0].Name
	if opName == "" {
		return fmt.Errorf("GraphQL operation must have a name when using file input. Please add a name after the operation type, e.g., 'query MyQuery { ... }'")
	}

	// Create GraphQL request using the existing client infrastructure
	req := &graphql.Request{
		OpName: opName,
		Query:  query,
	}

	// Use a generic response type for raw queries
	resp := &graphql.Response{Data: new(interface{})}

	// Use the existing GraphQL client
	if err = f.GraphQLClient.MakeRequest(ctx, req, resp); err != nil {
		return fmt.Errorf("error making GraphQL request: %w", err)
	}

	// Format and print the response
	responseBytes, err := json.Marshal(resp)
	if err != nil {
		return fmt.Errorf("error marshaling response: %w", err)
	}

	var prettyJSON bytes.Buffer
	if err = json.Indent(&prettyJSON, responseBytes, "", "  "); err != nil {
		return fmt.Errorf("error formatting JSON response: %w", err)
	}

	fmt.Println(prettyJSON.String())
	return nil
}
