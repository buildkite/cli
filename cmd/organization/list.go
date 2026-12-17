package organization

import (
	"fmt"
	"os"
	"slices"
	"strconv"

	"github.com/alecthomas/kong"
	"github.com/buildkite/cli/v3/internal/cli"
	bkIO "github.com/buildkite/cli/v3/internal/io"
	"github.com/buildkite/cli/v3/pkg/cmd/factory"
	"github.com/buildkite/cli/v3/pkg/output"
)

type ListCmd struct {
	output.OutputFlags
}

type Organization struct {
	Slug     string `json:"slug" yaml:"slug"`
	Selected bool   `json:"selected" yaml:"selected"`
}

func (c *ListCmd) Help() string {
	return `List configured organizations.

Examples:
  # List all configured organizations (JSON by default)
  $ bk organization list

  # List organizations in text format
  $ bk organization list -o text
`
}

func (c *ListCmd) Run(kongCtx *kong.Context, globals cli.GlobalFlags) error {
	fmt.Fprintln(kongCtx.Stderr, "Warning: `bk organization list` is deprecated and will be removed in a future major release. Use `bk auth status` or `bk auth switch` instead.")

	f, err := factory.New(factory.WithDebug(globals.EnableDebug()))
	if err != nil {
		return err
	}

	f.NoPager = f.NoPager || globals.DisablePager()

	format := output.ResolveFormat(c.Output, f.Config.OutputFormat())
	orgs := f.Config.ConfiguredOrganizations()
	if len(orgs) == 0 {
		return output.WriteTextOrStructured(os.Stdout, format, []Organization{}, "No organizations configured. Run `bk auth login` to add one.")
	}

	slices.Sort(orgs)
	selectedOrg := f.Config.OrganizationSlug()

	organizations := make([]Organization, len(orgs))
	for i, org := range orgs {
		organizations[i] = Organization{
			Slug:     org,
			Selected: org == selectedOrg,
		}
	}

	if format != output.FormatText {
		return output.Write(os.Stdout, organizations, format)
	}

	rows := make([][]string, 0, len(organizations))
	for _, org := range organizations {
		rows = append(rows, []string{org.Slug, strconv.FormatBool(org.Selected)})
	}

	table := output.Table(
		[]string{"Organization Slug", "Selected"},
		rows,
		map[string]string{"organization slug": "bold", "selected": "italic"},
	)

	writer, cleanup := bkIO.Pager(f.NoPager, f.Config.Pager())
	defer func() { _ = cleanup() }()

	fmt.Fprintf(writer, "Showing configured organization(s)\n\n%s\n", table)

	return nil
}
