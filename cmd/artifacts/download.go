package artifacts

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/alecthomas/kong"
	"github.com/buildkite/cli/v3/internal/artifact"
	buildResolver "github.com/buildkite/cli/v3/internal/build/resolver"
	"github.com/buildkite/cli/v3/internal/build/resolver/options"
	"github.com/buildkite/cli/v3/internal/cli"
	bkErrors "github.com/buildkite/cli/v3/internal/errors"
	bkIO "github.com/buildkite/cli/v3/internal/io"
	pipelineResolver "github.com/buildkite/cli/v3/internal/pipeline/resolver"
	"github.com/buildkite/cli/v3/internal/programstatus"
	"github.com/buildkite/cli/v3/pkg/cmd/factory"
	"github.com/buildkite/cli/v3/pkg/cmd/validation"
	buildkite "github.com/buildkite/go-buildkite/v5"
	"github.com/charmbracelet/x/ansi"
)

type DownloadCmd struct {
	ArtifactID  string   `arg:"" optional:"" help:"Artifact ID to download. If omitted, all matching artifacts are downloaded (see --path/--state). Use 'bk artifacts list' to find IDs."`
	BuildNumber string   `help:"Build number containing the artifact. If omitted, the most recent build on the current branch will be used." short:"b" name:"build"`
	Pipeline    string   `help:"The pipeline containing the artifact. This can be a {pipeline slug} or in the format {org slug}/{pipeline slug}. If omitted, it will be resolved using the current directory." short:"p"`
	JobUUID     string   `help:"The job UUID containing the artifact." short:"j" name:"job-uuid"`
	Path        []string `help:"Filter artifacts by path. Supports exact matches and * wildcards. Repeat to match any of multiple paths." sep:"none"`
	State       string   `help:"Filter artifacts to download by state. Must be one of: new, finished, error, deleted, expired."`
}

func (c *DownloadCmd) Help() string {
	return `
Use this command to download artifacts from a build.

If no artifact ID is provided, all artifacts for the build (or job) will be downloaded.
Artifact IDs can be found using "bk artifacts list".

When several artifacts have the same path, for example one from each parallel
job, each of them is saved in a folder named after its artifact ID.
When one artifact uses another's file path as a folder, bk saves the file
in its artifact ID folder. For example, bk saves coverage and coverage/x
as <artifact-id>/coverage and coverage/x.

Examples:
  # Download all artifacts from the most recent build on the current branch
  $ bk artifacts download

  # Download all artifacts from a specific build
  $ bk artifacts download --build 429

  # Download all artifacts from a specific job
  $ bk artifacts download --build 429 --job-uuid 0193903e-ecd9-4c51-9156-0738da987e87

  # Download a specific artifact
  $ bk artifacts download 0191727d-b5ce-4576-b37d-477ae0ca830c --build 429

  # Specify the pipeline explicitly
  $ bk artifacts download --build 429 -p monolith

  # Filter artifacts to download by path or state
  $ bk artifacts download --build 429 --path "log/rspec*.json"
  $ bk artifacts download --build 429 --state finished

  # Download artifacts matching either path (each artifact is downloaded once)
  $ bk artifacts download --build 429 --path "log/rspec*.json" --path "log/minitest.log"
`
}

// validate checks flag combinations that can be rejected without any API
// calls. --job-uuid is deliberately allowed alongside an ArtifactID:
// findArtifact uses it as the fast path (Artifacts.Get) instead of listing
// and scanning. --path / --state have no meaning when targeting a single ID,
// so reject those combinations up front.
func (c *DownloadCmd) validate() error {
	if c.ArtifactID != "" && (len(c.Path) > 0 || c.State != "") {
		return bkErrors.NewValidationError(
			nil,
			"--path and --state cannot be used when downloading a specific artifact by ID",
			"Omit the artifact ID to filter, or remove --path/--state to download by ID.",
		)
	}
	return artifact.ValidateState(c.State)
}

