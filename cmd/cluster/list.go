package cluster

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/alecthomas/kong"
	"github.com/buildkite/cli/v3/internal/cli"
	"github.com/buildkite/cli/v3/internal/cluster"
	bkIO "github.com/buildkite/cli/v3/internal/io"
	"github.com/buildkite/cli/v3/pkg/cmd/factory"
	"github.com/buildkite/cli/v3/pkg/cmd/validation"
	"github.com/buildkite/cli/v3/pkg/output"
	buildkite "github.com/buildkite/go-buildkite/v5"
)

type ListCmd struct {
	output.OutputFlags
}

func (c *ListCmd) Help() string {
	return `
List the clusters for an organization.

Examples:
  # List all clusters
  $ bk cluster list

  # List clusters in JSON format
  $ bk cluster list -o json
`
}

func (c *ListCmd) Run(kongCtx *kong.Context, globals cli.GlobalFlags) error {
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

	clusters, err := listClusters(ctx, f)
	if err != nil {
		return err
	}

	if format != output.FormatText {
		return output.Write(os.Stdout, clusters, format)
	}

	summary := cluster.ClusterViewTable(clusters...)

	writer, cleanup := bkIO.Pager(f.NoPager, f.Config.Pager())
	defer func() { _ = cleanup() }()

	fmt.Fprintf(writer, "%v\n", summary)

	return nil
}

func listClusters(ctx context.Context, f *factory.Factory) ([]buildkite.Cluster, error) {
	var clusters []buildkite.Cluster

	if err := bkIO.SpinWhile(f, "Loading clusters information", func() error {
		var apiErr error
		clusters, _, apiErr = f.RestAPIClient.Clusters.List(ctx, f.Config.OrganizationSlug(), nil)
		return apiErr
	}); err != nil {
		return nil, fmt.Errorf("error fetching cluster list: %v", err)
	}

	if clusters == nil {
		return []buildkite.Cluster{}, nil
	}
	return clusters, nil
}
