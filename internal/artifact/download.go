package artifact

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	buildkite "github.com/buildkite/go-buildkite/v5"
)

type downloadContextKey struct{}

// IsDownload reports whether ctx belongs to an artifact payload request.
// HTTP redirects preserve this context, so debug logging can omit payload
// bodies without relying on their URL or content type.
func IsDownload(ctx context.Context) bool {
	marked, _ := ctx.Value(downloadContextKey{}).(bool)
	return marked
}

// DownloadToFile streams the artifact at url into name under dir, creating
// missing parent directories, and returns the path it wrote relative to dir.
//
// A build controls its artifact paths, so like buildkite-agent this drops
// leading ".." and "/" parts from name, and refuses to follow symlinks that
// lead out of dir. An artifact named "../../.zshrc" is written to
// dir/.zshrc.
func DownloadToFile(ctx context.Context, client *buildkite.Client, url, dir, name string) (string, error) {
	rel := localPath(name)

	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()

	if err := root.MkdirAll(filepath.Dir(rel), os.ModePerm); err != nil {
		return "", fmt.Errorf("artifact %q: %w", name, err)
	}

	out, err := root.Create(rel)
	if err != nil {
		return "", fmt.Errorf("artifact %q: %w", name, err)
	}
	defer out.Close()

	ctx = context.WithValue(ctx, downloadContextKey{}, true)
	_, err = client.Artifacts.DownloadArtifactByURL(ctx, url, out)
	return rel, err
}

// localPath turns an artifact path into one relative to the download
// directory by dropping any leading "..", "/", or empty parts.
func localPath(name string) string {
	parts := strings.Split(filepath.Clean(name), string(filepath.Separator))
	for len(parts) > 0 && (parts[0] == "" || parts[0] == "..") {
		parts = parts[1:]
	}
	return filepath.Join(parts...)
}
