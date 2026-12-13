package pipeline

import (
	"context"
	_ "embed"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/alecthomas/kong"
	"github.com/buildkite/cli/v3/internal/cli"
	"github.com/buildkite/cli/v3/internal/config"
	bkIO "github.com/buildkite/cli/v3/internal/io"
	"github.com/buildkite/cli/v3/internal/pipeline/setup"
	"github.com/buildkite/cli/v3/pkg/cmd/factory"
	"github.com/buildkite/cli/v3/pkg/cmd/validation"
	"github.com/buildkite/cli/v3/pkg/output"
	buildkite "github.com/buildkite/go-buildkite/v5"
)

type CreateCmd struct {
	Name             string            `arg:"" help:"Name of the pipeline (defaults to Git origin or directory name)" optional:""`
	Org              string            `kong:"-"` // Supplied by the global --org flag.
	Description      string            `help:"Description of the pipeline" short:"d"`
	Repository       string            `help:"Repository URL" short:"r"`
	Template         string            `help:"Create a local starter: go, node, pipenv, ruby or empty (never overwrites existing files)" enum:",go,node,pipenv,ruby,empty" default:""`
	ClusterUUID      string            `help:"Cluster UUID to assign the pipeline to" name:"cluster-uuid"`
	ClusterName      string            `help:"Cluster name to assign the pipeline to (resolved to UUID)" name:"cluster-name"`
	ClusterShorthand string            `short:"c" hidden:"" name:"c" help:""`
	CreateWebhook    bool              `help:"Create an SCM webhook for the pipeline (GitHub and GitHub Enterprise only)" short:"W"`
	DryRun           bool              `help:"Simulate pipeline creation without actually creating it"`
	Teams            map[string]string `name:"team" help:"Team assignment as SLUG=ACCESS_LEVEL or UUID=ACCESS_LEVEL (repeatable); access: read_only, build_and_read, manage_build_and_read"`
	output.OutputFlags
}

func (c *CreateCmd) orgSlug(conf *config.Config) string {
	if c.Org != "" {
		return c.Org
	}
	return conf.OrganizationSlug()
}

func (c *CreateCmd) Validate() error {
	if c.ClusterShorthand != "" {
		return fmt.Errorf("-c is no longer supported for cluster; use --cluster-uuid or --cluster-name instead")
	}
	if c.ClusterUUID != "" && c.ClusterName != "" {
		return fmt.Errorf("only one of --cluster-uuid or --cluster-name can be specified")
	}
	return validateTeams(c.Teams)
}

func (c *CreateCmd) Help() string {
	return `Creates a new pipeline in the current org and outputs the URL to the pipeline.

The repository URL and default name are inferred from Git origin. Without a name,
interactive use offers a project-aware local starter if no pipeline file exists.
Named invocations and --no-input never add prompts or local files unless --template
is supplied. Local files must be reviewed, committed and pushed before building.

Guided creation defaults to concise text on stdout, with file status and starter
prompts on stderr. Explicit format flags and configured preferences take priority;
named and scripted invocations retain their output defaults.

You can specify a --dry-run flag to see the pipeline that would be created without
actually creating it or writing local files. This outputs a JSON representation
of the pipeline to be created by default.

Use --cluster-uuid to assign a pipeline to a cluster by UUID, or --cluster-name to
assign by name (the name will be resolved to the corresponding UUID).

Use --team SLUG=ACCESS_LEVEL or --team UUID=ACCESS_LEVEL for each team
assignment. Slugs must match exactly in the destination organization and
require read_teams API access to resolve; UUIDs are passed through without a
lookup. Access levels are read_only, build_and_read, and manage_build_and_read.
Without --team, no team assignments are sent or inferred. Non-admin users in
organizations with Teams enabled must assign a team when creating a pipeline.

Examples:
  # Create a new pipeline
  $ bk pipeline create "My Pipeline" --description "My pipeline description" --repository "git@github.com:org/repo.git"

  # Create a new pipeline and view the created pipeline in JSON format
  $ bk pipeline create "My Pipeline" --description "My pipeline description" --repository "git@github.com:org/repo.git" --output json

  # Create a pipeline with team access (by slug)
  $ bk pipeline create "My Pipeline" -r "git@github.com:org/repo.git" --team platform-engineering=build_and_read

  # Create a pipeline with team access (by UUID, skips the slug lookup)
  $ bk pipeline create "My Pipeline" -r "git@github.com:org/repo.git" --team 14e9501c-69fe-4cda-ae07-daea9ca3afd3=build_and_read

  # Create a pipeline with a cluster (by UUID)
  $ bk pipeline create "My Pipeline" -d "Description" -r "git@github.com:org/repo.git" --cluster-uuid "cluster-uuid-123"

  # Create a pipeline with a cluster (by name)
  $ bk pipeline create "My Pipeline" -d "Description" -r "git@github.com:org/repo.git" --cluster-name "my-cluster"

  # Create a pipeline and set up a GitHub webhook
  $ bk pipeline create "My Pipeline" -d "Description" -r "git@github.com:org/repo.git" --create-webhook

  # Simulate creating a pipeline and view the output in yaml format
  $ bk pipeline create "My Pipeline" -d "Description" -r "git@github.com:org/repo.git" --dry-run --output yaml
`
}

