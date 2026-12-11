package cluster

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"sync"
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
	var err error

	if err = bkIO.SpinWhile(f, "Loading clusters information", func() error {
		var apiErr error
		clusters, _, apiErr = f.RestAPIClient.Clusters.List(ctx, f.Config.OrganizationSlug(), nil)
		return apiErr
	}); err != nil {
		return nil, fmt.Errorf("error fetching cluster list: %v", err)
	}

	clusterList := make([]buildkite.Cluster, len(clusters))
	var wg sync.WaitGroup
	errChan := make(chan error, len(clusters))
	for i, c := range clusters {
		wg.Add(1)
		go func(i int, c buildkite.Cluster) {
			defer wg.Done()
			clusterList[i] = buildkite.Cluster{
				Color:                    c.Color,
				CreatedAt:                c.CreatedAt,
				CreatedBy:                c.CreatedBy,
				DefaultQueueID:           c.DefaultQueueID,
				DefaultQueueURL:          c.DefaultQueueURL,
				DefaultCacheRegistryUUID: c.DefaultCacheRegistryUUID,
				DefaultCacheRegistryURL:  c.DefaultCacheRegistryURL,
				Description:              c.Description,
				Emoji:                    c.Emoji,
				GraphQLID:                c.GraphQLID,
				ID:                       c.ID,
				Name:                     c.Name,
				QueuesURL:                c.QueuesURL,
				URL:                      c.URL,
				WebURL:                   c.WebURL,
			}
		}(i, c)
	}

	go func() {
		wg.Wait()
		close(errChan)
	}()

	for err := range errChan {
		if err != nil {
			return nil, err
		}
	}

	return clusterList, nil
}
