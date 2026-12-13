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
	"sort"
	"strings"
	"time"

	"github.com/alecthomas/kong"
	"github.com/buildkite/cli/v3/internal/cli"
	httpClient "github.com/buildkite/cli/v3/internal/http"
	"github.com/buildkite/cli/v3/pkg/cmd/factory"
	"github.com/buildkite/cli/v3/pkg/cmd/validation"
	buildkite "github.com/buildkite/go-buildkite/v5"
	"github.com/itchyny/gojq"
	"github.com/mattn/go-isatty"
)

type ApiCmd struct {
	Endpoint  string   `arg:"" optional:"" help:"API endpoint to call, or graphql for a GraphQL request"`
	Method    string   `help:"HTTP method to use (default GET, or POST when a body, or fields without --paginate, are given)" short:"X"`
	RawFields []string `help:"Add a string parameter in key=value format" short:"f" name:"raw-field" sep:"none"`
	Fields    []string `help:"Add a typed parameter in key=value format; true, false, null and integers are converted, @file reads a file, @- reads stdin" short:"F" name:"field" sep:"none"`
	Headers   []string `help:"Headers to include in the request" short:"H" sep:"none" aliases:"header"`
	Data      string   `help:"Data to send in the request body; use - to read from stdin" short:"d"`
	Input     string   `help:"File to send as the request body; use - to read from stdin. Fields then go in the query string"`
	Paginate  bool     `help:"Request every page of results: REST follows the Link header (GET only), GraphQL follows pageInfo.endCursor"`
	Slurp     bool     `help:"With --paginate, write one JSON array that holds every page"`
	JQ        string   `help:"Filter the response with a jq expression" name:"jq"`
	Include   bool     `help:"Write the HTTP status line and response headers before the body" short:"i"`
	Silent    bool     `help:"Do not write the response body"`
	Analytics bool     `help:"Use the Test Analytics endpoint"`
	File      string   `help:"File containing GraphQL query; the same as graphql -F query=@file" hidden:""`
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
  - graphql, which sends a GraphQL request

The endpoint can contain {org}, which is replaced with the organization slug.

Fields add parameters to the request. For GET requests, and when --input is
given, fields go in the query string. Otherwise they go in a JSON body.
With --paginate, the method defaults to GET, so fields go in the query string.
-f/--raw-field always sends a string. -F/--field converts true, false, null
and integers, reads @file or @- (stdin), and replaces {org}. Keys can nest:
"key[sub]=value" sets an object, and "key[]=value" adds to an array.

The response body is written to stdout unchanged. JSON is indented when
stdout is a terminal. When the API returns an HTTP error, the error body is
written to stdout, a summary is written to stderr, and the exit code is 1.

For graphql, the query field holds the query, the operationName field
selects an operation, and all other fields are variables. When the query
holds several operations and no operationName is given, the first one
runs. --data or --input can send the whole request body instead. A
response with GraphQL errors is written to stdout in full, and the exit
code is 1. With --paginate, the query must declare $endCursor and select
pageInfo { hasNextPage endCursor }. The first pageInfo in the response is
used, so select it before any nested connections.

With --paginate and without --include, pages that are JSON arrays are merged
into one array, and other pages, such as GraphQL pages, are written one JSON
document per line. --jq runs on each page. String results are
written without quotes.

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

  # To list running builds, with only their numbers
  $ bk api /builds -X GET -f state=running --jq '.[].number'

  # To list every pipeline in the organization
  $ bk api /pipelines --paginate --jq '.[].slug'

  # To create a build with typed fields
  $ bk api /pipelines/my-pipeline/builds -f commit=HEAD -f branch=main \
      -F env[DEPLOY]=true -F meta_data[ticket]=123

  # To show the response headers, such as rate limit headers
  $ bk api /v2/user --include

  # To get all test suites
  $ bk api --analytics /suites

  # Run a GraphQL query
  $ bk api graphql -f query='query { viewer { user { name } } }'

  # Run a GraphQL query from a file, with variables
  $ bk api graphql -F query=@get_build.graphql -F slug={org}/my-pipeline/42

  # Get every pipeline with GraphQL pagination
  $ bk api graphql --paginate -F query='
    query($endCursor: String) {
      organization(slug: "{org}") {
        pipelines(first: 100, after: $endCursor) {
          pageInfo { hasNextPage endCursor }
          edges { node { slug } }
        }
      }
    }' --jq '.data.organization.pipelines.edges[].node.slug'
`
}

// stdout, stderr and stdoutIsTerminal are variables so that tests can capture
// output. They are functions so that they get the current os.Stdout and os.Stderr.
var (
	stdout           = func() io.Writer { return os.Stdout }
	stderr           = func() io.Writer { return os.Stderr }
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
	if err := c.validateFlags(); err != nil {
		return err
	}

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
	// GraphQL requests do not go through go-buildkite, so they use the rate
	// limit transport. REST requests use the go-buildkite retry only.
	if c.isGraphQL() {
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
	f.NoInput = f.NoInput || globals.DisableInput()
	f.Quiet = f.Quiet || globals.IsQuiet()

	if err := validation.ValidateConfiguration(f.Config, kongCtx.Command()); err != nil {
		return err
	}

	var jq *gojq.Code
	if c.JQ != "" {
		query, err := gojq.Parse(c.JQ)
		if err != nil {
			return fmt.Errorf("invalid --jq expression: %w", err)
		}
		if jq, err = gojq.Compile(query); err != nil {
			return fmt.Errorf("invalid --jq expression: %w", err)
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

	orgSlug := f.Config.OrganizationSlug()
	if c.isGraphQL() {
		return c.runGraphQL(f, orgSlug, jq, customHeaders)
	}

	params, err := parseFields(c.RawFields, c.Fields, orgSlug, os.Stdin)
	if err != nil {
		return err
	}

	method := strings.ToUpper(c.Method)
	if method == "" {
		method = http.MethodGet
		// Only GET can paginate, so with --paginate fields go in the query
		// string, as they do with -X GET.
		if c.Data != "" || c.Input != "" || (len(params) > 0 && !c.Paginate) {
			method = http.MethodPost
		}
	}
	if c.Paginate && method != http.MethodGet {
		return fmt.Errorf("--paginate only works with GET requests")
	}

	endpoint, err := resolveEndpoint(strings.ReplaceAll(c.Endpoint, "{org}", orgSlug), orgSlug, c.Analytics, f.RestAPIClient.BaseURL)
	if err != nil {
		return err
	}

	// The body is sent unchanged. A bytes.Reader lets the client replay it
	// when it retries after a rate limit response.
	var body []byte
	switch {
	case c.Data == "-" || c.Input == "-":
		if body, err = io.ReadAll(os.Stdin); err != nil {
			return fmt.Errorf("error reading request body from stdin: %w", err)
		}
	case c.Data != "":
		body = []byte(c.Data)
	case c.Input != "":
		if body, err = os.ReadFile(c.Input); err != nil {
			return fmt.Errorf("error reading request body: %w", err)
		}
	}
	if len(params) > 0 {
		if method == http.MethodGet || c.Input != "" {
			if endpoint, err = addQuery(endpoint, params); err != nil {
				return err
			}
		} else if body, err = json.Marshal(params); err != nil {
			return fmt.Errorf("error encoding fields: %w", err)
		}
	}

	// With --include, each page is written after its own headers, so array
	// pages are not merged.
	paginate := c.Paginate && !c.Include
	out := &output{jq: jq, merge: paginate, slurp: c.Slurp, silent: c.Silent, lines: paginate}
	requested := map[string]bool{}
	for endpoint != "" {
		var reqBody io.Reader
		if body != nil {
			reqBody = bytes.NewReader(body)
		}
		req, err := f.RestAPIClient.NewRequest(context.Background(), method, endpoint, reqBody)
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

		// Compare the URL as sent, so relative Link URLs are caught too.
		if requested[req.URL.String()] {
			break
		}
		requested[req.URL.String()] = true

		var page bytes.Buffer
		resp, err := f.RestAPIClient.Do(req, &page)
		if err != nil {
			var apiErr *buildkite.ErrorResponse
			if !errors.As(err, &apiErr) || apiErr.Response == nil {
				return errors.Join(out.flush(), fmt.Errorf("error making request: %w", err))
			}
			if err := out.flush(); err != nil {
				return err
			}
			if c.Include {
				if err := writeHeaders(apiErr.Response); err != nil {
					return err
				}
			}
			if !c.Silent {
				if err := out.write(apiErr.RawBody); err != nil {
					return err
				}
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

		if c.Include {
			if err := writeHeaders(resp.Response); err != nil {
				return err
			}
		}
		if err := out.page(page.Bytes()); err != nil {
			return err
		}

		next := ""
		if c.Paginate {
			next = nextLink(resp.Header.Values("Link"))
		}
		if next == "" {
			break
		}
		// The Link URL comes from the response, so it gets the same host
		// check as an endpoint argument.
		if endpoint, err = resolveEndpoint(next, orgSlug, false, f.RestAPIClient.BaseURL); err != nil {
			return errors.Join(out.flush(), err)
		}
	}

	return out.flush()
}

// validateFlags rejects flag combinations that have no clear meaning.
func (c *ApiCmd) validateFlags() error {
	hasFields := len(c.RawFields) > 0 || len(c.Fields) > 0
	if c.isGraphQL() {
		switch {
		case c.File != "" && c.Endpoint != "" && !isGraphQLEndpoint(c.Endpoint):
			return fmt.Errorf("--file sends a GraphQL request, so it cannot be used with the endpoint %q", c.Endpoint)
		case c.File != "" && (c.Data != "" || c.Input != ""):
			return fmt.Errorf("--file cannot be used with --data or --input")
		case c.Analytics:
			return fmt.Errorf("--analytics cannot be used with GraphQL requests")
		case c.Method != "" && !strings.EqualFold(c.Method, http.MethodPost):
			return fmt.Errorf("GraphQL requests always use POST")
		case c.Data != "" && hasFields:
			return fmt.Errorf("--data sends the whole GraphQL request, so it cannot be used with fields")
		case c.Input != "" && hasFields:
			return fmt.Errorf("--input sends the whole GraphQL request, so it cannot be used with fields")
		case c.Paginate && (c.Data != "" || c.Input != ""):
			return fmt.Errorf("--paginate needs the GraphQL query in fields, not in --data or --input")
		}
	}

	switch {
	case c.Slurp && c.Include:
		return fmt.Errorf("--slurp cannot be used with --include")
	case c.Data != "" && c.Input != "":
		return fmt.Errorf("--data and --input cannot be used together")
	case c.Data != "" && hasFields:
		return fmt.Errorf("--data cannot be used with fields; use --input to send a body with fields in the query string")
	case c.Slurp && !c.Paginate:
		return fmt.Errorf("--slurp requires --paginate")
	case c.Slurp && c.JQ != "":
		return fmt.Errorf("--slurp cannot be used with --jq")
	}

	stdinUsers := 0
	if c.Data == "-" || c.Input == "-" {
		stdinUsers++
	}
	for _, field := range c.Fields {
		if _, value, _ := strings.Cut(field, "="); value == "@-" {
			stdinUsers++
		}
	}
	if stdinUsers > 1 {
		return fmt.Errorf("only one of --data, --input or a field can read from stdin")
	}
	return nil
}

// nextLink returns the rel="next" URL from Link response headers. Each link
// is "<URL>; param; param", so the URL can contain commas.
func nextLink(headers []string) string {
	for _, header := range headers {
		for {
			open := strings.Index(header, "<")
			end := strings.Index(header, ">")
			if open < 0 || end < open {
				break
			}
			target := header[open+1 : end]
			header = header[end+1:]
			attrs := header
			if i := strings.Index(attrs, "<"); i >= 0 {
				attrs = attrs[:i]
			}
			for _, attr := range strings.Split(attrs, ";") {
				name, value, ok := strings.Cut(strings.TrimSpace(attr), "=")
				if !ok || !strings.EqualFold(strings.TrimSpace(name), "rel") {
					continue
				}
				for _, rel := range strings.Fields(strings.Trim(strings.TrimSpace(value), `",`)) {
					if strings.EqualFold(rel, "next") {
						return target
					}
				}
			}
		}
	}
	return ""
}

