package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/alecthomas/kong"

	"github.com/buildkite/cli/v3/cmd/agent"
	"github.com/buildkite/cli/v3/cmd/api"
	"github.com/buildkite/cli/v3/cmd/artifacts"
	"github.com/buildkite/cli/v3/cmd/auth"
	"github.com/buildkite/cli/v3/cmd/browse"
	"github.com/buildkite/cli/v3/cmd/build"
	"github.com/buildkite/cli/v3/cmd/cache/registry"
	"github.com/buildkite/cli/v3/cmd/cluster"
	bkConfig "github.com/buildkite/cli/v3/cmd/config"
	"github.com/buildkite/cli/v3/cmd/configure"
	"github.com/buildkite/cli/v3/cmd/help"
	bkInit "github.com/buildkite/cli/v3/cmd/init"
	"github.com/buildkite/cli/v3/cmd/job"
	"github.com/buildkite/cli/v3/cmd/maintainer"
	"github.com/buildkite/cli/v3/cmd/organization"
	"github.com/buildkite/cli/v3/cmd/pipeline"
	"github.com/buildkite/cli/v3/cmd/pkg"
	"github.com/buildkite/cli/v3/cmd/preflight"
	"github.com/buildkite/cli/v3/cmd/queue"
	"github.com/buildkite/cli/v3/cmd/repositoryconnection"
	"github.com/buildkite/cli/v3/cmd/secret"
	"github.com/buildkite/cli/v3/cmd/skill"
	"github.com/buildkite/cli/v3/cmd/team"
	updatePkg "github.com/buildkite/cli/v3/cmd/update"
	"github.com/buildkite/cli/v3/cmd/use"
	"github.com/buildkite/cli/v3/cmd/user"
	versionPkg "github.com/buildkite/cli/v3/cmd/version"
	"github.com/buildkite/cli/v3/cmd/whoami"
	"github.com/buildkite/cli/v3/internal/cli"
	"github.com/buildkite/cli/v3/internal/config"
	bkErrors "github.com/buildkite/cli/v3/internal/errors"
	pipelineResolver "github.com/buildkite/cli/v3/internal/pipeline/resolver"
	"github.com/buildkite/cli/v3/pkg/analytics"
	"github.com/buildkite/cli/v3/pkg/cmd/factory"
)

// Kong CLI structure, with base commands defined as additional commands are defined in their respective files
type CLI struct {
	// Global flags
	Org                  string                  `help:"Organization slug for this invocation (overrides environment and configuration)"`
	Yes                  bool                    `help:"Skip all confirmation prompts" short:"y"`
	NoInput              bool                    `help:"Disable all interactive prompts" name:"no-input"`
	Quiet                bool                    `help:"Suppress progress output" short:"q"`
	NoPager              bool                    `help:"Disable pager for text output" name:"no-pager"`
	Debug                bool                    `help:"Log HTTP API traffic to stderr; bodies may contain sensitive data" aliases:"verbose"`
	Agent                AgentCmd                `cmd:"" help:"Manage agents"`
	Api                  ApiCmd                  `cmd:"" help:"Interact with the Buildkite API"`
	Artifacts            ArtifactsCmd            `cmd:"" help:"Manage pipeline build artifacts"`
	Auth                 AuthCmd                 `cmd:"" help:"Authenticate with Buildkite"`
	Browse               BrowseCmd               `cmd:"" help:"Open Buildkite resources in a web browser"`
	Build                BuildCmd                `cmd:"" help:"Manage pipeline builds"`
	Cache                CacheCmd                `cmd:"" help:"Manage Buildkite cache resources"`
	Cluster              ClusterCmd              `cmd:"" help:"Manage organization clusters"`
	Maintainer           MaintainerCmd           `cmd:"" help:"Manage cluster maintainers"`
	Queue                QueueCmd                `cmd:"" help:"Manage cluster queues"`
	Secret               SecretCmd               `cmd:"" help:"Manage cluster secrets"`
	Skill                SkillCmd                `cmd:"" help:"Manage Buildkite skills for AI coding agents"`
	Team                 TeamCmd                 `cmd:"" help:"Manage organization teams"`
	Config               bkConfig.ConfigCmd      `cmd:"" help:"Manage CLI configuration"`
	Configure            ConfigureCmd            `cmd:"" help:"Configure Buildkite API token" hidden:""`
	HelpTopic            help.HelpCmd            `cmd:"" name:"help" help:"Show a help topic or the help for a command"`
	Init                 bkInit.InitCmd          `cmd:"" help:"Initialize a pipeline.yaml file"`
	Job                  JobCmd                  `cmd:"" help:"Manage jobs within a build"`
	Organization         OrganizationCmd         `cmd:"" help:"Manage organizations" aliases:"org"`
	Pipeline             PipelineCmd             `cmd:"" help:"Manage pipelines"`
	RepositoryConnection RepositoryConnectionCmd `cmd:"" help:"View organization repository connections and their GitHub API rate limits" aliases:"repo-connection"`
	Package              PackageCmd              `cmd:"" help:"Manage packages"`
	Preflight            PreflightCmd            `cmd:"" help:"Run a build against a snapshot of the local working tree (experimental)"`
	Use                  use.UseCmd              `cmd:"" help:"Select an organization" hidden:""`
	User                 UserCmd                 `cmd:"" help:"Invite users to the organization"`
	Update               updatePkg.UpdateCmd     `cmd:"" help:"Update the installed bk CLI or print update instructions"`
	Version              VersionCmd              `cmd:"" help:"Print the version of the CLI being used"`
	Whoami               whoami.WhoAmICmd        `cmd:"" help:"Print the current user and organization" hidden:""`
}