func (c *CreateCmd) Run(kongCtx *kong.Context, globals cli.GlobalFlags) error {
	f, err := factory.New(factory.WithDebug(globals.EnableDebug()), factory.WithOrgOverride(c.Org))
	if err != nil {
		return err
	}

	f.SkipConfirm = globals.SkipConfirmation()
	f.NoInput = f.NoInput || globals.DisableInput()
	f.Quiet = f.Quiet || globals.IsQuiet()

	if err := validation.ValidateConfigurationForOrg(f.Config, kongCtx.Command(), c.Org); err != nil {
		return err
	}

	guided := c.Name == "" && c.Repository == "" && !f.NoInput && !f.Quiet && !bkIO.HasDataAvailable(os.Stdin)
	root, err := c.resolveInputs(f)
	if err != nil {
		return err
	}
	if c.DryRun {
		return c.runPipelineCreateDryRun(kongCtx, f)
	}
	if guided || c.Template != "" {
		if err := setup.Ensure(root, c.Template, guided, kongCtx.Stderr); err != nil {
			return err
		}
	}
	return c.runPipelineCreate(kongCtx, f, guided)
}

func (c *CreateCmd) resolveInputs(f *factory.Factory) (string, error) {
	if c.Name != "" && c.Repository != "" && (c.DryRun || c.Template == "") {
		return "", nil
	}
	if f.GitError != nil {
		return "", f.GitError
	}
	root, err := setup.Root(f.GitRepository)
	if err != nil {
		return "", err
	}
	if c.Name == "" {
		origin := strings.TrimRight(getRepositoryURL(f, ""), "/")
		if u, err := url.Parse(origin); err == nil && u.Scheme != "" && u.Host != "" {
			origin = u.Path
		} else if _, repoPath, ok := strings.Cut(origin, ":"); ok {
			origin = repoPath
		}
		c.Name = strings.TrimSuffix(path.Base(origin), ".git")
		if origin == "" || c.Name == "" || c.Name == "." || c.Name == "/" {
			c.Name = filepath.Base(root)
		}
	}
	c.Repository = getRepositoryURL(f, c.Repository)
	return root, nil
}

func (c *CreateCmd) runPipelineCreateDryRun(kongCtx *kong.Context, f *factory.Factory) error {
	ctx := context.Background()
	format := output.ResolveFormat(c.Output, f.Config.OutputFormat())

	pipeline, err := c.createPipelineDryRun(ctx, f)
	if err != nil {
		return err
	}
	// for dry-run, if text format is requested, always default to json
	if format == output.FormatText {
		format = output.FormatJSON
	}
	return output.Write(kongCtx.Stdout, pipeline, format)
}

func (c *CreateCmd) runPipelineCreate(kongCtx *kong.Context, f *factory.Factory, guided bool) error {
	ctx := context.Background()
	preference := f.Config.ConfiguredOutputFormat()
	format := output.ResolveFormat(c.Output, preference)
	if guided && c.Output == "" && preference == "" {
		format = output.FormatText
	}

	pipeline, err := c.createPipeline(ctx, f)
	if err != nil {
		return err
	}

	if c.CreateWebhook {
		repoURL := getRepositoryURL(f, c.Repository)
		if repoURL == "" {
			fmt.Fprintln(kongCtx.Stderr, "Warning: could not determine repository URL, skipping webhook creation")
		} else if !isGitHubURL(repoURL) {
			fmt.Fprintln(kongCtx.Stderr, "Warning: webhook creation is only supported for GitHub repositories, skipping")
		} else {
			if err := createWebhook(ctx, f, pipeline.GraphQLID); err != nil {
				return fmt.Errorf("pipeline created but webhook creation failed: %w", err)
			}
		}
	}

	text := pipeline.WebURL
	if guided {
		text = "Pipeline created: " + text
	}
	return output.WriteTextOrStructured(kongCtx.Stdout, format, pipeline, text)
}

