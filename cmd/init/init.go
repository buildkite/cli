package init

import (
	"os"

	"github.com/alecthomas/kong"
	"github.com/buildkite/cli/v3/internal/cli"
	"github.com/buildkite/cli/v3/internal/config"
	bkIO "github.com/buildkite/cli/v3/internal/io"
	"github.com/buildkite/cli/v3/internal/pipeline/setup"
	"github.com/buildkite/cli/v3/pkg/cmd/factory"
)

type InitCmd struct {
	Template string `help:"Starter template: go, node, pipenv, ruby or empty (defaults to project recommendation)" enum:",go,node,pipenv,ruby,empty" default:""`
}

func (c *InitCmd) Run(kongCtx *kong.Context, globals cli.GlobalFlags) error {
	repo, err := factory.OpenRepository()
	if err != nil {
		return err
	}
	root, err := setup.Root(repo)
	if err != nil {
		return err
	}
	conf := config.New(nil, repo)
	interactive := !globals.DisableInput() && !conf.NoInput() && !bkIO.HasDataAvailable(os.Stdin)
	return setup.Ensure(root, c.Template, interactive, kongCtx.Stdout)
}