// output writes response pages to stdout. Pages that are JSON arrays are
// merged into one array when paginating, and --slurp wraps all pages in one
// array, so both need flush after the last page. With lines, each document
// is compacted and goes on its own line, so the pages parse as JSON Lines.
type output struct {
	jq                          *gojq.Code
	merge, slurp, silent, lines bool
	written                     bool
	items                       []json.RawMessage
	pages                       []json.RawMessage
}

// write writes one document to stdout.
func (o *output) write(body []byte) error {
	if !o.lines || len(body) == 0 {
		return writeBody(body)
	}
	var compact bytes.Buffer
	if json.Compact(&compact, body) == nil {
		body = compact.Bytes()
	}
	// On a terminal, writeBody already ends each document with a newline.
	if o.written && !stdoutIsTerminal() {
		if _, err := io.WriteString(stdout(), "\n"); err != nil {
			return fmt.Errorf("error writing response: %w", err)
		}
	}
	o.written = true
	return writeBody(body)
}

func (o *output) page(body []byte) error {
	if o.silent || len(body) == 0 {
		return nil
	}
	if o.slurp {
		if !json.Valid(body) {
			return fmt.Errorf("--slurp requires JSON responses")
		}
		o.pages = append(o.pages, body)
		return nil
	}
	if o.jq != nil {
		return runJQ(o.jq, body)
	}
	if o.merge {
		var items []json.RawMessage
		if json.Unmarshal(body, &items) == nil {
			if o.items == nil {
				o.items = []json.RawMessage{}
			}
			o.items = append(o.items, items...)
			return nil
		}
	}
	return o.write(body)
}

