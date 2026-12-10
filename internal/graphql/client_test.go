package graphql

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClientDo(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		body      string
		wantErr   string
		wantValue string
	}{
		{name: "data", status: http.StatusOK, body: `{"data":{"value":"ok"}}`, wantValue: "ok"},
		{name: "errors with partial data", status: http.StatusOK, body: `{"data":{"value":"partial"},"errors":[{"message":"first"},{"message":"second"}]}`, wantErr: "GraphQL error: first; second"},
		{name: "HTTP error", status: http.StatusUnauthorized, body: `{"message":"Unauthorized"}`, wantErr: `401 Unauthorized: {"message":"Unauthorized"}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var request map[string]any
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
					t.Errorf("request = %s with Content-Type %q, want a JSON POST", r.Method, r.Header.Get("Content-Type"))
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Errorf("decode request: %v", err)
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			t.Cleanup(server.Close)

			var data struct {
				Value string `json:"value"`
			}
			query := "# comment\nquery GetValue($id: ID!) { value(id: $id) }"
			err := NewClient(server.URL, server.Client()).Do(context.Background(), query, map[string]any{"id": "abc"}, &data)

			if request["operationName"] != "GetValue" {
				t.Errorf("operationName = %v, want GetValue", request["operationName"])
			}
			if vars, _ := request["variables"].(map[string]any); vars["id"] != "abc" {
				t.Errorf("variables = %v, want id=abc", request["variables"])
			}
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want it to contain %q", err, tt.wantErr)
				}
				if data.Value != "" {
					t.Fatalf("value = %q, want partial data left undecoded", data.Value)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if data.Value != tt.wantValue {
				t.Fatalf("value = %q, want %q", data.Value, tt.wantValue)
			}
		})
	}
}