func (c *CreateCmd) createPipeline(ctx context.Context, f *factory.Factory) (*buildkite.Pipeline, error) {
	clusterID, err := c.resolveClusterUUID(ctx, f)
	if err != nil {
		return nil, err
	}
	teams, err := resolveTeamAssignments(ctx, f.RestAPIClient, c.orgSlug(f.Config), c.Teams)
	if err != nil {
		return nil, err
	}

	repoURL := getRepositoryURL(f, c.Repository)

	var pipeline buildkite.Pipeline
	var resp *buildkite.Response

	if err = bkIO.SpinWhile(f, fmt.Sprintf("Creating pipeline %s", c.Name), func() error {
		createPipeline := buildkite.CreatePipeline{
			Name:          c.Name,
			Repository:    repoURL,
			Description:   c.Description,
			ClusterID:     clusterID,
			Teams:         teams,
			Configuration: "steps:\n  - label: \":pipeline:\"\n    command: buildkite-agent pipeline upload",
		}

		pipeline, resp, err = f.RestAPIClient.Pipelines.Create(ctx, c.orgSlug(f.Config), createPipeline)
		return err
	}); err != nil {
		// Check if this is a 422 error (validation failed)
		if resp != nil && resp.StatusCode == http.StatusUnprocessableEntity {
			// Try to find an existing pipeline with the same name
			if existingPipeline := c.findPipelineByName(ctx, f); existingPipeline != nil {
				return nil, fmt.Errorf("a pipeline with the name '%s' already exists: %s", c.Name, existingPipeline.WebURL)
			}
		}
		return nil, err
	}

	return &pipeline, nil
}

func (c *CreateCmd) findPipelineByName(ctx context.Context, f *factory.Factory) *buildkite.Pipeline {
	opts := buildkite.PipelineListOptions{
		ListOptions: buildkite.ListOptions{
			PerPage: 100,
		},
	}

	pipelines, _, err := f.RestAPIClient.Pipelines.List(ctx, c.orgSlug(f.Config), &opts)
	if err != nil {
		return nil
	}

	for _, p := range pipelines {
		if p.Name == c.Name {
			return &p
		}
	}

	return nil
}

type PipelineDryRun struct {
	ID                              string               `json:"id"`
	GraphQLID                       string               `json:"graphql_id"`
	URL                             string               `json:"url"`
	WebURL                          string               `json:"web_url"`
	Name                            string               `json:"name"`
	Description                     string               `json:"description"`
	Slug                            string               `json:"slug"`
	Repository                      string               `json:"repository"`
	ClusterID                       string               `json:"cluster_id"`
	ClusterURL                      string               `json:"cluster_url"`
	BranchConfiguration             string               `json:"branch_configuration"`
	DefaultBranch                   string               `json:"default_branch"`
	SkipQueuedBranchBuilds          bool                 `json:"skip_queued_branch_builds"`
	SkipQueuedBranchBuildsFilter    string               `json:"skip_queued_branch_builds_filter"`
	CancelRunningBranchBuilds       bool                 `json:"cancel_running_branch_builds"`
	CancelRunningBranchBuildsFilter string               `json:"cancel_running_branch_builds_filter"`
	BuildsURL                       string               `json:"builds_url"`
	BadgeURL                        string               `json:"badge_url"`
	CreatedAt                       *buildkite.Timestamp `json:"created_at"`
	Env                             map[string]any       `json:"env"`
	ScheduledBuildsCount            int                  `json:"scheduled_builds_count"`
	RunningBuildsCount              int                  `json:"running_builds_count"`
	ScheduledJobsCount              int                  `json:"scheduled_jobs_count"`
	RunningJobsCount                int                  `json:"running_jobs_count"`
	WaitingJobsCount                int                  `json:"waiting_jobs_count"`
	Visibility                      string               `json:"visibility"`
	Tags                            []string             `json:"tags"`
	Configuration                   string               `json:"configuration"`
	Steps                           []buildkite.Step     `json:"steps"`
	Provider                        buildkite.Provider   `json:"provider"`
	PipelineTemplateUUID            string               `json:"pipeline_template_uuid"`
	AllowRebuilds                   bool                 `json:"allow_rebuilds"`
	Emoji                           *string              `json:"emoji"`
	Color                           *string              `json:"color"`
	CreatedBy                       *buildkite.User      `json:"created_by"`
	Teams                           map[string]string    `json:"teams,omitempty"`
}

func initialisePipelineDryRun() PipelineDryRun {
	return PipelineDryRun{
		Env:   nil,
		Tags:  nil,
		Steps: []buildkite.Step{},
		Provider: buildkite.Provider{
			Settings: &buildkite.GitHubSettings{},
		},
		AllowRebuilds: true,
	}
}

