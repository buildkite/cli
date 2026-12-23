package build

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/kong"
	"github.com/buildkite/cli/v3/internal/cli"
	"github.com/buildkite/cli/v3/pkg/keyring"
)

func TestCreateEnvFileSkipsCommentsAndBlankLines(t *testing.T) {
	var sent struct {
		Env map[string]string `json:"env"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v2/organizations/acme/pipelines/widgets/builds" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"number":1,"web_url":"https://buildkite.com/acme/widgets/builds/1"}`)
	}))
	defer server.Close()

	t.Chdir(t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("BUILDKITE_REST_API_ENDPOINT", server.URL)
	t.Setenv("BUILDKITE_API_TOKEN", "test-token")
	t.Setenv("BUILDKITE_ORGANIZATION_SLUG", "acme")
	keyring.MockForTesting()
	t.Cleanup(keyring.ResetForTesting)

	envFile := filepath.Join(t.TempDir(), "build.env")
	content := "\ufeffFIRST=1\n# Deploy settings\n\n  # indented comment\nURL=https://example.com/?a=b#top\n   \nLAST=2\n"
	if err := os.WriteFile(envFile, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	var cmd CreateCmd
	parser := kong.Must(&cmd)
	ctx, err := parser.Parse([]string{"--pipeline", "acme/widgets", "--branch", "main", "--env-file", envFile})
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Run(ctx, cli.Globals{Yes: true, Quiet: true, NoPager: true}); err != nil {
		t.Fatal(err)
	}

	want := map[string]string{"FIRST": "1", "URL": "https://example.com/?a=b#top", "LAST": "2"}
	if !maps.Equal(sent.Env, want) {
		t.Errorf("env = %q, want %q", sent.Env, want)
	}
}