// Help adds the help topics to the root help.
func (c *CLI) Help() string {
	return help.TopicList()
}

// AfterApply forwards the shared flag to commands whose organization argument
// has semantics beyond selecting the default organization (such as OAuth login
// or overriding a qualified pipeline).
func (c *CLI) AfterApply(ctx *kong.Context) error {
	var orgProvided, allProvided bool
	for _, trace := range ctx.Path {
		if trace.Flag != nil {
			orgProvided = orgProvided || trace.Flag.Name == "org"
			allProvided = allProvided || trace.Flag.Name == "all"
		}
	}
	// Kong's xor groups do not span root and subcommand flags. Preserve the
	// logout conflict by flag presence, including --org="" and --all=false.
	if ctx.Command() == "auth logout" && orgProvided && allProvided {
		return errors.New("--org and --all cannot be used together")
	}
	if err := c.resolveOrganizationTargets(ctx); err != nil {
		return err
	}

	c.Auth.Login.Org = c.Org
	c.Auth.Logout.Org = c.Org
	c.Pipeline.List.Org = c.Org
	c.Pipeline.View.Org = c.Org
	c.Pipeline.Create.Org = c.Org
	c.Pipeline.Copy.Org = c.Org
	c.Configure.Org = c.Org
	if !orgProvided {
		c.Configure.Org = os.Getenv("BUILDKITE_ORGANIZATION_SLUG")
	}
	return nil
}

// resolveOrganizationTargets reconciles --org with the organization named in
// qualified pipeline or build targets (org/pipeline, org/pipeline/number, or
// a Buildkite URL). An explicit --org must agree with every qualified target.
// Without --org, the first qualified target selects the organization for this
// invocation so credentials and ambient lookups match the target, and any
// later qualified target must agree with it.
func (c *CLI) resolveOrganizationTargets(ctx *kong.Context) error {
	// Only job list uses pipeline/build targets; the corresponding flags on
	// other job commands are deprecated and ignored.
	if strings.HasPrefix(ctx.Command(), "job ") && !strings.HasPrefix(ctx.Command(), "job list") {
		return nil
	}
	// Some commands give a qualified target a meaning other than "act in this
	// organization": browse builds a URL from the target without calling the
	// API, so it must not require that organization's credentials, and
	// pipeline copy reads the source from the named organization but creates
	// the copy in the selected organization unless --target names another.
	// Those keep the selected organization unless --org is given.
	if c.Org == "" && (strings.HasPrefix(ctx.Command(), "browse") || strings.HasPrefix(ctx.Command(), "pipeline copy")) {
		return nil
	}
	source := "--org"
	for _, trace := range ctx.Path {
		var value *kong.Value
		if trace.Flag != nil {
			value = trace.Flag.Value
		} else {
			value = trace.Positional
		}
		if value == nil || (value.Name != "pipeline" && value.Name != "build" && value.Name != "build-number") {
			continue
		}
		target, ok := value.Target.Interface().(string)
		if !ok {
			continue
		}
		org := pipelineResolver.QualifiedOrganization(target)
		switch {
		case org == "":
			continue
		case c.Org == "":
			c.Org = org
			source = fmt.Sprintf("%s %q", value.Name, target)
		case org != c.Org:
			if source == "--org" {
				return fmt.Errorf("--org %q conflicts with organization %q in %s %q; use matching organizations or omit --org", c.Org, org, value.Name, target)
			}
			return fmt.Errorf("organization %q in %s conflicts with organization %q in %s %q; use matching organizations", c.Org, source, org, value.Name, target)
		}
	}
	return nil
}

