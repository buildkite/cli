package agent

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"

	"github.com/alecthomas/kong"
	"github.com/buildkite/cli/v3/internal/cli"
	bkIO "github.com/buildkite/cli/v3/internal/io"
	"github.com/buildkite/cli/v3/pkg/cmd/factory"
	"github.com/buildkite/cli/v3/pkg/cmd/validation"
	"github.com/mattn/go-isatty"
)

type StopCmd struct {
	Agents []string `arg:"" optional:"" help:"Agent IDs to stop"`
	Force  bool     `help:"Force stop the agent. Terminating any jobs in progress"`
	Limit  int64    `help:"Limit parallel API requests" short:"l" default:"5"`
}

func (c *StopCmd) Help() string {
	return `Instruct one or more agents to stop accepting new build jobs and shut itself down.
Agents can be supplied as positional arguments or, when none are given, from STDIN,
one per line.

If the "ORGANIZATION_SLUG/" portion of the "ORGANIZATION_SLUG/UUID" agent argument
is omitted, it uses the currently selected organization.

The --force flag applies to all agents that are stopped.

Examples:
  # Stop a single agent
  $ bk agent stop 0198d108-a532-4a62-9bd7-b2e744bf5c45

  # Stop multiple agents
  $ bk agent stop agent-1 agent-2 agent-3

  # Force stop an agent
  $ bk agent stop 0198d108-a532-4a62-9bd7-b2e744bf5c45 --force

  # Stop agents from STDIN
  $ cat agent-ids.txt | bk agent stop`
}

func (c *StopCmd) Run(kongCtx *kong.Context, globals cli.GlobalFlags) error {
	f, err := factory.New(factory.WithDebug(globals.EnableDebug()))
	if err != nil {
		return err
	}

	f.SkipConfirm = globals.SkipConfirmation()
	f.NoInput = f.NoInput || globals.DisableInput()
	f.Quiet = f.Quiet || globals.IsQuiet()

	if err := validation.ValidateConfiguration(f.Config, kongCtx.Command()); err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	go func() {
		select {
		case <-sigCh:
			cancel()
		case <-ctx.Done():
			return
		}
	}()

	limit := max(c.Limit, 1)

	agentIDs, err := agentIDsToStop(c.Agents, os.Stdin)
	if err != nil {
		return err
	}

	writer := os.Stdout
	isTTY := isatty.IsTerminal(writer.Fd())

	total := len(agentIDs)
	label := "Stopping agents"
	if total == 1 {
		label = "Stopping agent"
	}

	workerCount := int(min(limit, int64(total)))

	work := make(chan string, workerCount)
	updates := make(chan stopResult, workerCount)

	var wg sync.WaitGroup
	for i := 0; i < workerCount; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for agentID := range work {
				if ctx.Err() != nil {
					updates <- stopResult{id: agentID, err: ctx.Err()}
					continue
				}
				updates <- stopAgent(ctx, agentID, f, c.Force)
			}
		}()
	}

	go func() {
		for _, id := range agentIDs {
			select {
			case <-ctx.Done():
				close(work)
				return
			case work <- id:
			}
		}
		close(work)
	}()

	go func() {
		wg.Wait()
		close(updates)
	}()

	succeeded := 0
	failed := 0
	completed := 0
	var errorDetails []string

	if !f.Quiet {
		line := bkIO.ProgressLine(label, completed, total, succeeded, failed, 24)
		if isTTY {
			fmt.Fprint(writer, line)
		} else {
			fmt.Fprintln(writer, line)
		}
	}

	for update := range updates {
		completed++
		if update.err != nil {
			failed++
			errorDetails = append(errorDetails, fmt.Sprintf("FAILED %s: %v", update.id, update.err))
		} else {
			succeeded++
		}

		if !f.Quiet {
			line := bkIO.ProgressLine(label, completed, total, succeeded, failed, 24)
			if isTTY {
				fmt.Fprintf(writer, "\r%s", line)
			} else {
				fmt.Fprintln(writer, line)
			}
		}
	}

	if !f.Quiet && isTTY {
		fmt.Fprintln(writer)
	}

	summaryWriter := writer
	if failed > 0 {
		summaryWriter = os.Stderr
	}

	if len(errorDetails) > 0 {
		fmt.Fprintln(summaryWriter)
		for _, detail := range errorDetails {
			fmt.Fprintln(summaryWriter, detail)
		}
	}

	if !f.Quiet {
		agentLabel := pluralize("agent", total)
		failedLabel := pluralize("agent", failed)
		if failed > 0 {
			fmt.Fprintf(summaryWriter, "\nStopped %d of %d %s (%d %s failed)\n", succeeded, total, agentLabel, failed, failedLabel)
		} else {
			fmt.Fprintf(summaryWriter, "\nSuccessfully stopped %d of %d %s\n", succeeded, total, agentLabel)
		}
	}

	if failed > 0 {
		return fmt.Errorf("failed to stop %d of %d %s (see above for details)", failed, total, pluralize("agent", total))
	}

	return nil
}

// agentIDsToStop returns the agent IDs given as arguments. It reads IDs
// from stdin, one per line, only when no arguments are given, so that a
// non-TTY stdin in CI or a script does not replace the arguments.
func agentIDsToStop(args []string, stdin io.Reader) ([]string, error) {
	var agentIDs []string
	if len(args) > 0 {
		for _, id := range args {
			if strings.TrimSpace(id) != "" {
				agentIDs = append(agentIDs, id)
			}
		}
	} else if bkIO.HasDataAvailable(stdin) {
		scanner := bufio.NewScanner(stdin)
		for scanner.Scan() {
			id := scanner.Text()
			if strings.TrimSpace(id) != "" {
				agentIDs = append(agentIDs, id)
			}
		}

		if err := scanner.Err(); err != nil {
			return nil, err
		}
	}

	if len(agentIDs) == 0 {
		return nil, errors.New("must supply agents to stop")
	}

	return agentIDs, nil
}

type stopResult struct {
	id  string
	err error
}

func pluralize(word string, count int) string {
	if count == 1 {
		return word
	}
	return word + "s"
}

func stopAgent(ctx context.Context, id string, f *factory.Factory, force bool) stopResult {
	org, agentID, err := parseAgentArg(id, f.Config)
	if err != nil {
		return stopResult{id: id, err: err}
	}
	_, err = f.RestAPIClient.Agents.Stop(ctx, org, agentID, force)
	return stopResult{id: id, err: err}
}
