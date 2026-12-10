// Package graphql sends requests to the Buildkite GraphQL API.
//
// Each operation lives in a .graphql file next to the code that sends it,
// embedded with go:embed. A test checks every .graphql file in the
// repository against schema.graphql.
package graphql

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
)

// operationName matches the name of the first operation in a document.
var operationName = regexp.MustCompile(`(?m)^\s*(?:query|mutation)\s+(\w+)`)

// Client sends GraphQL requests to one endpoint.
type Client struct {
	endpoint   string
	httpClient *http.Client
}

// NewClient returns a Client that sends requests to endpoint with
// httpClient, which must add authentication.
func NewClient(endpoint string, httpClient *http.Client) *Client {
	return &Client{endpoint: endpoint, httpClient: httpClient}
}

// Do sends query with variables and decodes the data field of the response
// into data. A status other than 200, or a response with errors, returns an
// error.
func (c *Client) Do(ctx context.Context, query string, variables map[string]any, data any) error {
	request := map[string]any{"query": query, "variables": variables}
	if m := operationName.FindStringSubmatch(query); m != nil {
		request["operationName"] = m[1]
	}
	body, err := json.Marshal(request)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GraphQL request returned %s: %s", resp.Status, bytes.TrimSpace(respBody))
	}

	var result struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return fmt.Errorf("decoding GraphQL response: %w", err)
	}
	if len(result.Errors) > 0 {
		messages := make([]string, len(result.Errors))
		for i, e := range result.Errors {
			messages[i] = e.Message
		}
		return fmt.Errorf("GraphQL error: %s", strings.Join(messages, "; "))
	}
	if data == nil || len(result.Data) == 0 {
		return nil
	}
	if err := json.Unmarshal(result.Data, data); err != nil {
		return fmt.Errorf("decoding GraphQL response: %w", err)
	}
	return nil
}
