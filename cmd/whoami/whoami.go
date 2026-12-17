package whoami

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/alecthomas/kong"
	"github.com/buildkite/cli/v3/internal/cli"
	"github.com/buildkite/cli/v3/pkg/cmd/factory"
	"github.com/buildkite/cli/v3/pkg/cmd/validation"
	"github.com/buildkite/cli/v3/pkg/output"
	"github.com/buildkite/go-buildkite/v5"
)

type WhoAmIOutput struct {
	OrganizationSlug string                `json:"organization_slug"`
	Token            buildkite.AccessToken `json:"token"`
}

func (w WhoAmIOutput) TextOutput() string {
	b := strings.Builder{}

	fmt.Fprintf(&b, "Current organization: %s\n", w.OrganizationSlug)
	b.WriteRune('\n')
	fmt.Fprintf(&b, "API Token UUID:        %s\n", w.Token.UUID)
	fmt.Fprintf(&b, "API Token Description: %s\n", w.Token.Description)
	fmt.Fprintf(&b, "API Token Scopes:      %v\n", w.Token.Scopes)
	b.WriteRune('\n')
	fmt.Fprintf(&b, "API Token user name:  %s\n", w.Token.User.Name)
	fmt.Fprintf(&b, "API Token user email: %s\n", w.Token.User.Email)

	return b.String()
}

type WhoAmICmd struct {
	output.OutputFlags
}

func (c *WhoAmICmd) Help() string {
	return `
It returns information on the current session.

Examples:
	# List the current token session
	$ bk whoami

	# List the current token session in JSON format
	$ bk whoami -o json
`
}

func (c *WhoAmICmd) Run(kongCtx *kong.Context, globals cli.GlobalFlags) error {
	fmt.Fprintln(kongCtx.Stderr, "Warning: `bk whoami` is deprecated and will be removed in a future major release. Use `bk auth status` instead.")

	f, err := factory.New(factory.WithDebug(globals.EnableDebug()))
	if err != nil {
		return err
	}

	if err := validation.ValidateConfiguration(f.Config, kongCtx.Command()); err != nil {
		return err
	}

	format := output.ResolveFormat(c.Output, f.Config.OutputFormat())

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	orgSlug := f.Config.OrganizationSlug()

	if orgSlug == "" {
		orgSlug = "<None>"
	}

	token, _, err := f.RestAPIClient.AccessTokens.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get access token: %w", err)
	}

	w := WhoAmIOutput{
		OrganizationSlug: orgSlug,
		Token:            token,
	}

	err = output.Write(os.Stdout, w, format)
	if err != nil {
		return fmt.Errorf("failed to write output: %w", err)
	}

	return nil
}
