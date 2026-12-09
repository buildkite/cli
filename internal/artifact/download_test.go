package artifact

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestDownloadToFileCreatesParentDirAndWritesBody(t *testing.T) {
	t.Parallel()

	const body = "artifact-bytes"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)

	dir := t.TempDir()

	rel, err := DownloadToFile(context.Background(), newTestClient(t, server.URL), server.URL, dir, "nested/dir/file.bin")
	if err != nil {
		t.Fatalf("DownloadToFile() error = %v", err)
	}
	if want := filepath.Join("nested", "dir", "file.bin"); rel != want {
		t.Fatalf("DownloadToFile() = %q, want %q", rel, want)
	}

	got, err := os.ReadFile(filepath.Join(dir, rel))
	if err != nil {
		t.Fatalf("read written file: %v", err)
	}
	if string(got) != body {
		t.Fatalf("file contents = %q, want %q", got, body)
	}
}

// Like buildkite-agent, a symlink inside the download folder must not lead
// an artifact write outside it.
func TestDownloadToFileRefusesSymlinkOutOfDir(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("malicious"))
	}))
	t.Cleanup(server.Close)

	dir, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}

	if _, err := DownloadToFile(context.Background(), newTestClient(t, server.URL), server.URL, dir, "link/.zshrc"); err == nil {
		t.Error("DownloadToFile() error = nil, want an error for a symlink out of dir")
	}
	if _, err := os.Stat(filepath.Join(outside, ".zshrc")); err == nil {
		t.Error("artifact was written through the symlink outside dir")
	}
}