type (
	VersionCmd struct {
		versionPkg.VersionCmd `cmd:"" help:"Print the version of the CLI being used"`
	}
	AuthCmd struct {
		Login  auth.LoginCmd  `cmd:"" help:"Login to Buildkite using OAuth or an API token"`
		Logout auth.LogoutCmd `cmd:"" help:"Logout and remove stored credentials"`
		Status auth.StatusCmd `cmd:"" help:"Print the current user auth status"`
		Switch auth.SwitchCmd `cmd:"" help:"Switch to a different organization" aliases:"use"`
		Token  auth.TokenCmd  `cmd:"" help:"Print the stored API token for the current organization"`
	}
	AgentCmd struct {
		Install agent.InstallCmd `cmd:"" help:"Install the buildkite-agent binary locally."`
		Run     agent.RunCmd     `cmd:"" help:"Run an ephemeral buildkite-agent locally."`
		Pause   agent.PauseCmd   `cmd:"" help:"Pause a Buildkite agent."`
		List    agent.ListCmd    `cmd:"" help:"List agents." alias:"ls"`
		Resume  agent.ResumeCmd  `cmd:"" help:"Resume a Buildkite agent."`
		Stop    agent.StopCmd    `cmd:"" help:"Stop Buildkite agents."`
		View    agent.ViewCmd    `cmd:"" help:"View details of an agent."`
	}
	ApiCmd struct {
		api.ApiCmd `cmd:"" help:"Interact with the Buildkite API"`
	}
	BrowseCmd struct {
		browse.BrowseCmd `cmd:"" help:"Open Buildkite resources in a web browser"`
	}
	ArtifactsCmd struct {
		Download artifacts.DownloadCmd `cmd:"" help:"Download artifacts from a build."`
		List     artifacts.ListCmd     `cmd:"" help:"List artifacts for a build or a job in a build." aliases:"ls"`
	}
	BuildCmd struct {
		Create          build.CreateCmd          `cmd:"" aliases:"new" help:"Create a new build."` // Aliasing "new" because we've renamed this to "create", but we need to support backwards compatibility
		Cancel          build.CancelCmd          `cmd:"" help:"Cancel a build."`
		Compare         build.CompareCmd         `cmd:"" help:"Compare final job attempts between two builds."`
		Annotations     build.AnnotationsCmd     `cmd:"" help:"List a build's annotations, including HTML bodies."`
		FailedTests     build.FailedTestsCmd     `cmd:"" help:"List tests with failed executions in a build."`
		RetryFailedJobs build.RetryFailedJobsCmd `cmd:"" help:"Queue retries for failed jobs in a build (may repeat side effects)."`
		StepUploads     build.StepUploadsCmd     `cmd:"" help:"List dynamic step uploads for a build."`
		View            build.ViewCmd            `cmd:"" help:"View build information."`
		List            build.ListCmd            `cmd:"" help:"List builds." aliases:"ls"`
		Download        build.DownloadCmd        `cmd:"" help:"Download resources for a build."`
		Rebuild         build.RebuildCmd         `cmd:"" help:"Rebuild a build."`
		Watch           build.WatchCmd           `cmd:"" help:"Watch a build's progress in real-time."`
	}
	CacheCmd struct {
		Registry CacheRegistryCmd `cmd:"" help:"Manage cluster cache registries"`
	}
	CacheRegistryCmd struct {
		List   registry.ListCmd   `cmd:"" help:"List cluster cache registries." aliases:"ls"`
		View   registry.ViewCmd   `cmd:"" help:"View a cluster cache registry."`
		Create registry.CreateCmd `cmd:"" help:"Create a new cluster cache registry."`
		Update registry.UpdateCmd `cmd:"" help:"Update a cluster cache registry."`
		Delete registry.DeleteCmd `cmd:"" help:"Delete a cluster cache registry." aliases:"rm"`
	}
	ClusterCmd struct {
		List   cluster.ListCmd   `cmd:"" help:"List clusters." aliases:"ls"`
		View   cluster.ViewCmd   `cmd:"" help:"View cluster information."`
		Create cluster.CreateCmd `cmd:"" help:"Create a new cluster."`
		Update cluster.UpdateCmd `cmd:"" help:"Update a cluster."`
		Delete cluster.DeleteCmd `cmd:"" help:"Delete a cluster." aliases:"rm"`
	}
	ConfigureCmd struct {
		configure.ConfigureCmd `cmd:"" help:"Configure Buildkite API token"`
	}
	JobCmd struct {
		Cancel       job.CancelCmd       `cmd:"" help:"Cancel a job."`
		Environment  job.EnvironmentCmd  `cmd:"" help:"Read a job's environment variables (sensitive output)."`
		FlakyTests   job.FlakyTestsCmd   `cmd:"" help:"List failed tests currently labeled flaky by Test Engine for a failed job."`
		List         job.ListCmd         `cmd:"" help:"List jobs." aliases:"ls"`
		Log          job.LogCmd          `cmd:"" help:"Get logs for a job."`
		Reprioritize job.ReprioritizeCmd `cmd:"" help:"Reprioritize a job." aliases:"priority"`
		Retry        job.RetryCmd        `cmd:"" help:"Retry a job."`
		SSH          job.SSHCmd          `cmd:"" help:"Connect to a running hosted job over SSH."`
		Unblock      job.UnblockCmd      `cmd:"" help:"Unblock a job."`
		VNC          job.VNCCmd          `cmd:"" help:"Connect to a running hosted macOS job over VNC."`
	}
	MaintainerCmd struct {
		List   maintainer.ListCmd   `cmd:"" help:"List cluster maintainers." aliases:"ls"`
		Create maintainer.CreateCmd `cmd:"" help:"Create a cluster maintainer."`
		Delete maintainer.DeleteCmd `cmd:"" help:"Delete a cluster maintainer." aliases:"rm"`
	}
	OrganizationCmd struct {
		List organization.ListCmd `cmd:"" help:"List configured organizations." aliases:"ls"`
	}
	PackageCmd struct {
		Push     pkg.PushCmd        `cmd:"" help:"Push a new package to a Buildkite registry"`
		Registry PackageRegistryCmd `cmd:"" help:"Manage public or private visibility for Packages registries"`
	}
	PackageRegistryCmd struct {
		Update pkg.RegistryUpdateCmd `cmd:"" help:"Set a Packages registry to public or private"`
	}
	PipelineCmd struct {
		Copy     pipeline.CopyCmd     `cmd:"" help:"Copy an existing pipeline." aliases:"cp"`
		Create   pipeline.CreateCmd   `cmd:"" help:"Create a new pipeline."`
		List     pipeline.ListCmd     `cmd:"" help:"List pipelines." aliases:"ls"`
		Convert  pipeline.ConvertCmd  `cmd:"" help:"Convert a CI/CD pipeline configuration to Buildkite format." aliases:"migrate"`
		Validate pipeline.ValidateCmd `cmd:"" help:"Validate a pipeline YAML file."`
		View     pipeline.ViewCmd     `cmd:"" help:"View a pipeline."`
	}
	RepositoryConnectionCmd struct {
		List repositoryconnection.ListCmd `cmd:"" help:"List repository connections." aliases:"ls"`
		View repositoryconnection.ViewCmd `cmd:"" help:"View a repository connection and its GitHub API rate limit."`
	}
	TeamCmd struct {
		List   team.ListCmd   `cmd:"" help:"List teams." aliases:"ls"`
		View   team.ViewCmd   `cmd:"" help:"View team information."`
		Create team.CreateCmd `cmd:"" help:"Create a new team."`
		Update team.UpdateCmd `cmd:"" help:"Update a team."`
		Delete team.DeleteCmd `cmd:"" help:"Delete a team." aliases:"rm"`
	}
	PreflightCmd struct {
		Run     preflight.RunCmd     `cmd:"" default:"withargs" help:"Run a build against a snapshot of the local working tree (experimental)"`
		Cleanup preflight.CleanupCmd `cmd:"" help:"Clean up completed preflight branches (experimental)"`
	}
	QueueCmd struct {
		List            queue.ListCmd            `cmd:"" help:"List cluster queues." aliases:"ls"`
		Recommendations queue.RecommendationsCmd `cmd:"" help:"List eligible missing hosted starter queues."`
		View            queue.ViewCmd            `cmd:"" help:"View a cluster queue."`
		Create          queue.CreateCmd          `cmd:"" help:"Create a new cluster queue."`
		Update          queue.UpdateCmd          `cmd:"" help:"Update a cluster queue."`
		Delete          queue.DeleteCmd          `cmd:"" help:"Delete a cluster queue." aliases:"rm"`
		Pause           queue.PauseCmd           `cmd:"" help:"Pause dispatch for a cluster queue."`
		Resume          queue.ResumeCmd          `cmd:"" help:"Resume dispatch for a cluster queue."`
	}
	SecretCmd struct {
		List    secret.ListCmd   `cmd:"" help:"List secrets for a cluster." aliases:"ls"`
		Get     secret.GetCmd    `cmd:"" help:"View a cluster secret."`
		Create  secret.CreateCmd `cmd:"" help:"Create a new cluster secret."`
		Update  secret.UpdateCmd `cmd:"" help:"Update a cluster secret."`
		Delete  secret.DeleteCmd `cmd:"" help:"Delete a cluster secret." aliases:"rm"`
		Migrate SecretMigrateCmd `cmd:"" help:"Migrate secrets from another provider."`
	}
	SecretMigrateCmd struct {
		GitHubActions secret.MigrateGitHubActionsCmd `cmd:"" name:"github-actions" help:"Migrate GitHub Actions repository secrets."`
	}
	SkillCmd struct {
		Add    skill.AddCmd    `cmd:"" help:"Install a Buildkite skill."`
		Update skill.UpdateCmd `cmd:"" help:"Update an installed Buildkite skill."`
		Delete skill.DeleteCmd `cmd:"" help:"Delete an installed Buildkite skill." aliases:"rm"`
	}
	UserCmd struct {
		Invite user.InviteCmd `cmd:"" help:"Invite users to your organization."`
	}
)

