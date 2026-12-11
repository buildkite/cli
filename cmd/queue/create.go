package queue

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

type CreateCmd struct {
	ClusterUUID        string `arg:"" help:"Cluster UUID to create the queue in" name:"cluster-uuid"`
	Key                string `help:"A unique key for the queue" required:""`
	Description        string `help:"A description of the queue" optional:""`
	RetryAgentAffinity string `help:"Retry agent affinity setting (prefer-warmest or prefer-different)" optional:"" name:"retry-agent-affinity"`
	InstanceShape      string `help:"Hosted instance shape; omit to create a self-hosted queue. See bk queue recommendations."`
	XcodeVersion       string `help:"Xcode version for a hosted macOS queue"`
	MacOSVersion       string `help:"macOS version for a hosted macOS queue" name:"macos-version"`
	output.OutputFlags
}

func (c *CreateCmd) Validate() error {
	if c.InstanceShape == "" && (c.XcodeVersion != "" || c.MacOSVersion != "") {
		return fmt.Errorf("--xcode-version and --macos-version require --instance-shape")
	}
	switch buildkite.RetryAgentAffinity(c.RetryAgentAffinity) {
	case "", buildkite.RetryAgentAffinityPreferWarmest, buildkite.RetryAgentAffinityPreferDifferent:
		return nil
	default:
		return fmt.Errorf(
			"invalid --retry-agent-affinity value %q: must be %s or %s",
			c.RetryAgentAffinity,
			buildkite.RetryAgentAffinityPreferWarmest,
			buildkite.RetryAgentAffinityPreferDifferent,
		)
	}
}

func (c *CreateCmd) Help() string {
	return `
Examples:
  # Create a queue with just a key
  $ bk queue create my-cluster-uuid --key my-queue

  # Create a queue with a description
  $ bk queue create my-cluster-uuid --key my-queue --description "My new queue"

  # Create a queue with retry agent affinity set
  $ bk queue create my-cluster-uuid --key my-queue --retry-agent-affinity prefer-different

  # Discover eligible missing hosted queues, then create one using its instance shape
  $ bk queue recommendations my-cluster-uuid
  $ bk queue create my-cluster-uuid --key linux-arm64 --instance-shape linux-arm64-2x4

  # Create a hosted macOS queue with a specific OS version
  $ bk queue create my-cluster-uuid --key macos --instance-shape macos-arm64-m4-6x28 --macos-version SEQUOIA

  # Create a queue and output as JSON
  $ bk queue create my-cluster-uuid --key my-queue -o json
`
}

func (c *CreateCmd) Run(kongCtx *kong.Context, globals cli.GlobalFlags) error {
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

	input := buildkite.ClusterQueueCreate{
		Key:         c.Key,
		Description: c.Description,
	}
	if c.RetryAgentAffinity != "" {
		input.RetryAgentAffinity = buildkite.RetryAgentAffinity(c.RetryAgentAffinity)
	}
	if c.InstanceShape != "" {
		input.HostedAgents = &buildkite.ClusterQueueHostedAgentsCreate{
			InstanceShape: c.InstanceShape,
			XcodeVersion:  c.XcodeVersion,
			MacOSVersion:  c.MacOSVersion,
		}
	}

	var queue buildkite.ClusterQueue
	if err = bkIO.SpinWhile(f, "Creating cluster queue", func() error {
		var apiErr error
		queue, _, apiErr = f.RestAPIClient.ClusterQueues.Create(ctx, f.Config.OrganizationSlug(), c.ClusterUUID, input)
		return apiErr
	}); err != nil {
		return fmt.Errorf("error creating cluster queue: %w", err)
	}

	queueView := output.Viewable[buildkite.ClusterQueue]{
		Data:   queue,
		Render: renderQueueText,
	}

	if format != output.FormatText {
		return output.Write(os.Stdout, queueView, format)
	}

	writer, cleanup := bkIO.Pager(f.NoPager, f.Config.Pager())
	defer func() { _ = cleanup() }()

	fmt.Fprintf(writer, "Queue %s created successfully\n\n", queue.Key)
	return output.Write(writer, queueView, format)
}
