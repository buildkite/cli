package build

import (
	"context"
	"fmt"
	"os"
	"sync"

	"github.com/alecthomas/kong"
	buildResolver "github.com/buildkite/cli/v3/internal/build/resolver"
	"github.com/buildkite/cli/v3/internal/build/resolver/options"
	"github.com/buildkite/cli/v3/internal/build/view"
	"github.com/buildkite/cli/v3/internal/cli"
	bkIO "github.com/buildkite/cli/v3/internal/io"
	pipelineResolver "github.com/buildkite/cli/v3/internal/pipeline/resolver"
	"github.com/buildkite/cli/v3/pkg/cmd/factory"
	"github.com/buildkite/cli/v3/pkg/cmd/validation"
	"github.com/buildkite/cli/v3/pkg/output"
	buildkite "github.com/buildkite/go-buildkite/v5"
	"github.com/pkg/browser"
)

type ViewCmd struct {
	BuildNumber string   `arg:"" optional:"" help:"Build number to view (omit for most recent build)"`
	Pipeline    string   `help:"The pipeline to use. This can be a {pipeline slug} or in the format {org slug}/{pipeline slug}." short:"p"`
	Branch      string   `help:"Filter builds to this branch." short:"b"`
	User        string   `help:"Filter builds to this user. You can use name or email." short:"u" xor:"userfilter"`
	Mine        bool     `help:"Filter builds to only my user." xor:"userfilter"`
	JobStates   []string `help:"Filter jobs by state. Valid states: running, scheduled, passed, failed, canceled, skipped, not_run, broken." short:"s" sep:","`
	Web         bool     `help:"Open the build in a web browser." short:"w" xor:"viewmode"`
	Summary     bool     `help:"Return metadata only for fast state checks, polling, scripts, and LLM agents." xor:"viewmode"`
	Recursive   bool     `help:"Return current hard-failed and timed-out command jobs across the trigger tree, with log pointers." xor:"viewmode"`
	output.OutputFlags
}

func (c *ViewCmd) Validate() error {
	if c.Recursive && len(c.JobStates) > 0 {
		return fmt.Errorf("--recursive cannot be combined with --job-states")
	}
	return nil
}

func (c *ViewCmd) Help() string {
	return `You can pass an optional build number to view. If omitted, the most recent build on the current branch will be resolved.
Builds from all creators are included by default. Use --mine or --user to filter by creator.

--recursive follows all current trigger attempts, including passed/asynchronous triggers,
and returns hard-failed or timed-out script jobs from the root and descendant builds.
Superseded retries, soft failures, canceled/expired jobs, and jobs that never ran
are excluded. Logs are linked, not downloaded. Missing children or request errors
produce partial output with complete=false and a nonzero exit status.

Examples:
  # By default, the most recent build for the current branch is shown
  $ bk build view

  # If not inside a repository or to use a specific pipeline, pass -p
  $ bk build view -p monolith

  # To view a specific build
  $ bk build view 429

  # Check build state without downloading jobs, artifacts, annotations, or pipeline details
  $ bk build view 429 --summary

  # Add -w to any command to open the build in your web browser instead
  $ bk build view -w 429

  # To view the most recent build on feature-x branch
  $ bk build view -b feature-y

  # You can filter by a user name or id
  $ bk build view -u "alice"

  # A shortcut to view your builds is --mine
  $ bk build view --mine

  # Filter to only show failed and broken jobs
  $ bk build view -s failed,broken

  # Find current command failures throughout a trigger tree in one CLI invocation
  $ bk build view acme/monolith/429 --recursive --json

  # You can combine most of these flags
  # To view most recent build by greg on the deploy-pipeline
  $ bk build view -p deploy-pipeline -u "greg"`
}

func (c *ViewCmd) buildGetOptions() *buildkite.BuildGetOptions {
	if len(c.JobStates) > 0 || c.Summary {
		return &buildkite.BuildGetOptions{
			BuildsListOptions: buildkite.BuildsListOptions{
				ExcludeJobs:     c.Summary,
				ExcludePipeline: c.Summary,
			},
			JobStates: c.JobStates,
		}
	}
	return nil
}