func (c PreflightCmd) Help() string {
	return preflight.HelpText()
}

func handleError(err error) (exitCode int) {
	bkErrors.NewHandler().WithExitFunc(func(code int) { exitCode = code }).Handle(err)
	return exitCode
}

// commandTelemetry uses Kong's schema names, never argument values or error text.
func commandTelemetry(ctx *kong.Context, err error) (command, outcome string) {
	outcome = "success"
	if err != nil {
		outcome = "error"
		var parseErr *kong.ParseError
		if errors.As(err, &parseErr) {
			ctx = parseErr.Context
			// Kong does not expose a typed unknown-command error. An unexpected
			// argument at a command branch means no subcommand matched; invalid
			// flags, missing arguments and extra leaf arguments remain errors.
			if ctx != nil && strings.HasPrefix(err.Error(), "unexpected argument ") {
				node := ctx.Selected()
				if node == nil {
					node = ctx.Model.Node
				}
				for _, child := range node.Children {
					if child.Type == kong.CommandNode {
						outcome = "unknown_command"
						break
					}
				}
			}
		}
	}
	if ctx != nil {
		command = analytics.ParseSubcommand(ctx.Command())
	}
	return command, outcome
}

func newKongParser(cli *CLI, options ...kong.Option) (*kong.Kong, error) {
	baseOptions := []kong.Option{
		kong.Name("bk"),
		kong.Description("Work with Buildkite from the command line."),
		kong.Vars{
			// Empty default allows commands to fall back to config value
			"output_default_format": "",
			"skill_repo":            "buildkite/skills",
			"skill_branch":          "main",
		},
	}
	baseOptions = append(baseOptions, options...)

	return kong.New(cli, baseOptions...)
}