func (o *output) flush() error {
	var merged []json.RawMessage
	switch {
	case o.pages != nil:
		merged, o.pages = o.pages, nil
	case o.items != nil:
		merged, o.items = o.items, nil
	default:
		return nil
	}
	b, err := json.Marshal(merged)
	if err != nil {
		return fmt.Errorf("error merging pages: %w", err)
	}
	return o.write(b)
}

// runJQ writes each result of the jq program on its own line. Strings are
// written without quotes, as with jq -r.
func runJQ(code *gojq.Code, body []byte) error {
	// json.Number keeps large integers exact.
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var input any
	if err := dec.Decode(&input); err != nil {
		return fmt.Errorf("--jq requires a JSON response: %w", err)
	}

	var out bytes.Buffer
	iter := code.Run(input)
	for {
		v, ok := iter.Next()
		if !ok {
			break
		}
		if err, ok := v.(error); ok {
			// Results before the error are still written, as jq does.
			if _, werr := stdout().Write(out.Bytes()); werr != nil {
				return fmt.Errorf("error writing response: %w", werr)
			}
			// halt stops with exit code 0. halt_error stops with a non-zero
			// exit code, which is a failure even when its value is null.
			var halt *gojq.HaltError
			if errors.As(err, &halt) {
				if halt.ExitCode() == 0 {
					// As in jq, halt_error(0) writes its value to stderr.
					if v := halt.Value(); v != nil {
						msg, ok := v.(string)
						if !ok {
							b, _ := gojq.Marshal(v)
							msg = string(b) + "\n"
						}
						fmt.Fprint(stderr(), msg)
					}
					return nil
				}
				if msg, ok := halt.Value().(string); ok {
					return errors.New(strings.TrimSuffix(msg, "\n"))
				}
				if halt.Value() == nil {
					return fmt.Errorf("--jq: halt_error with exit code %d", halt.ExitCode())
				}
			}
			return fmt.Errorf("--jq: %w", err)
		}
		if s, ok := v.(string); ok {
			out.WriteString(s)
		} else {
			b, err := gojq.Marshal(v)
			if err != nil {
				return fmt.Errorf("--jq: %w", err)
			}
			out.Write(b)
		}
		out.WriteByte('\n')
	}
	if _, err := stdout().Write(out.Bytes()); err != nil {
		return fmt.Errorf("error writing response: %w", err)
	}
	return nil
}

// writeHeaders writes the status line and headers of resp, as --include asks.
func writeHeaders(resp *http.Response) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s\n", resp.Proto, resp.Status)
	keys := make([]string, 0, len(resp.Header))
	for k := range resp.Header {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, v := range resp.Header[k] {
			fmt.Fprintf(&b, "%s: %s\n", k, v)
		}
	}
	b.WriteString("\n")
	if _, err := io.WriteString(stdout(), b.String()); err != nil {
		return fmt.Errorf("error writing response: %w", err)
	}
	return nil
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