func (c *ViewCmd) Run(kongCtx *kong.Context, globals cli.GlobalFlags) error {
	f, err := factory.New(factory.WithDebug(globals.EnableDebug()))
	if err != nil {
		return err
	}

	f.SkipConfirm = globals.SkipConfirmation()
	f.NoInput = f.NoInput || globals.DisableInput()
	f.Quiet = f.Quiet || globals.IsQuiet()
	f.NoPager = f.NoPager || globals.DisablePager()

	if err := validation.ValidateConfiguration(f.Config, kongCtx.Command()); err != nil {
		return err
	}

	ctx := context.Background()
	format := output.ResolveFormat(c.Output, f.Config.OutputFormat())

	var opts view.ViewOptions
	opts.Pipeline = c.Pipeline
	opts.Web = c.Web

	// Resolve pipeline first
	pipelineRes := pipelineResolver.NewAggregateResolver(
		pipelineResolver.ResolveFromFlag(opts.Pipeline, f.Config),
		pipelineResolver.ResolveFromConfig(f.Config, pipelineResolver.PickOneWithFactory(f)),
		pipelineResolver.ResolveFromRepository(f, pipelineResolver.CachedPicker(f.Config, pipelineResolver.PickOneWithFactory(f))),
	)

	// Resolve build options
	optionsResolver := options.AggregateResolver{
		options.ResolveBranchFromFlag(c.Branch),
		options.ResolveBranchFromRepository(f.GitRepository),
	}.WithResolverWhen(
		c.User != "",
		options.ResolveUserFromFlag(c.User),
	).WithResolverWhen(
		c.Mine,
		options.ResolveCurrentUser(ctx, f),
	)

	// Resolve build
	args := []string{}
	if c.BuildNumber != "" {
		args = []string{c.BuildNumber}
	}
	buildRes := buildResolver.NewAggregateResolver(
		buildResolver.ResolveFromPositionalArgument(args, 0, pipelineRes.Resolve, f.Config),
		buildResolver.ResolveBuildWithOpts(f, pipelineRes.Resolve, optionsResolver...),
	)

	bld, err := buildRes.Resolve(ctx)
	if err != nil {
		return err
	}
	if bld == nil {
		return output.WriteTextOrStructured(os.Stdout, format, nil, "No build found.")
	}

	opts.Organization = bld.Organization
	opts.Pipeline = bld.Pipeline
	opts.BuildNumber = bld.BuildNumber

	if err := opts.Validate(); err != nil {
		return err
	}

	if opts.Web {
		buildURL := fmt.Sprintf("https://buildkite.com/%s/%s/builds/%d",
			opts.Organization, opts.Pipeline, opts.BuildNumber)
		fmt.Printf("Opening %s in your browser\n", buildURL)
		return browser.OpenURL(buildURL)
	}

	if c.Recursive {
		var failures recursiveFailures
		if err := bkIO.SpinWhile(f, "Loading recursive failures", func() error {
			failures = fetchRecursiveFailures(ctx, f.RestAPIClient, opts)
			return nil
		}); err != nil {
			return err
		}
		if err := output.Write(os.Stdout, failures, format); err != nil {
			return err
		}
		if !failures.Complete {
			return fmt.Errorf("recursive failure view is incomplete: %d traversal issues (see output)", len(failures.Issues))
		}
		return nil
	}

	var build buildkite.Build
	var artifacts []buildkite.Artifact
	var annotations []buildkite.Annotation
	if err = bkIO.SpinWhile(f, "Loading build information", func() error {
		build, artifacts, annotations, err = c.fetchBuildDetails(ctx, f, opts)
		return err
	}); err != nil {
		return err
	}

	if c.Summary {
		return output.Write(os.Stdout, newBuildSummaryOutput(build, opts.Organization, opts.Pipeline), format)
	}

	// Create a combined view for JSON/YAML output
	type BuildOutput struct {
		buildkite.Build
		Artifacts   []buildkite.Artifact   `json:"artifacts,omitempty"`
		Annotations []buildkite.Annotation `json:"annotations,omitempty"`
	}

	buildOutput := output.Viewable[BuildOutput]{
		Data: BuildOutput{
			Build:       build,
			Artifacts:   artifacts,
			Annotations: annotations,
		},
		Render: func(b BuildOutput) string {
			return view.NewBuildView(&b.Build, b.Artifacts, b.Annotations, opts.Organization, opts.Pipeline).Render()
		},
	}

	if format == output.FormatText {
		writer, cleanup := bkIO.Pager(f.NoPager, f.Config.Pager())
		defer func() { _ = cleanup() }()

		_, err := fmt.Fprint(writer, buildOutput.TextOutput())
		return err
	}

	return output.Write(os.Stdout, buildOutput, format)
}

func (c *ViewCmd) fetchBuildDetails(ctx context.Context, f *factory.Factory, opts view.ViewOptions) (buildkite.Build, []buildkite.Artifact, []buildkite.Annotation, error) {
	if c.Summary {
		build, _, err := f.RestAPIClient.Builds.Get(ctx, opts.Organization, opts.Pipeline, fmt.Sprint(opts.BuildNumber), c.buildGetOptions())
		return build, nil, nil, err
	}

	var build buildkite.Build
	var artifacts []buildkite.Artifact
	var annotations []buildkite.Annotation
	var fetchErr error
	var wg sync.WaitGroup
	var mu sync.Mutex

	wg.Add(3)
	go func() {
		defer wg.Done()
		var apiErr error
		build, _, apiErr = f.RestAPIClient.Builds.Get(ctx, opts.Organization, opts.Pipeline, fmt.Sprint(opts.BuildNumber), c.buildGetOptions())
		if apiErr != nil {
			mu.Lock()
			fetchErr = apiErr
			mu.Unlock()
		}
	}()
	go func() {
		defer wg.Done()
		var apiErr error
		artifacts, _, apiErr = f.RestAPIClient.Artifacts.ListByBuild(ctx, opts.Organization, opts.Pipeline, fmt.Sprint(opts.BuildNumber), nil)
		if apiErr != nil {
			mu.Lock()
			fetchErr = apiErr
			mu.Unlock()
		}
	}()
	go func() {
		defer wg.Done()
		var apiErr error
		annotations, _, apiErr = f.RestAPIClient.Annotations.ListByBuild(ctx, opts.Organization, opts.Pipeline, fmt.Sprint(opts.BuildNumber), nil)
		if apiErr != nil {
			mu.Lock()
			fetchErr = apiErr
			mu.Unlock()
		}
	}()
	wg.Wait()

	return build, artifacts, annotations, fetchErr
}
