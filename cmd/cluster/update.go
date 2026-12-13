package cluster

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/alecthomas/kong"
	"github.com/buildkite/cli/v3/internal/cli"
	bkIO "github.com/buildkite/cli/v3/internal/io"
	"github.com/buildkite/cli/v3/pkg/cmd/factory"
	"github.com/buildkite/cli/v3/pkg/cmd/validation"
	"github.com/buildkite/cli/v3/pkg/output"
	buildkite "github.com/buildkite/go-buildkite/v5"
)

type UpdateCmd struct {
	ClusterUUID              string `arg:"" help:"Cluster UUID to update" name:"cluster-uuid"`
	Name                     string `help:"New name for the cluster" optional:""`
	Description              string `help:"New description for the cluster" optional:""`
	Emoji                    string `help:"New emoji for the cluster (e.g. :rocket:)" optional:""`
	Color                    string `help:"New color hex code for the cluster (e.g. #FF0000)" optional:""`
	DefaultQueueID           string `help:"UUID of the queue to set as the default" optional:"" name:"default-queue-id"`
	DefaultCacheRegistryUUID string `help:"UUID of a cache registry in this cluster to set as the default" optional:"" name:"default-cache-registry-uuid"`
	output.OutputFlags
}

func (c *UpdateCmd) Help() string {
	return `
Update a cluster's settings.

At least one of --name, --description, --emoji, --color, --default-queue-id, or
--default-cache-registry-uuid must be provided.

Examples:
  # Update a cluster's name
  $ bk cluster update my-cluster-uuid --name "New Name"

  # Update description and color
  $ bk cluster update my-cluster-uuid --description "Updated description" --color "#00FF00"

  # Set the default queue
  $ bk cluster update my-cluster-uuid --default-queue-id my-queue-uuid

  # Set the default cache registry
  $ bk cluster update my-cluster-uuid --default-cache-registry-uuid my-registry-uuid

  # Output the updated cluster as JSON
  $ bk cluster update my-cluster-uuid --name "New Name" -o json
`
}

func (c *UpdateCmd) Validate() error {
	if c.Name == "" && c.Description == "" && c.Emoji == "" && c.Color == "" && c.DefaultQueueID == "" && c.DefaultCacheRegistryUUID == "" {
		return fmt.Errorf("at least one of --name, --description, --emoji, --color, --default-queue-id, or --default-cache-registry-uuid must be provided")
	}
	return nil
}

func (c *UpdateCmd) Run(kongCtx *kong.Context, globals cli.GlobalFlags) error {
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

	input := c.clusterUpdate()

	var cluster buildkite.Cluster
	if err = bkIO.SpinWhile(f, "Updating cluster", func() error {
		var apiErr error
		cluster, _, apiErr = f.RestAPIClient.Clusters.Update(ctx, f.Config.OrganizationSlug(), c.ClusterUUID, input)
		return apiErr
	}); err != nil {
		return fmt.Errorf("error updating cluster: %v", err)
	}

	clusterView := output.Viewable[buildkite.Cluster]{
		Data:   cluster,
		Render: renderClusterText,
	}

	if format != output.FormatText {
		return output.Write(os.Stdout, clusterView, format)
	}

	fmt.Fprintf(os.Stdout, "Cluster %s updated successfully\n\n", cluster.Name)
	return output.Write(os.Stdout, clusterView, format)
}

// clusterUpdate builds the request body from the flags that were set.
func (c *UpdateCmd) clusterUpdate() buildkite.ClusterUpdate {
	input := buildkite.ClusterUpdate{}
	if c.Name != "" {
		input.Name = buildkite.Some(c.Name)
	}
	if c.Description != "" {
		input.Description = buildkite.Some(c.Description)
	}
	if c.Emoji != "" {
		input.Emoji = buildkite.Some(c.Emoji)
	}
	if c.Color != "" {
		input.Color = buildkite.Some(c.Color)
	}
	if c.DefaultQueueID != "" {
		input.DefaultQueueID = buildkite.Some(c.DefaultQueueID)
	}
	if c.DefaultCacheRegistryUUID != "" {
		input.DefaultCacheRegistryUUID = buildkite.Some(c.DefaultCacheRegistryUUID)
	}
	return input
}
