package factory

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"os"
	"regexp"
	"strings"

	"github.com/Khan/genqlient/graphql"
	"github.com/buildkite/cli/v3/cmd/version"
	"github.com/buildkite/cli/v3/internal/artifact"
	"github.com/buildkite/cli/v3/internal/config"
	bkhttp "github.com/buildkite/cli/v3/internal/http"
	"github.com/buildkite/cli/v3/pkg/keyring"
	buildkite "github.com/buildkite/go-buildkite/v5"
	git "github.com/go-git/go-git/v5"
)

var baseUserAgent string

type Factory struct {
	Config        *config.Config
	GitRepository *git.Repository
	HTTPClient    *http.Client
	GraphQLClient graphql.Client
	RestAPIClient *buildkite.Client
	Version       string
	SkipConfirm   bool
	NoInput       bool
	Quiet         bool
	NoPager       bool
	Debug         bool
}

// FactoryOpt is a functional option for configuring the Factory
type FactoryOpt func(*factoryConfig)

type factoryConfig struct {
	debug           bool
	orgOverride     string
	transport       http.RoundTripper
	userAgentSuffix string
	restClientOpts  []buildkite.ClientOpt
}

// WithDebug enables debug output for REST API calls
func WithDebug(debug bool) FactoryOpt {
	return func(c *factoryConfig) {
		c.debug = debug
	}
}

// WithOrgOverride overrides the configured organization slug for API token
// resolution. When set, the factory will use the token for this org instead
// of the currently selected org.
func WithOrgOverride(org string) FactoryOpt {
	return func(c *factoryConfig) {
		c.orgOverride = org
	}
}

// WithTransport sets a custom http.RoundTripper for the REST API client.
// It is composed with the debug transport when debug mode is enabled.
func WithTransport(t http.RoundTripper) FactoryOpt {
	return func(c *factoryConfig) {
		c.transport = t
	}
}

// WithRESTClientOptions adds options to the go-buildkite REST API client.
func WithRESTClientOptions(opts ...buildkite.ClientOpt) FactoryOpt {
	return func(c *factoryConfig) {
		c.restClientOpts = append(c.restClientOpts, opts...)
	}
}

// WithUserAgentSuffix appends an extra product token to the default user agent.
func WithUserAgentSuffix(suffix string) FactoryOpt {
	return func(c *factoryConfig) {
		c.userAgentSuffix = suffix
	}
}

// debugTransport logs HTTP traffic with selected credentials redacted.
// Arbitrary request and response content can still be sensitive.
type debugTransport struct {
	transport http.RoundTripper
}

const omittedRequestBody = "[request body omitted]"

func (d *debugTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// Save and restore the request body so that dumping it does not consume
	// the body before the real transport sends it. req.Clone() shares the
	// underlying Body reader, so DumpRequestOut on a clone drains the
	// original — leading to an empty/malformed request reaching the server.
	var bodyBytes []byte
	if req.Body != nil {
		var err error
		bodyBytes, err = io.ReadAll(req.Body)
		req.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("debug transport: reading request body: %w", err)
		}
		// Restore the body for the actual request
		req.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	}

	// Build a clone with its own copy of the body for dumping
	reqCopy := req.Clone(req.Context())
	// Omit all query values, including unknown or encoded credential names.
	// Clone has already copied URL, so the real request remains unchanged.
	reqCopy.URL.User = nil
	reqCopy.URL.RawQuery = ""
	reqCopy.URL.ForceQuery = false
	reqCopy.URL.Fragment = ""
	reqCopy.URL.RawFragment = ""
	redactHeaders(reqCopy.Header)
	// Trailers may contain credentials too; omit them from debug dumps only.
	reqCopy.Trailer = nil
	if bodyBytes != nil {
		reqCopy.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	}

	includeBody := !isClusterSecretValueRequest(req)
	if dump, err := httputil.DumpRequestOut(reqCopy, includeBody); err == nil {
		redacted := redactBody(string(dump))
		if !includeBody {
			redacted += "\n" + omittedRequestBody
		}
		fmt.Fprintf(os.Stderr, "DEBUG request uri=%s\n%s\n", reqCopy.URL, redacted)
	}

	resp, err := d.transport.RoundTrip(req)
	if err != nil {
		return resp, err
	}

	// Environment values may have arbitrary names, so field-name redaction
	// cannot protect them. Omit the whole body, including error responses.
	// Follow redirect ancestry so a different destination path stays protected.
	omitResponseBody := false
	for ancestor := req; ancestor != nil; {
		if strings.Contains(ancestor.URL.Path, "/jobs/") &&
			strings.HasSuffix(strings.TrimSuffix(ancestor.URL.Path, "/"), "/env") {
			omitResponseBody = true
			break
		}
		if ancestor.Response == nil {
			break
		}
		ancestor = ancestor.Response.Request
	}
	includeResponseBody := !omitResponseBody && !artifact.IsDownload(req.Context())
	respCopy := *resp
	respCopy.Header = resp.Header.Clone()
	redactHeaders(respCopy.Header)
	respCopy.Trailer = nil
	dump, dumpErr := httputil.DumpResponse(&respCopy, includeResponseBody)
	// DumpResponse restores the consumed body on the copy; return that reader
	// to the caller without changing the original headers or trailers.
	resp.Body = respCopy.Body
	if dumpErr == nil {
		redacted := redactBody(string(dump))
		if omitResponseBody {
			redacted += "\n[response body omitted]"
		} else if !includeResponseBody {
			redacted += "\n[artifact response body omitted]"
		}
		fmt.Fprintf(os.Stderr, "DEBUG response uri=%s\n%s\n", reqCopy.URL, redacted)
	}

	return resp, nil
}

