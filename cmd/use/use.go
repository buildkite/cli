package use

import (
	"fmt"

	"github.com/alecthomas/kong"
	"github.com/buildkite/cli/v3/internal/cli"
	"github.com/buildkite/cli/v3/internal/config"
	"github.com/buildkite/cli/v3/internal/io"
	"github.com/buildkite/cli/v3/pkg/cmd/factory"
)

type UseCmd struct {
	OrganizationSlug string `arg:"" optional:"" help:"Organization slug to use"`
}

func (c *UseCmd) Help() string {
	return `Select a configured organization.

Examples:
	# Use the 'my-cool-org' configuration
	$ bk use my-cool-org

	# Interactively select an organization
	$ bk use
`
}

func (c *UseCmd) Run(kongCtx *kong.Context, globals cli.GlobalFlags) error {
	fmt.Fprintln(kongCtx.Stderr, "Warning: `bk use` is deprecated and will be removed in a future major release. Use `bk auth switch` instead.")

	f, err := factory.New(factory.WithDebug(globals.EnableDebug()))
	if err != nil {
		return err
	}
	if f.GitError != nil {
		return f.GitError
	}

	f.NoInput = f.NoInput || globals.DisableInput()

	var org *string
	if c.OrganizationSlug != "" {
		org = &c.OrganizationSlug
	}

	return useRun(org, f.Config, f.GitRepository != nil, f.NoInput)
}

func useRun(org *string, conf *config.Config, inGitRepo bool, noInput bool) error {
	var selected string

	// prompt to choose from configured orgs if one is not already selected
	if org == nil {
		var err error
		selected, err = io.PromptForOne("organization", conf.ConfiguredOrganizations(), noInput)
		if err != nil {
			return err
		}
	} else {
		selected = *org
	}

	// Only a saved selection makes this persistence operation a no-op.
	if conf.SavedOrganizationSlug() == selected {
		fmt.Printf("Using configuration for `%s`\n", selected)
		return nil
	}

	// if the selected org exists, use it
	if conf.HasConfiguredOrganization(selected) {
		fmt.Printf("Using configuration for `%s`\n", selected)
		return conf.SelectOrganization(selected, inGitRepo)
	}

	// If token exists in keychain or config but org marker is missing (selected_org in .bk.yaml), register it
	// so org switching/listing works going forward.
	if conf.HasStoredTokenForOrg(selected) {
		if err := conf.EnsureOrganization(selected); err != nil {
			return fmt.Errorf("failed to register configuration for `%s`: %w", selected, err)
		}
		fmt.Printf("Using configuration for `%s`\n", selected)
		return conf.SelectOrganization(selected, inGitRepo)
	}

	// if the selected org doesnt exist, recommend configuring it and error out
	return fmt.Errorf("no configuration found for `%s`. run `bk auth login` to add it", selected)
}