func (c *CreateCmd) createPipelineDryRun(ctx context.Context, f *factory.Factory) (*PipelineDryRun, error) {
	pipelineSlug := generateSlug(c.Name)

	pipelineSlug, err := getAvailablePipelineSlug(ctx, f, c.orgSlug(f.Config), pipelineSlug, c.Name)
	if err != nil {
		return nil, err
	}

	orgSlug := c.orgSlug(f.Config)
	teams, err := resolveTeamAssignments(ctx, f.RestAPIClient, orgSlug, c.Teams)
	if err != nil {
		return nil, err
	}
	pipeline := initialisePipelineDryRun()

	pipeline.ID = "00000000-0000-0000-0000-000000000000"
	pipeline.GraphQLID = "UGlwZWxpbmUtLS0wMDAwMDAwMC0wMDAwLTAwMDAtMDAwMC0wMDAwMDAwMDAwMDA="
	pipeline.URL = fmt.Sprintf("https://api.buildkite.com/v2/organizations/%s/pipelines/%s", orgSlug, pipelineSlug)
	pipeline.WebURL = fmt.Sprintf("https://buildkite.com/%s/%s", orgSlug, pipelineSlug)
	pipeline.Name = c.Name
	pipeline.Description = c.Description
	pipeline.Teams = teams
	pipeline.Slug = pipelineSlug
	pipeline.Repository = c.Repository
	clusterUUID, err := c.resolveClusterUUID(ctx, f)
	if err != nil {
		return nil, err
	}
	pipeline.ClusterID = clusterUUID
	pipeline.ClusterURL = getClusterUrl(orgSlug, clusterUUID)
	pipeline.DefaultBranch = "main"
	pipeline.BuildsURL = fmt.Sprintf("https://api.buildkite.com/v2/organizations/%s/pipelines/%s/builds", orgSlug, pipelineSlug)
	pipeline.BadgeURL = fmt.Sprintf("https://badge.buildkite.com/%s.svg", "00000000000000000000000000000000000000000000000000")
	pipeline.CreatedAt = buildkite.NewTimestamp(time.Now())
	pipeline.Visibility = "private"
	pipeline.Configuration = "steps:\n  - label: \":pipeline:\"\n    command: buildkite-agent pipeline upload"
	pipeline.Steps = []buildkite.Step{
		{
			Type:    ":pipeline:",
			Name:    ":pipeline:",
			Command: "buildkite-agent pipeline upload",
		},
	}
	pipeline.Provider = buildkite.Provider{
		ID:         "github",
		WebhookURL: "https://webhook.buildkite.com/deliver/00000000000000000000000000000000000000000000000000",
		Settings: &buildkite.GitHubSettings{
			TriggerMode:         "code",
			BuildPullRequests:   true,
			BuildBranches:       true,
			PublishCommitStatus: true,
			Repository:          extractRepoPath(c.Repository),
		},
	}

	pipeline.CreatedBy = getCreatedByDetails(ctx, f)

	return &pipeline, nil
}

func generateSlug(name string) string {
	name = strings.TrimSpace(name)

	var slug strings.Builder
	lastWasSeparator := false

	for _, c := range strings.ToLower(name) {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			slug.WriteRune(c)
			lastWasSeparator = false
		} else if c == ' ' || c == '-' || c == '_' {
			if !lastWasSeparator && slug.Len() > 0 {
				slug.WriteRune('-')
				lastWasSeparator = true
			}
		}
	}

	result := slug.String()
	return strings.TrimRight(result, "-")
}

func extractRepoPath(repoURL string) string {
	if strings.HasPrefix(repoURL, "git@github.com:") {
		path := strings.TrimPrefix(repoURL, "git@github.com:")
		return strings.TrimSuffix(path, ".git")
	}

	if strings.HasPrefix(repoURL, "https://github.com/") {
		path := strings.TrimPrefix(repoURL, "https://github.com/")
		return strings.TrimSuffix(path, ".git")
	}

	return repoURL
}

func getAvailablePipelineSlug(ctx context.Context, f *factory.Factory, org, pipelineSlug, pipelineName string) (string, error) {
	pipeline, resp, err := f.RestAPIClient.Pipelines.Get(ctx, org, pipelineSlug)
	if err != nil {
		if resp != nil && resp.StatusCode == 404 {
			return pipelineSlug, nil
		}
		return "", fmt.Errorf("failed to validate pipeline name")
	}

	if pipeline.Name == pipelineName {
		return "", fmt.Errorf("a pipeline with the name '%s' already exists", pipelineName)
	}

	counter := 1
	for {
		newSlug := fmt.Sprintf("%s-%d", pipelineSlug, counter)
		pipeline, resp, err := f.RestAPIClient.Pipelines.Get(ctx, org, newSlug)
		if err != nil {
			if resp != nil && resp.StatusCode == 404 {
				return newSlug, nil
			}
			return "", fmt.Errorf("failed to validate pipeline name")
		}

		if pipeline.Name == pipelineName {
			return "", fmt.Errorf("a pipeline with the name '%s' already exists", pipelineName)
		}

		counter++
		if counter > 1000 {
			return "", fmt.Errorf("unable to find available slug after 1000 attempts")
		}
	}
}

