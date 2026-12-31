package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// REST responses carry both a UUID and a GraphQL ID. GraphQL mutations accept
// only the GraphQL ID.
func TestMutationsSendGraphQLID(t *testing.T) {
	for _, tt := range []struct {
		name, request, operation, variable string
		args                               []string
	}{
		{
			name:      "user invite",
			args:      []string{"user", "invite", "a@example.com"},
			request:   "GET /v2/organizations/acme",
			operation: "InviteUser",
			variable:  "organization",
		},
		{
			name:      "pipeline webhook",
			args:      []string{"pipeline", "create", "Widgets", "--repository", "git@github.com:acme/widgets.git", "--create-webhook"},
			request:   "POST /v2/organizations/acme/pipelines",
			operation: "PipelineCreateWebhook",
			variable:  "id",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			setupListTest(t)
			mutations := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.Method + " " + r.URL.Path {
				case tt.request:
					fmt.Fprint(w, `{"id":"rest-uuid","graphql_id":"graphql-id"}`)
				case "POST /graphql":
					mutations++
					var body struct {
						OperationName string
						Variables     map[string]any
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Errorf("decode request: %v", err)
					}
					if got := body.Variables[tt.variable]; body.OperationName != tt.operation || got != "graphql-id" {
						t.Errorf("%s sent %s=%v, want %s with graphql-id", body.OperationName, tt.variable, got, tt.operation)
					}
					fmt.Fprint(w, `{"data":{}}`)
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			t.Setenv("BUILDKITE_REST_API_ENDPOINT", server.URL)
			t.Setenv("BUILDKITE_GRAPHQL_ENDPOINT", server.URL+"/graphql")

			code, _, stderr := runCLI(t, append(tt.args, "--no-input", "--quiet")...)
			if code != 0 || mutations != 1 {
				t.Fatalf("exit=%d mutations=%d stderr=%s", code, mutations, stderr)
			}
		})
	}
}
