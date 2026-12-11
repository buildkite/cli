package pipeline

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/alecthomas/kong"
	"github.com/buildkite/cli/v3/internal/cli"
	bkIO "github.com/buildkite/cli/v3/internal/io"
	"github.com/buildkite/cli/v3/internal/pipeline/resolver"
	"github.com/buildkite/cli/v3/pkg/cmd/factory"
	"github.com/buildkite/cli/v3/pkg/cmd/validation"
	"github.com/buildkite/cli/v3/pkg/output"
	buildkite "github.com/buildkite/go-buildkite/v5"
	"github.com/pkg/browser"
)

type ViewCmd struct {
	// Pipeline is the positional arg; PipelineFlag (--pipeline/-p) takes priority when both are provided.
	Pipeline     string `arg:"" help:"The pipeline to view. This can be a {pipeline slug} or in the format {org slug}/{pipeline slug}." optional:""`
	PipelineFlag string `help:"The pipeline to view. This can be a {pipeline slug} or in the format {org slug}/{pipeline slug}." short:"p" name:"pipeline"`
	Org          string `kong:"-"` // Supplied by the global --org flag.
	Web          bool   `help:"Open the pipeline in a web browser." short:"w"`
	output.OutputFlags
}

func (c *ViewCmd) Help() string {
	return `View information about a pipeline.

Examples:
  # View a pipeline
  $ bk pipeline view my-pipeline

  # View a pipeline using flags
  $ bk pipeline view --org my-org --pipeline my-pipeline

  # View a pipeline in a specific organization
  $ bk pipeline view my-org/my-pipeline

  # Open pipeline in browser
  $ bk pipeline view my-pipeline --web

  # Output as JSON
  $ bk pipeline view my-pipeline -o json
`
}

func (c *ViewCmd) Run(kongCtx *kong.Context, globals cli.GlobalFlags) error {
	f, err := factory.New(factory.WithDebug(globals.EnableDebug()), factory.WithOrgOverride(c.Org))
	if err != nil {
		return err
	}

	f.SkipConfirm = globals.SkipConfirmation()
	f.NoInput = f.NoInput || globals.DisableInput()
	f.Quiet = f.Quiet || globals.IsQuiet()
	f.NoPager = f.NoPager || globals.DisablePager()

	if err := validation.ValidateConfigurationForOrg(f.Config, kongCtx.Command(), c.Org); err != nil {
		return err
	}

	if c.Pipeline != "" && c.PipelineFlag != "" && c.Pipeline != c.PipelineFlag {
		return fmt.Errorf("pipeline provided as both positional argument (%q) and --pipeline flag (%q); use only one", c.Pipeline, c.PipelineFlag)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pipelineArg := c.PipelineFlag
	if pipelineArg == "" {
		pipelineArg = c.Pipeline
	}

	var args []string
	if pipelineArg != "" {
		args = []string{pipelineArg}
	}

	picker := resolver.PickOneWithFactory(f)
	cachedPicker := resolver.CachedPicker(f.Config, picker)
	repositoryResolver := resolver.ResolveFromRepository(f, cachedPicker)
	if c.Org != "" {
		repositoryResolver = resolver.ResolveFromRepositoryInOrg(f, cachedPicker, c.Org)
	}

	pipelineRes := resolver.NewAggregateResolver(
		resolver.WithOrg(c.Org, resolver.ResolveFromPositionalArgument(args, 0, f.Config)),
		resolver.WithOrg(c.Org, resolver.ResolveFromConfig(f.Config, picker)),
		repositoryResolver,
	)

	pipeline, err := pipelineRes.Resolve(ctx)
	if err != nil {
		return err
	}

	slug := fmt.Sprintf("%s/%s", pipeline.Org, pipeline.Name)

	if c.Web {
		return browser.OpenURL(fmt.Sprintf("https://buildkite.com/%s", slug))
	}

	format := output.ResolveFormat(c.Output, f.Config.OutputFormat())

	var p buildkite.Pipeline
	if err = bkIO.SpinWhile(f, "Loading pipeline information", func() error {
		var apiErr error
		p, _, apiErr = f.RestAPIClient.Pipelines.Get(ctx, pipeline.Org, pipeline.Name)
		return apiErr
	}); err != nil {
		return err
	}

	pipelineView := output.Viewable[buildkite.Pipeline]{
		Data:   p,
		Render: renderPipelineText,
	}

	if format != output.FormatText {
		return output.Write(os.Stdout, pipelineView, format)
	}

	writer, cleanup := bkIO.Pager(f.NoPager, f.Config.Pager())
	defer func() { _ = cleanup() }()

	return output.Write(writer, pipelineView, format)
}

func renderPipelineText(p buildkite.Pipeline) string {
	rows := [][]string{
		{"Description", output.ValueOrDash(p.Description)},
		{"Repository", output.ValueOrDash(p.Repository)},
		{"Default Branch", output.ValueOrDash(p.DefaultBranch)},
		{"Visibility", output.ValueOrDash(p.Visibility)},
		{"Web URL", output.ValueOrDash(p.WebURL)},
	}

	if len(p.Tags) > 0 {
		rows = append(rows, []string{"Tags", strings.Join(p.Tags, ", ")})
	}

	if p.ClusterID != "" {
		rows = append(rows, []string{"Cluster ID", p.ClusterID})
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "Viewing %s\n\n", output.ValueOrDash(p.Name))

	table := output.Table(
		[]string{"Field", "Value"},
		rows,
		map[string]string{"field": "dim", "value": "italic"},
	)

	sb.WriteString(table)

	if p.Configuration != "" {
		sb.WriteString("\n\nConfiguration:\n")
		sb.WriteString(p.Configuration)
	}

	return sb.String()
}