func isClusterSecretValueRequest(req *http.Request) bool {
	path := strings.TrimSuffix(req.URL.Path, "/")
	if isClusterSecretValueTarget(req.Method, path) {
		return true
	}

	target := path
	if req.URL.RawQuery != "" {
		target += "?" + req.URL.RawQuery
	}
	if req.URL.Fragment != "" {
		target += "#" + req.URL.Fragment
	}
	return isClusterSecretValueTarget(req.Method, strings.TrimSuffix(target, "/"))
}

func isClusterSecretValueTarget(method, target string) bool {
	if !strings.Contains(target, "/clusters/") {
		return false
	}
	if method == http.MethodPost {
		return strings.HasSuffix(target, "/secrets")
	}
	return method == http.MethodPut && strings.Contains(target, "/secrets/") && strings.HasSuffix(target, "/value")
}

// sensitiveBodyPatterns matches token values in form-encoded request bodies
// and JSON response bodies that should be redacted in debug output.
// Allow JSON whitespace and escaped characters. The final backslash and closing
// quote are optional so truncated string values are also redacted.
var sensitiveBodyPatterns = regexp.MustCompile(
	`((?:refresh_token|access_token|code|code_verifier)=)[^&\s]+` +
		`|("(?:access_token|refresh_token|code|password|private_key|ssh_private_key)"\s*:\s*")(?:\\.|[^"\\])*\\?("?)`,
)

// redactBody replaces sensitive token values in HTTP dumps.
func redactBody(dump string) string {
	return sensitiveBodyPatterns.ReplaceAllStringFunc(dump, func(match string) string {
		// Form-encoded: key=value
		if idx := strings.IndexByte(match, '='); idx > 0 && !strings.HasPrefix(match, `"`) {
			return match[:idx+1] + "[REDACTED]"
		}
		// JSON: "key": "value"
		return sensitiveBodyPatterns.ReplaceAllString(match, `${2}[REDACTED]${3}`)
	})
}

// redactHeaders protects common credential headers, not arbitrary custom headers.
func redactHeaders(headers http.Header) {
	for header, values := range headers {
		switch strings.ToLower(header) {
		case "authorization", "proxy-authorization":
			for i, v := range values {
				// Keep the auth type (Bearer, Basic, etc.) but redact the token
				if parts := strings.SplitN(v, " ", 2); len(parts) == 2 {
					values[i] = parts[0] + " [REDACTED]"
				} else {
					values[i] = "[REDACTED]"
				}
			}
		case "cookie", "set-cookie", "x-api-key":
			for i := range values {
				values[i] = "[REDACTED]"
			}
		}
	}
}

type gqlHTTPClient struct {
	client *http.Client
}

func init() {
	baseUserAgent = fmt.Sprintf("%s buildkite-cli/%s", buildkite.DefaultUserAgent, version.Version)
}

func buildUserAgent(suffix string) string {
	if suffix == "" {
		return baseUserAgent
	}
	return fmt.Sprintf("%s %s", baseUserAgent, suffix)
}