func (c *DownloadCmd) Run(kongCtx *kong.Context, globals cli.GlobalFlags) error {
	msg, err := c.run(kongCtx, globals)
	programstatus.Finish(err, msg)
	return err
}

// run downloads the artifacts and returns a summary of what it downloaded.
func (c *DownloadCmd) run(kongCtx *kong.Context, globals cli.GlobalFlags) (string, error) {
	f, err := factory.New(factory.WithDebug(globals.EnableDebug()))
	if err != nil {
		return "", err
	}

	f.SkipConfirm = globals.SkipConfirmation()
	f.NoInput = f.NoInput || globals.DisableInput()
	f.Quiet = f.Quiet || globals.IsQuiet()

	if err := validation.ValidateConfiguration(f.Config, kongCtx.Command()); err != nil {
		return "", err
	}

	if err := c.validate(); err != nil {
		return "", err
	}

	pipelineRes := pipelineResolver.NewAggregateResolver(
		pipelineResolver.ResolveFromFlag(c.Pipeline, f.Config),
		pipelineResolver.ResolveFromConfig(f.Config, pipelineResolver.PickOneWithFactory(f)),
		pipelineResolver.ResolveFromRepository(f, pipelineResolver.CachedPicker(f.Config, pipelineResolver.PickOneWithFactory(f))),
	)

	optionsResolver := options.AggregateResolver{
		options.ResolveBranchFromFlag(""),
		options.ResolveBranchFromRepository(f.GitRepository),
	}

	var buildResolvers []buildResolver.BuildResolverFn
	if c.BuildNumber != "" {
		buildResolvers = append(buildResolvers, buildResolver.ResolveFromPositionalArgument([]string{c.BuildNumber}, 0, pipelineRes.Resolve, f.Config))
	}
	buildResolvers = append(buildResolvers, buildResolver.ResolveBuildWithOpts(f, pipelineRes.Resolve, optionsResolver...))

	buildRes := buildResolver.NewAggregateResolver(buildResolvers...)

	ctx := context.Background()
	bld, err := buildRes.Resolve(ctx)
	if err != nil {
		return "", err
	}
	if bld == nil {
		return "", bkErrors.NewResourceNotFoundError(nil, "no build found")
	}

	build := strconv.Itoa(bld.BuildNumber)

	if c.ArtifactID != "" {
		return c.downloadOne(ctx, f, bld.Organization, bld.Pipeline, build)
	}

	return c.downloadAll(ctx, f, bld.Organization, bld.Pipeline, build)
}

func (c *DownloadCmd) downloadOne(ctx context.Context, f *factory.Factory, org, pipeline, build string) (string, error) {
	var filename string

	if err := bkIO.SpinWhile(f, "Downloading artifact", func() error {
		a, findErr := findArtifact(ctx, f, org, pipeline, build, c.ArtifactID, c.JobUUID)
		if findErr != nil {
			return findErr
		}
		var dlErr error
		filename, dlErr = downloadArtifact(ctx, f, a)
		return dlErr
	}); err != nil {
		return "", err
	}

	fmt.Printf("Downloaded: %s\n", filename)
	return fmt.Sprintf("Downloaded %s", filename), nil
}