func renderHelp(args []string) (string, error) {
	cli := &CLI{}
	var stdout, stderr bytes.Buffer
	parser, err := newKongParser(
		cli,
		kong.Writers(&stdout, &stderr),
		kong.Exit(func(int) {}),
	)
	if err != nil {
		return "", err
	}
	applyExperiments(parser, config.New(nil, nil))
	if _, err := parser.Parse(args); err != nil {
		if stdout.Len() > 0 {
			return stdout.String(), nil
		}
		return "", err
	}
	return stdout.String(), nil
}

func renderPreflightHelp() (string, error) {
	parentHelp, err := renderHelp([]string{"preflight", "--help"})
	if err != nil {
		return "", err
	}

	runHelp, err := renderHelp([]string{"preflight", "run", "--help"})
	if err != nil {
		return "", err
	}

	parentFlagsStart := strings.Index(parentHelp, "\nFlags:\n")
	parentCommandsStart := strings.Index(parentHelp, "\nCommands:\n")
	runFlagsStart := strings.Index(runHelp, "\nFlags:\n")
	if parentFlagsStart == -1 || parentCommandsStart == -1 || runFlagsStart == -1 {
		return parentHelp, nil
	}

	return parentHelp[:parentFlagsStart] + runHelp[runFlagsStart:] + parentHelp[parentCommandsStart:], nil
}

