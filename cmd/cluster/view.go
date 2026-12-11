package cluster

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/alecthomas/kong"
	"github.com/buildkite/cli/v3/internal/cli"
	bkIO "github.com/buildkite/cli/v3/internal/io"
	"github.com/buildkite/cli/v3/pkg/cmd/factory"
	"github.com/buildkite/cli/v3/pkg/cmd/validation"
	"github.com/buildkite/cli/v3/pkg/output"
	buildkite "github.com/buildkite/go-buildkite/v5"
)

type ViewCmd struct {
	ClusterUUID string `arg:"" help:"Cluster UUID to view" name:"cluster-uuid"`
	output.OutputFlags
}

func (c *ViewCmd) Help() string {
	return `
It accepts cluster UUID.

Examples:
  # View a cluster
  $ bk cluster view my-cluster-uuid

  # View cluster in JSON format
  $ bk cluster view my-cluster-uuid -o json
`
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

	format := output.ResolveFormat(c.Output, f.Config.OutputFormat())

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var cluster buildkite.Cluster
	if err = bkIO.SpinWhile(f, "Loading cluster information", func() error {
		var apiErr error
		cluster, _, apiErr = f.RestAPIClient.Clusters.Get(ctx, f.Config.OrganizationSlug(), c.ClusterUUID)
		return apiErr
	}); err != nil {
		return err
	}

	clusterView := output.Viewable[buildkite.Cluster]{
		Data:   cluster,
		Render: renderClusterText,
	}

	if format != output.FormatText {
		return output.Write(os.Stdout, clusterView, format)
	}

	writer, cleanup := bkIO.Pager(f.NoPager, f.Config.Pager())
	defer func() { _ = cleanup() }()

	return output.Write(writer, clusterView, format)
}

func renderClusterText(c buildkite.Cluster) string {
	rows := [][]string{
		{"Description", output.ValueOrDash(c.Description)},
		{"Color", output.ValueOrDash(c.Color)},
		{"Emoji", output.ValueOrDash(c.Emoji)},
		{"ID", output.ValueOrDash(c.ID)},
		{"GraphQL ID", output.ValueOrDash(c.GraphQLID)},
		{"Default Queue ID", output.ValueOrDash(c.DefaultQueueID)},
		{"Web URL", output.ValueOrDash(c.WebURL)},
		{"API URL", output.ValueOrDash(c.URL)},
		{"Queues URL", output.ValueOrDash(c.QueuesURL)},
		{"Queue URL", output.ValueOrDash(c.DefaultQueueURL)},
		{"Default Cache Registry UUID", output.ValueOrDash(c.DefaultCacheRegistryUUID)},
		{"Default Cache Registry URL", output.ValueOrDash(c.DefaultCacheRegistryURL)},
	}

	if c.CreatedBy.ID != "" {
		rows = append(
			rows,
			[]string{"Created By Name", output.ValueOrDash(c.CreatedBy.Name)},
			[]string{"Created By Email", output.ValueOrDash(c.CreatedBy.Email)},
			[]string{"Created By ID", output.ValueOrDash(c.CreatedBy.ID)},
		)
	}

	if c.CreatedAt != nil {
		rows = append(rows, []string{"Created At", c.CreatedAt.Format(time.RFC3339)})
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "Viewing %s\n\n", output.ValueOrDash(c.Name))

	table := output.Table(
		[]string{"Field", "Value"},
		rows,
		map[string]string{"field": "dim", "value": "italic"},
	)

	sb.WriteString(table)
	return sb.String()
}