func getClusterUrl(orgSlug, clusterID string) string {
	if clusterID == "" {
		return ""
	}
	return fmt.Sprintf("https://api.buildkite.com/v2/organizations/%s/clusters/%s", orgSlug, clusterID)
}

func getClusters(ctx context.Context, f *factory.Factory, org string) (map[string]string, error) {
	clusterMap := make(map[string]string)
	page := 1
	per_page := 30

	for more_clusters := true; more_clusters; {
		opts := buildkite.ClustersListOptions{
			ListOptions: buildkite.ListOptions{
				Page:    page,
				PerPage: per_page,
			},
		}
		clusters, resp, err := f.RestAPIClient.Clusters.List(ctx, org, &opts)
		if err != nil {
			return map[string]string{}, err
		}

		if len(clusters) < 1 {
			return map[string]string{}, nil
		}

		for _, c := range clusters {
			clusterMap[c.Name] = c.ID
		}

		if resp.NextPage == 0 {
			more_clusters = false
		} else {
			page = resp.NextPage
		}
	}
	return clusterMap, nil
}

func listClusterNames(ctx context.Context, f *factory.Factory, org string) ([]string, error) {
	clusterMap, err := getClusters(ctx, f, org)
	if err != nil {
		return nil, err
	}

	clusterNames := make([]string, 0, len(clusterMap))
	for name := range clusterMap {
		clusterNames = append(clusterNames, name)
	}
	sort.Strings(clusterNames)

	return clusterNames, nil
}

func (c *CreateCmd) resolveClusterUUID(ctx context.Context, f *factory.Factory) (string, error) {
	if c.ClusterUUID != "" {
		return c.ClusterUUID, nil
	}
	if c.ClusterName == "" {
		return "", nil
	}

	return resolveClusterName(ctx, f, c.orgSlug(f.Config), c.ClusterName)
}

func resolveClusterName(ctx context.Context, f *factory.Factory, org, clusterName string) (string, error) {
	clusterMap, err := getClusters(ctx, f, org)
	if err != nil {
		return "", fmt.Errorf("failed to fetch clusters: %w", err)
	}

	if clusterID, exists := clusterMap[clusterName]; exists {
		return clusterID, nil
	}

	clusterNames, _ := listClusterNames(ctx, f, org)
	if len(clusterNames) > 0 {
		return "", fmt.Errorf("cluster '%s' not found. Available clusters: %s", clusterName, strings.Join(clusterNames, ", "))
	}

	return "", fmt.Errorf("cluster '%s' not found", clusterName)
}

func getCreatedByDetails(ctx context.Context, f *factory.Factory) *buildkite.User {
	user, _, err := f.RestAPIClient.User.CurrentUser(ctx)
	if err != nil {
		return nil
	}
	return &user
}

// isGitHubURL checks if a repository URL points to a GitHub-hosted repository.
func isGitHubURL(repoURL string) bool {
	return strings.HasPrefix(repoURL, "git@github.com:") ||
		strings.Contains(repoURL, "://github.com/") ||
		strings.HasPrefix(repoURL, "git@github.") ||
		strings.Contains(repoURL, "://github.")
}

// getRepositoryURL determines the repository URL from the flag or the git remote.
func getRepositoryURL(f *factory.Factory, repoFlag string) string {
	if repoFlag != "" {
		return repoFlag
	}

	if f == nil || f.GitRepository == nil {
		return ""
	}

	c, err := f.GitRepository.Config()
	if err != nil {
		return ""
	}

	origin, ok := c.Remotes["origin"]
	if !ok || len(origin.URLs) == 0 {
		return ""
	}

	return origin.URLs[0]
}

//go:embed graphql/create_webhook.graphql
var createWebhookMutation string

func createWebhook(ctx context.Context, f *factory.Factory, pipelineGraphQLID string) error {
	return bkIO.SpinWhile(f, "Creating webhook", func() error {
		return f.GraphQLClient.Do(ctx, createWebhookMutation, map[string]any{"id": pipelineGraphQLID}, nil)
	})
}