func (c *DownloadCmd) downloadAll(ctx context.Context, f *factory.Factory, org, pipeline, build string) (string, error) {
	var artifacts []buildkite.Artifact

	if err := bkIO.SpinWhile(f, "Loading artifacts", func() error {
		var err error
		artifacts, err = artifact.List(ctx, f.RestAPIClient, org, pipeline, build, c.JobUUID, c.Path, c.State)
		return err
	}); err != nil {
		return "", err
	}

	if len(artifacts) == 0 {
		writeNoArtifactsMessage(os.Stdout, c.Path, c.State)
		return "No matching artifacts found", nil
	}

	directory := fmt.Sprintf("artifacts-build-%s", build)
	if err := os.MkdirAll(directory, os.ModePerm); err != nil {
		return "", err
	}

	// Parallel jobs often upload the same path. Like `bk build download`,
	// keep every file: save each artifact whose path is shared under a
	// folder named after its artifact ID. Paths that differ only in case
	// count as shared, because they collide on macOS and Windows.
	pathCounts := make(map[string]int, len(artifacts))
	idFolders := make(map[string]bool, len(artifacts))
	for _, a := range artifacts {
		idFolders[strings.ToLower(a.ID)] = true
		path := strings.ToLower(artifact.LocalPath(a.Path))
		pathCounts[path]++
		// Count parent folders so only the file that needs the same
		// path moves to its ID folder.
		for i, c := range path {
			if c == filepath.Separator {
				pathCounts[path[:i]]++
			}
		}
	}

	for i := range artifacts {
		a := &artifacts[i]
		// Keep directory as the root that DownloadToFile opens, so it also
		// refuses a symlink at the ID folder that leads out of it.
		name := artifact.LocalPath(a.Path)
		pathKey := strings.ToLower(name)
		// Reserve ID folders so an original path cannot overwrite a moved file.
		first, _, _ := strings.Cut(pathKey, string(filepath.Separator))
		if pathCounts[pathKey] > 1 || idFolders[first] {
			name = filepath.Join(a.ID, name)
		}
		programstatus.Report(ansi.ProgramStatus{
			State:       ansi.ProgramStateWorking,
			Progress:    i * 100 / len(artifacts),
			HasProgress: true,
			Message:     fmt.Sprintf("Downloading artifact %d of %d", i+1, len(artifacts)),
		})
		path, err := artifact.DownloadToFile(ctx, f.RestAPIClient, a.DownloadURL, directory, name)
		if err != nil {
			return "", err
		}

		fmt.Printf("Downloaded: %s\n", filepath.ToSlash(path))
	}

	fmt.Printf("Downloaded %d artifacts to: %s\n", len(artifacts), directory)
	return fmt.Sprintf("Downloaded %d artifacts from build #%s", len(artifacts), build), nil
}

func findArtifact(ctx context.Context, f *factory.Factory, org, pipeline, build, artifactID, jobUUID string) (*buildkite.Artifact, error) {
	if jobUUID != "" {
		a, _, err := f.RestAPIClient.Artifacts.Get(ctx, org, pipeline, build, jobUUID, artifactID)
		if err != nil {
			return nil, err
		}
		return &a, nil
	}

	artifacts, err := artifact.List(ctx, f.RestAPIClient, org, pipeline, build, "", nil, "")
	if err != nil {
		return nil, err
	}

	for i := range artifacts {
		if artifacts[i].ID == artifactID {
			return &artifacts[i], nil
		}
	}

	return nil, bkErrors.NewResourceNotFoundError(nil, fmt.Sprintf("no artifact found with ID %s in build #%s", artifactID, build))
}

func downloadArtifact(ctx context.Context, f *factory.Factory, a *buildkite.Artifact) (string, error) {
	return artifact.DownloadToFile(ctx, f.RestAPIClient, a.DownloadURL, ".", a.Path)
}

// writeNoArtifactsMessage prints a "no artifacts" message tailored to the
// active --path / --state filters, so users see what constraint returned
// nothing.
func writeNoArtifactsMessage(w io.Writer, paths []string, state string) {
	path := strings.Join(paths, "' or '")
	switch {
	case path != "" && state != "":
		fmt.Fprintf(w, "No artifacts found matching path '%s' and state '%s'.\n", path, state)
	case path != "":
		fmt.Fprintf(w, "No artifacts found matching path '%s'.\n", path)
	case state != "":
		fmt.Fprintf(w, "No artifacts found matching state '%s'.\n", state)
	default:
		fmt.Fprintln(w, "No artifacts found.")
	}
}