// ApplyCredentialStoreFromConfig propagates the configured credential store
// into BUILDKITE_CREDENTIAL_STORE so subsequent keyring.New() calls pick it
// up. A non-empty env wins; the helper is idempotent and safe to call from
// both main() and factory.New().
func ApplyCredentialStoreFromConfig(conf *config.Config) {
	if os.Getenv(keyring.CredentialStoreEnv) != "" {
		return
	}
	store := conf.CredentialStore()
	if store == "" || store == keyring.StoreAuto {
		return
	}
	if err := keyring.ValidateCredentialStore(store); err != nil {
		return
	}
	_ = os.Setenv(keyring.CredentialStoreEnv, store)
}

func (a *gqlHTTPClient) Do(req *http.Request) (*http.Response, error) {
	// Auth and User-Agent are injected by AuthTransport in the
	// shared HTTP transport chain, so we don't set them here.
	return a.client.Do(req)
}

func New(opts ...FactoryOpt) (*Factory, error) {
	cfg := &factoryConfig{}
	for _, opt := range opts {
		opt(cfg)
	}

	repo, err := git.PlainOpenWithOptions(".", &git.PlainOpenOptions{DetectDotGit: true, EnableDotGitCommonDir: true})
	if err != nil {
		if err == git.ErrRepositoryNotExists {
			repo = nil
		}
	}

	conf := config.New(nil, repo)

	ApplyCredentialStoreFromConfig(conf)

	// Resolve the org the command will actually use before the token lookup, so
	// any shadowing warning reflects the credential that gets used and a single
	// lookup consumes the warning's once at most once.
	org := conf.OrganizationSlug()
	if cfg.orgOverride != "" {
		org = cfg.orgOverride
	}

	token := conf.APITokenForOrg(org)

	userAgent := buildUserAgent(cfg.userAgentSuffix)

	// Build the HTTP transport chain.
	//
	// The chain is (outermost first):
	//   RefreshTransport → AuthTransport → debugTransport → base transport
	//
	// AuthTransport reads the current token from a shared TokenSource on
	// every request, so after a refresh all subsequent requests (REST and
	// GraphQL) immediately use the new token — no stale cached values.
	transport := http.RoundTripper(http.DefaultTransport)
	if cfg.transport != nil {
		transport = cfg.transport
	}
	if cfg.debug {
		transport = &debugTransport{transport: transport}
	}

	tokenSource := bkhttp.NewTokenSource(token)
	apiEndpoints := []string{conf.RESTAPIEndpoint(), conf.GetGraphQLEndpoint()}

	transport = &bkhttp.AuthTransport{
		Base:         transport,
		TokenSource:  tokenSource,
		UserAgent:    userAgent,
		APIEndpoints: apiEndpoints,
	}

	// Only stored credentials may be refreshed. An explicit environment token
	// must never be replaced by a different stored identity after a 401.
	kr := keyring.New()
	if refreshToken, err := kr.GetRefreshToken(org); os.Getenv("BUILDKITE_API_TOKEN") == "" && token != "" && err == nil && refreshToken != "" {
		transport = &bkhttp.RefreshTransport{
			Base:         transport,
			Org:          org,
			Keyring:      kr,
			TokenSource:  tokenSource,
			APIEndpoints: apiEndpoints,
		}
	}

	httpClient := &http.Client{Transport: transport}

	// go-buildkite still needs WithTokenAuth to satisfy its constructor
	// requirement, but our AuthTransport is the canonical source of the
	// Authorization header.
	clientOpts := []buildkite.ClientOpt{
		buildkite.WithBaseURL(conf.RESTAPIEndpoint()),
		buildkite.WithTokenAuth(token),
		buildkite.WithUserAgent(userAgent),
		buildkite.WithHTTPClient(httpClient),
	}
	clientOpts = append(clientOpts, cfg.restClientOpts...)

	buildkiteClient, err := buildkite.NewOpts(clientOpts...)
	if err != nil {
		return nil, fmt.Errorf("creating buildkite client: %w", err)
	}

	graphqlHTTPClient := &gqlHTTPClient{client: httpClient}

	return &Factory{
		Config:        conf,
		GitRepository: repo,
		HTTPClient:    httpClient,
		GraphQLClient: graphql.NewClient(conf.GetGraphQLEndpoint(), graphqlHTTPClient),
		RestAPIClient: buildkiteClient,
		Version:       version.Version,
		NoPager:       conf.PagerDisabled(),
		Quiet:         conf.Quiet(),
		NoInput:       conf.NoInput(),
		Debug:         cfg.debug,
	}, nil
}
