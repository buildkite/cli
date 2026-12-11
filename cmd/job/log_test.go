package job

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/alecthomas/kong"
	"github.com/buildkite/cli/v3/internal/cli"
)

func TestStripTimestamps(t *testing.T) {
	t.Parallel()

	in := "\x1b_bk;t=1700000000000\x07hello"
	if got := stripTimestamps(in); got != "hello" {
		t.Errorf("stripTimestamps(%q) = %q, want %q", in, got, "hello")
	}
}

func TestParseTailSize(t *testing.T) {
	t.Parallel()

	tests := []struct {
		input   string
		want    int64
		wantErr bool
	}{
		{input: "1", want: 1},
		{input: "500", want: 500},
		{input: "1K", want: 1024},
		{input: "64k", want: 64 * 1024},
		{input: "2M", want: 2 * 1024 * 1024},
		{input: "0", wantErr: true},
		{input: "-100", wantErr: true},
		{input: "K", wantErr: true},
		{input: "10KB", wantErr: true},
		{input: "1G", wantErr: true},
		{input: "1.5K", wantErr: true},
		{input: "9223372036854775807M", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			t.Parallel()

			got, err := parseTailSize(tt.input)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseTailSize(%q) error = %v, wantErr %v", tt.input, err, tt.wantErr)
			}
			if got != tt.want {
				t.Fatalf("parseTailSize(%q) = %d, want %d", tt.input, got, tt.want)
			}
		})
	}
}

func TestLogCmdRejectsInvalidTailBeforeRequest(t *testing.T) {
	t.Parallel()

	var cmd LogCmd
	parser := kong.Must(&cmd, kong.Writers(&bytes.Buffer{}, &bytes.Buffer{}))
	_, err := parser.Parse([]string{"0190046e-e199-453b-a302-a21a4d649d31", "--tail", "0"})
	if err == nil || !strings.Contains(err.Error(), `invalid --tail size "0"`) {
		t.Fatalf("Parse() error = %v, want invalid --tail size", err)
	}
}

func TestLogCmdTail(t *testing.T) {
	const jobID = "0190046e-e199-453b-a302-a21a4d649d31"

	tests := []struct {
		name       string
		args       []string
		wantRange  string
		wantAccept string
		status     int
		body       string
		wantOutput string
		wantErr    string
	}{
		{
			name:       "fetches only the tail with a suffix range",
			args:       []string{"--tail", "1K", "--no-timestamps"},
			wantRange:  "bytes=-1024",
			wantAccept: "text/plain",
			status:     http.StatusPartialContent,
			body:       "\x1b_bk;t=1700000000001\x07last line\n",
			wantOutput: "last line\n",
		},
		{
			name:       "empty log prints nothing",
			args:       []string{"--tail", "100"},
			wantRange:  "bytes=-100",
			wantAccept: "text/plain",
			status:     http.StatusRequestedRangeNotSatisfiable,
			wantOutput: "",
		},
		{
			name:       "API errors are returned",
			args:       []string{"--tail", "100"},
			wantRange:  "bytes=-100",
			wantAccept: "text/plain",
			status:     http.StatusBadRequest,
			body:       `{"message":"Range requests require Accept: text/plain"}`,
			wantErr:    "400",
		},
		{
			name:       "without tail fetches the whole log as JSON",
			args:       []string{"--no-timestamps"},
			wantRange:  "",
			wantAccept: "application/json",
			status:     http.StatusOK,
			body:       `{"content":"\u001b_bk;t=1700000000000\u0007first line\n\u001b_bk;t=1700000000001\u0007last line\n"}`,
			wantOutput: "first line\nlast line\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				if r.Method != http.MethodGet || r.URL.Path != "/v2/organizations/buildkite/jobs/"+jobID+"/log" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				if got := r.Header.Get("Range"); got != tt.wantRange {
					t.Errorf("Range = %q, want %q", got, tt.wantRange)
				}
				if got := r.Header.Get("Accept"); got != tt.wantAccept {
					t.Errorf("Accept = %q, want %q", got, tt.wantAccept)
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer server.Close()
			t.Setenv("BUILDKITE_REST_API_ENDPOINT", server.URL)
			t.Setenv("BUILDKITE_API_TOKEN", "test-token")
			t.Setenv("BUILDKITE_ORGANIZATION_SLUG", "buildkite")

			stdoutFile, err := os.CreateTemp(t.TempDir(), "stdout")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = stdoutFile.Close() })
			originalStdout := os.Stdout
			os.Stdout = stdoutFile
			t.Cleanup(func() { os.Stdout = originalStdout })

			var cmd LogCmd
			parser := kong.Must(&cmd, kong.Writers(&bytes.Buffer{}, &bytes.Buffer{}))
			ctx, err := parser.Parse(append([]string{jobID}, tt.args...))
			if err != nil {
				t.Fatal(err)
			}
			err = cmd.Run(ctx, cli.Globals{Quiet: true, NoInput: true, NoPager: true})

			if requests != 1 {
				t.Fatalf("requests = %d, want 1", requests)
			}
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Run() error = %v, want error containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Run() error = %v", err)
			}

			output, err := os.ReadFile(stdoutFile.Name())
			if err != nil {
				t.Fatal(err)
			}
			if string(output) != tt.wantOutput {
				t.Fatalf("output = %q, want %q", output, tt.wantOutput)
			}
		})
	}
}