func isPreflightHelpRequest(args []string) bool {
	switch {
	case len(args) == 2 && args[0] == "preflight" && (args[1] == "--help" || args[1] == "-h"):
		return true
	case len(args) == 2 && args[0] == "help" && args[1] == "preflight":
		return true
	default:
		return false
	}
}

// applyExperiments toggles visibility of experimental commands based on config.
func applyExperiments(parser *kong.Kong, conf *config.Config) {
	for _, node := range parser.Model.Children {
		switch node.Name {
		case config.ExperimentPreflight:
			node.Hidden = !conf.HasExperiment(config.ExperimentPreflight)
		}
	}
}

func main() {
	os.Exit(run())
}

func run() int {
	// Handle no-args and "help" cases by showing help instead of error
	// This addresses the Kong limitation described in https://github.com/alecthomas/kong/issues/33
	if len(os.Args) <= 1 || (len(os.Args) == 2 && os.Args[1] == "help") {
		cli := &CLI{}
		parser, err := newKongParser(cli)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			return 1
		}
		applyExperiments(parser, config.New(nil, nil))
		_, _ = parser.Parse([]string{"--help"})
		return 0
	}

	// Handle --version and -V flags at the top level
	if len(os.Args) == 2 && (os.Args[1] == "--version" || os.Args[1] == "-V") {
		fmt.Print(versionPkg.Format(versionPkg.Version))
		return 0
	}

	args := os.Args[1:]

	if isPreflightHelpRequest(args) {
		help, err := renderPreflightHelp()
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			return 1
		}
		fmt.Print(help)
		return 0
	}

	cliInstance := &CLI{}

	conf := config.New(nil, nil)

	// Must run before kong dispatches: bk auth login builds its keyring
	// before factory.New() does.
	factory.ApplyCredentialStoreFromConfig(conf)

	// Pause PostHog telemetry to limit ingestion costs.
	tracker := analytics.Init(versionPkg.Version, false)
	defer tracker.Close()
	tracker.SetOrg(conf.OrganizationSlug())

	parser, err := newKongParser(cliInstance)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	applyExperiments(parser, conf)
	ctx, err := parser.Parse(args)
	if err != nil {
		tracker.TrackCommand(commandTelemetry(ctx, err))

		var parseErr *kong.ParseError
		if errors.As(err, &parseErr) && !strings.Contains(err.Error(), "did you mean") {
			_ = parseErr.Context.PrintUsage(false)
			fmt.Fprintln(os.Stderr)
		}

		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}

	// All factories read organization selection through config's environment
	// layer. Scope the flag to this invocation without writing either config
	// file, and restore the environment when run returns (including on errors).
	if cliInstance.Org != "" {
		previous, existed := os.LookupEnv("BUILDKITE_ORGANIZATION_SLUG")
		if err := os.Setenv("BUILDKITE_ORGANIZATION_SLUG", cliInstance.Org); err != nil {
			return handleError(err)
		}
		defer func() {
			if existed {
				_ = os.Setenv("BUILDKITE_ORGANIZATION_SLUG", previous)
			} else {
				_ = os.Unsetenv("BUILDKITE_ORGANIZATION_SLUG")
			}
		}()
		tracker.SetOrg(cliInstance.Org)
	}

	globals := cli.Globals{
		Yes:     cliInstance.Yes,
		NoInput: cliInstance.NoInput,
		Quiet:   cliInstance.Quiet,
		NoPager: cliInstance.NoPager,
		Debug:   cliInstance.Debug,
	}

	ctx.BindTo(cli.GlobalFlags(globals), (*cli.GlobalFlags)(nil))

	err = ctx.Run(cliInstance)
	tracker.TrackCommand(commandTelemetry(ctx, err))
	if err != nil {
		return handleError(err)
	}
	return 0
}
