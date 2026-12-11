package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"

	"github.com/buildkite/cli/v3/pkg/cmd/factory"
	"github.com/itchyny/gojq"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
)

// endCursorVariable matches the $endCursor variable, but not a longer name.
var endCursorVariable = regexp.MustCompile(`\$endCursor\b`)

func isGraphQLEndpoint(endpoint string) bool {
	return strings.TrimPrefix(endpoint, "/") == "graphql"
}

func (c *ApiCmd) isGraphQL() bool {
	return c.File != "" || isGraphQLEndpoint(c.Endpoint)
}

// runGraphQL sends a GraphQL request and writes the response like a REST
// response. The query field holds the query, and other fields are variables.
func (c *ApiCmd) runGraphQL(f *factory.Factory, orgSlug string, jq *gojq.Code, headers http.Header) error {
	var body []byte
	var query, operationName string
	var variables map[string]any
	var err error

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
	default:
		if variables, err = parseFields(c.RawFields, c.Fields, orgSlug, os.Stdin); err != nil {
			return err
		}
		q, hasQuery := variables["query"]
		delete(variables, "query")
		if name, ok := variables["operationName"]; ok {
			operationName, _ = name.(string)
			delete(variables, "operationName")
		}
		if c.File != "" {
			if hasQuery {
				return fmt.Errorf("--file and a query field cannot be used together")
			}
			b, err := os.ReadFile(c.File)
			if err != nil {
				return fmt.Errorf("error reading GraphQL query file %s: %w", c.File, err)
			}
			q = string(b)
		}
		query, _ = q.(string)
		if strings.TrimSpace(query) == "" {
			return fmt.Errorf("GraphQL requests need a query: use -f query='...' or -F query=@file")
		}
		// A document with several operations needs an operation name. As
		// before, --file and a query without one run the first operation.
		if operationName == "" {
			operationName = firstOperationName(query)
		}
		if c.Paginate && !endCursorVariable.MatchString(query) {
			return fmt.Errorf("--paginate needs the query to declare $endCursor and select pageInfo { hasNextPage endCursor }")
		}
	}

	endpoint := f.Config.GetGraphQLEndpoint()
	out := &output{jq: jq, slurp: c.Slurp, silent: c.Silent, lines: c.Paginate && !c.Include}
	cursors := map[string]bool{}
	for {
		if query != "" {
			request := map[string]any{"query": query}
			if operationName != "" {
				request["operationName"] = operationName
			}
			if len(variables) > 0 {
				request["variables"] = variables
			}
			if body, err = json.Marshal(request); err != nil {
				return fmt.Errorf("error encoding GraphQL request: %w", err)
			}
		}

		// A bytes.Reader lets the rate limit transport replay the body.
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return fmt.Errorf("error creating request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		for key, values := range headers {
			req.Header[key] = values
		}

		resp, err := f.HTTPClient.Do(req)
		if err != nil {
			return errors.Join(out.flush(), fmt.Errorf("error making request: %w", err))
		}
		page, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return errors.Join(out.flush(), fmt.Errorf("error reading response: %w", err))
		}

		// A cursor that was already followed means the server returned the
		// same page again, so neither its headers nor its body are written.
		var hasNext, found bool
		var cursor string
		if c.Paginate && resp.StatusCode < 400 {
			hasNext, cursor, found = findPageInfo(page)
			if hasNext && cursors[cursor] && graphQLErrors(page) == "" {
				break
			}
		}

		if c.Include {
			if err := errors.Join(out.flush(), writeHeaders(resp)); err != nil {
				return err
			}
		}

		message := graphQLErrors(page)
		if resp.StatusCode >= 400 || message != "" {
			if err := out.flush(); err != nil {
				return err
			}
			if !c.Silent {
				if err := out.write(page); err != nil {
					return err
				}
			}
			summary := "GraphQL error"
			if resp.StatusCode >= 400 {
				summary = "HTTP " + resp.Status
			}
			if message != "" {
				summary += ": " + message
			}
			return fmt.Errorf("%s (POST %s)", summary, req.URL.Redacted())
		}

		if err := out.page(page); err != nil {
			return err
		}
		if !c.Paginate {
			break
		}
		if !found {
			return errors.Join(out.flush(), fmt.Errorf("--paginate found no pageInfo { hasNextPage endCursor } in the response"))
		}
		if !hasNext || cursor == "" {
			break
		}
		cursors[cursor] = true
		if variables == nil {
			variables = map[string]any{}
		}
		variables["endCursor"] = cursor
	}

	return out.flush()
}

// firstOperationName returns the name of the first operation when query
// holds more than one, and "" otherwise or when the query does not parse.
func firstOperationName(query string) string {
	doc, err := parser.ParseQuery(&ast.Source{Input: query})
	if err != nil || len(doc.Operations) < 2 {
		return ""
	}
	return doc.Operations[0].Name
}

// graphQLErrors returns the first message in a GraphQL "errors" array,
// with a count of the others, or "" when there are no errors.
func graphQLErrors(body []byte) string {
	var resp struct {
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if json.Unmarshal(body, &resp) != nil || len(resp.Errors) == 0 {
		return ""
	}
	message := resp.Errors[0].Message
	if message == "" {
		message = "unknown error"
	}
	if n := len(resp.Errors) - 1; n > 0 {
		message += fmt.Sprintf(" (and %d more)", n)
	}
	return message
}

// findPageInfo returns the first pageInfo object in body, in document order.
func findPageInfo(body []byte) (hasNext bool, cursor string, found bool) {
	dec := json.NewDecoder(bytes.NewReader(body))
	var pageInfo struct {
		HasNextPage bool   `json:"hasNextPage"`
		EndCursor   string `json:"endCursor"`
	}

	var walk func() bool
	walk = func() bool {
		tok, err := dec.Token()
		if err != nil {
			return false
		}
		switch tok {
		case json.Delim('{'):
			for dec.More() {
				key, err := dec.Token()
				if err != nil {
					return false
				}
				if key == "pageInfo" {
					if dec.Decode(&pageInfo) == nil {
						found = true
						return true
					}
					return false
				}
				if walk() {
					return true
				}
			}
			_, _ = dec.Token()
		case json.Delim('['):
			for dec.More() {
				if walk() {
					return true
				}
			}
			_, _ = dec.Token()
		}
		return false
	}
	walk()
	return pageInfo.HasNextPage, pageInfo.EndCursor, found
}
