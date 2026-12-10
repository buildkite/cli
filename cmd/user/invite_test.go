package user

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/buildkite/cli/v3/internal/graphql"
	"github.com/buildkite/cli/v3/pkg/cmd/factory"
)

func TestCreateInviteSendsInviteUserMutation(t *testing.T) {
	var requests []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
		}
		requests = append(requests, request)
		_, _ = w.Write([]byte(`{"data":{"organizationInvitationCreate":{"clientMutationId":null}}}`))
	}))
	t.Cleanup(server.Close)

	f := &factory.Factory{GraphQLClient: graphql.NewClient(server.URL, server.Client())}
	if err := createInvite(context.Background(), f, "org-graphql-id", "a@example.com"); err != nil {
		t.Fatal(err)
	}

	if len(requests) != 1 || requests[0]["operationName"] != "InviteUser" {
		t.Fatalf("requests = %v, want one InviteUser mutation", requests)
	}
	got := fmt.Sprint(requests[0]["variables"])
	if want := "map[emails:[a@example.com] organization:org-graphql-id]"; got != want {
		t.Fatalf("variables = %s, want %s", got, want)
	}
}
