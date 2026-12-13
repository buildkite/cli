package build

import (
	"context"
	_ "embed"
	"encoding/base64"
	"fmt"
	"io"
	"net/mail"
	"os"
	"strings"
	"time"

	"github.com/alecthomas/kong"
	"github.com/buildkite/cli/v3/internal/cli"
	bkErrors "github.com/buildkite/cli/v3/internal/errors"
	bkIO "github.com/buildkite/cli/v3/internal/io"
	pipelineResolver "github.com/buildkite/cli/v3/internal/pipeline/resolver"
	"github.com/buildkite/cli/v3/pkg/cmd/factory"
	"github.com/buildkite/cli/v3/pkg/cmd/validation"
	"github.com/buildkite/cli/v3/pkg/output"
	buildkite "github.com/buildkite/go-buildkite/v5"
)

const (
	maxBuildLimit = 5000
	pageSize      = 100
)

type ListCmd struct {
	Pipeline string            `help:"Pipeline slug (uses the selected organization), org/pipeline, or Buildkite pipeline URL." short:"p"`
	Since    string            `help:"Filter builds created since this time (e.g. 1h, 30m)"`
	Until    string            `help:"Filter builds created before this time (e.g. 1h, 30m)"`
	Duration string            `help:"Filter by duration (e.g. >5m, <10m, 20m) - supports >, <, >=, <= operators"`
	State    []string          `help:"Filter by build state"`
	Branch   []string          `help:"Filter by branch name"`
	Creator  string            `help:"Filter by creator (email address or user ID)"`
	Commit   string            `help:"Filter by commit SHA"`
	Message  string            `help:"Filter by message content"`
	MetaData map[string]string `help:"Filter by build meta-data (key=value format, can be specified multiple times)"`
	Limit    int               `help:"Maximum number of builds to return" default:"50"`
	NoLimit  bool              `help:"Fetch all builds (overrides --limit)"`
	Summary  bool              `help:"Return metadata only for fast state checks, polling, scripts, and LLM agents."`
	output.OutputFlags
}

func (c *ListCmd) Help() string {
	return `List builds with optional filtering.

This command supports both server-side filtering (fast) and client-side filtering.
Server-side filters are applied by the Buildkite API, while client-side filters
are applied after fetching results and may require loading more builds.

Client-side filters: --duration, --message
Server-side filters: --pipeline, --since, --until, --state, --branch, --creator, --commit, --meta-data

Builds can be filtered by their duration, message content, and other attributes.
When filtering by duration, you can use operators like >, <, >=, and <= to specify your criteria.
Supported duration units are seconds (s), minutes (m), and hours (h).

Examples:
  # List recent builds (50 by default)
  $ bk build list

  # Check build states without downloading jobs or pipeline details
  $ bk build list --summary

  # Get more builds (automatically paginates)
  $ bk build list --limit 500

  # List builds from the last hour
  $ bk build list --since 1h

  # List failed builds
  $ bk build list --state failed

  # List builds on main branch
  $ bk build list --branch main

  # List builds by alice
  $ bk build list --creator alice@company.com

  # List builds that took longer than 20 minutes
  $ bk build list --duration ">20m"

  # List builds that finished in under 5 minutes
  $ bk build list --duration "<5m"

  # Combine filters: failed builds on main branch in the last 24 hours
  $ bk build list --state failed --branch main --since 24h

  # Find builds containing "deploy" in the message
  $ bk build list --message deploy

  # Filter builds by meta-data
  $ bk build list --meta-data env=production

  # Filter by multiple meta-data keys
  $ bk build list --meta-data env=production --meta-data deploy=true

  # Complex filtering: slow builds (>30m) that failed on feature branches
  $ bk build list --duration ">30m" --state failed --branch feature/`
}

func (c *ListCmd) Run(kongCtx *kong.Context, globals cli.GlobalFlags) error {
	f, err := factory.New(factory.WithDebug(globals.EnableDebug()))
	if err != nil {
		return err
	}

	ctx := context.Background()
	org := f.Config.OrganizationSlug()
	summaryPipeline := ""
	if c.Pipeline != "" {
		p, err := pipelineResolver.ResolveFromFlag(c.Pipeline, f.Config)(ctx)
		if err != nil {
			return err
		}
		org, summaryPipeline = p.Org, p.Name
		if org != f.Config.OrganizationSlug() {
			f, err = factory.New(factory.WithDebug(globals.EnableDebug()), factory.WithOrgOverride(org))
			if err != nil {
				return err
			}
		}
	}

	f.SkipConfirm = globals.SkipConfirmation()
	f.NoInput = f.NoInput || globals.DisableInput()
	f.Quiet = f.Quiet || globals.IsQuiet()
	f.NoPager = f.NoPager || globals.DisablePager()

	if err := validation.ValidateConfigurationForOrg(f.Config, kongCtx.Command(), org); err != nil {
		return err
	}

	if !c.NoLimit {
		if c.Limit > maxBuildLimit {
			return fmt.Errorf("limit cannot exceed %d builds (requested: %d); if you need more, use --no-limit", maxBuildLimit, c.Limit)
		}
	}

	if c.Creator != "" && isValidEmail(c.Creator) {
		originalEmail := c.Creator
		if err = bkIO.SpinWhile(f, "Looking up user", func() error {
			c.Creator, err = resolveCreatorEmailToUserID(ctx, f, org, originalEmail)
			return err
		}); err != nil {
			return fmt.Errorf("failed to resolve creator email: %w", err)
		}
		if c.Creator == "" {
			return fmt.Errorf("failed to resolve creator email: no user found")
		}
	}

	listOpts, err := c.buildListOptions()
	if err != nil {
		return err
	}

	format := output.ResolveFormat(c.Output, f.Config.OutputFormat())

	// The text table only renders top-level build attributes, so skip the
	// heavyweight job and pipeline payloads (important for large builds).
	// Structured formats (json/yaml) keep the full payload for compatibility.
	if format == output.FormatText {
		listOpts.ExcludeJobs = true
		listOpts.ExcludePipeline = true
	}

	if format == output.FormatText {
		writer, cleanup := bkIO.Pager(f.NoPager, f.Config.Pager())
		defer func() { _ = cleanup() }()

		target := org
		if c.Pipeline != "" {
			target = fmt.Sprintf("%s/%s", org, summaryPipeline)
		}

		fmt.Fprintf(writer, "Showing builds for %s\n\n", target)

		builds, err := c.fetchBuilds(ctx, f, org, listOpts, format, writer)
		if err != nil {
			return fmt.Errorf("failed to list builds: %w", err)
		}

		if len(builds) == 0 {
			fmt.Fprintln(writer, "No builds found matching the specified criteria.")
		}

		return nil
	}

	builds, err := c.fetchBuilds(ctx, f, org, listOpts, format, nil)
	if err != nil {
		return fmt.Errorf("failed to list builds: %w", err)
	}

	if len(builds) == 0 {
		return output.Write(os.Stdout, []buildkite.Build{}, format)
	}

	if c.Summary {
		return displayBuildSummaries(builds, org, summaryPipeline, format, os.Stdout)
	}
	return displayBuilds(builds, format, os.Stdout)
}

func (c *ListCmd) buildListOptions() (*buildkite.BuildsListOptions, error) {
	listOpts := &buildkite.BuildsListOptions{
		ListOptions: buildkite.ListOptions{
			PerPage: pageSize,
		},
	}
	if c.Summary {
		listOpts.ExcludeJobs = true
		listOpts.ExcludePipeline = true
	}

	now := time.Now()
	if c.Since != "" {
		d, err := time.ParseDuration(c.Since)
		if err != nil {
			return nil, fmt.Errorf("invalid since duration '%s': %w", c.Since, err)
		}
		listOpts.CreatedFrom = now.Add(-d)
	}

	if c.Until != "" {
		d, err := time.ParseDuration(c.Until)
		if err != nil {
			return nil, fmt.Errorf("invalid until duration '%s': %w", c.Until, err)
		}
		listOpts.CreatedTo = now.Add(-d)
	}

	if len(c.State) > 0 {
		listOpts.State = make([]string, len(c.State))
		for i, state := range c.State {
			listOpts.State[i] = strings.ToLower(state)
		}
	}

	listOpts.Branch = c.Branch
	listOpts.Creator = c.Creator
	listOpts.Commit = c.Commit

	if len(c.MetaData) > 0 {
		listOpts.MetaData = buildkite.MetaDataFilters{
			MetaData: c.MetaData,
		}
	}

	return listOpts, nil
}

func (c *ListCmd) fetchBuilds(ctx context.Context, f *factory.Factory, org string, listOpts *buildkite.BuildsListOptions, format output.Format, writer io.Writer) ([]buildkite.Build, error) {
	var allBuilds []buildkite.Build

	// filtered builds added since last confirm (used when --no-limit)
	filteredSinceConfirm := 0

	// raw (unfiltered) build counters so progress messaging makes sense when client-side filters are active
	rawTotalFetched := 0
	rawSinceConfirm := 0
	previousPageFirstBuildNumber := 0

	printedAny := false

	for page := 1; ; page++ {
		if !c.NoLimit && len(allBuilds) >= c.Limit {
			break
		}

		listOpts.Page = page

		var builds []buildkite.Build
		var err error

		spinnerMsg := "Loading builds ("
		if c.Pipeline != "" {
			spinnerMsg += fmt.Sprintf("pipeline %s, ", c.Pipeline)
		}
		filtersActive := c.Duration != "" || c.Message != ""

		// Show matching (filtered) counts and raw counts independently
		if !c.NoLimit && c.Limit > 0 {
			spinnerMsg += fmt.Sprintf("%d/%d matching, %d raw fetched", len(allBuilds), c.Limit, rawTotalFetched)
		} else {
			spinnerMsg += fmt.Sprintf("%d matching, %d raw fetched", len(allBuilds), rawTotalFetched)
		}
		spinnerMsg += ")"

		if format == output.FormatText && rawSinceConfirm >= maxBuildLimit {
			prompt := fmt.Sprintf("Fetched %d more builds (%d total). Continue?", rawSinceConfirm, rawTotalFetched)
			if filtersActive {
				prompt = fmt.Sprintf(
					"Fetched %d raw builds (%d matching, %d matching total). Continue?",
					rawSinceConfirm, filteredSinceConfirm, len(allBuilds),
				)
			}

			if err := bkIO.Confirm(f, prompt); err != nil {
				// Declining to fetch more builds is not an error: show what we have.
				if bkErrors.IsUserAborted(err) {
					return allBuilds, nil
				}
				return nil, err
			}

			filteredSinceConfirm = 0
			rawSinceConfirm = 0
		}

		if err = bkIO.SpinWhile(f, spinnerMsg, func() error {
			if c.Pipeline != "" {
				builds, err = c.getBuildsByPipeline(ctx, f, listOpts)
			} else {
				builds, _, err = f.RestAPIClient.Builds.ListByOrg(ctx, org, listOpts)
			}
			return err
		}); err != nil {
			return nil, err
		}

		if len(builds) == 0 {
			break
		}

		// Track raw builds fetched before applying client-side filters
		rawCountThisPage := len(builds)
		rawTotalFetched += rawCountThisPage
		rawSinceConfirm += rawCountThisPage

		// Detect duplicate first build number between pages to prevent infinite loop
		if page > 1 && len(builds) > 0 {
			currentPageFirstBuildNumber := builds[0].Number
			if currentPageFirstBuildNumber == previousPageFirstBuildNumber {
				return nil, fmt.Errorf("API returned duplicate results, stopping to prevent infinite loop")
			}
		}

		if len(builds) > 0 {
			previousPageFirstBuildNumber = builds[0].Number
		}

		builds, err = c.applyClientSideFilters(builds)
		if err != nil {
			return nil, fmt.Errorf("failed to apply filters: %w", err)
		}

		// Decide which builds will actually be added (respect limit)
		var buildsToAdd []buildkite.Build
		addedThisPage := 0
		if !c.NoLimit {
			remaining := c.Limit - len(allBuilds)
			if remaining <= 0 {
				break
			}
			if len(builds) > remaining {
				buildsToAdd = builds[:remaining]
				addedThisPage = remaining
			} else {
				buildsToAdd = builds
				addedThisPage = len(builds)
			}
		} else {
			buildsToAdd = builds
			addedThisPage = len(builds)
		}

		// Stream only the builds we are about to add; header only once we actually print something
		if format == output.FormatText && len(buildsToAdd) > 0 && writer != nil {
			if c.Summary {
				_ = displayBuildSummaries(buildsToAdd, "", "", format, writer)
			} else {
				_ = displayBuilds(buildsToAdd, format, writer)
			}
			if !printedAny {
				fmt.Fprintln(writer)
			}
			printedAny = true
		}

		allBuilds = append(allBuilds, buildsToAdd...)
		filteredSinceConfirm += addedThisPage

		if rawCountThisPage < listOpts.PerPage {
			break
		}
	}

	return allBuilds, nil
}

func (c *ListCmd) getBuildsByPipeline(ctx context.Context, f *factory.Factory, listOpts *buildkite.BuildsListOptions) ([]buildkite.Build, error) {
	pipelineRes := pipelineResolver.NewAggregateResolver(
		pipelineResolver.ResolveFromFlag(c.Pipeline, f.Config),
		pipelineResolver.ResolveFromConfig(f.Config, pipelineResolver.PickOneWithFactory(f)),
	)

	pipeline, err := pipelineRes.Resolve(ctx)
	if err != nil {
		return nil, err
	}

	builds, _, err := f.RestAPIClient.Builds.ListByPipeline(ctx, pipeline.Org, pipeline.Name, listOpts)
	return builds, err
}

func (c *ListCmd) applyClientSideFilters(builds []buildkite.Build) ([]buildkite.Build, error) {
	if c.Duration == "" && c.Message == "" {
		return builds, nil
	}

	var durationOp string
	var durationThreshold time.Duration

	if c.Duration != "" {
		durationOp = ">="
		durationStr := c.Duration

		switch {
		case strings.HasPrefix(c.Duration, "<"):
			durationOp = "<"
			durationStr = c.Duration[1:]
		case strings.HasPrefix(c.Duration, ">"):
			durationOp = ">"
			durationStr = c.Duration[1:]
		}

		d, err := time.ParseDuration(durationStr)
		if err != nil {
			return nil, fmt.Errorf("invalid duration format: %w", err)
		}
		durationThreshold = d
	}

	var messageFilter string
	if c.Message != "" {
		messageFilter = strings.ToLower(c.Message)
	}

	var result []buildkite.Build
	for _, build := range builds {
		if c.Duration != "" {
			if build.StartedAt == nil {
				continue
			}

			var elapsed time.Duration
			if build.FinishedAt != nil {
				elapsed = build.FinishedAt.Sub(build.StartedAt.Time)
			} else {
				elapsed = time.Since(build.StartedAt.Time)
			}

			switch durationOp {
			case "<":
				if elapsed >= durationThreshold {
					continue
				}
			case ">":
				if elapsed <= durationThreshold {
					continue
				}
			default:
				if elapsed < durationThreshold {
					continue
				}
			}
		}

		if messageFilter != "" {
			if !strings.Contains(strings.ToLower(build.Message), messageFilter) {
				continue
			}
		}

		result = append(result, build)
	}

	return result, nil
}

func isValidEmail(s string) bool {
	_, err := mail.ParseAddress(s)
	return err == nil
}

//go:embed graphql/find_user_by_email.graphql
var findUserByEmailQuery string

func resolveCreatorEmailToUserID(ctx context.Context, f *factory.Factory, org, email string) (string, error) {
	var resp struct {
		Organization *struct {
			Members *struct {
				Edges []struct {
					Node *struct {
						User struct {
							ID string `json:"id"`
						} `json:"user"`
					} `json:"node"`
				} `json:"edges"`
			} `json:"members"`
		} `json:"organization"`
	}
	variables := map[string]any{"organization": org, "email": email}
	if err := f.GraphQLClient.Do(ctx, findUserByEmailQuery, variables, &resp); err != nil {
		return "", fmt.Errorf("failed to query user by email: %w", err)
	}

	if resp.Organization == nil || resp.Organization.Members == nil || len(resp.Organization.Members.Edges) == 0 {
		return "", fmt.Errorf("no user found with email: %s", email)
	}

	member := resp.Organization.Members.Edges[0].Node
	if member == nil {
		return "", fmt.Errorf("invalid user data for email: %s", email)
	}

	// Decode GraphQL ID and extract UUID
	decoded, err := base64.StdEncoding.DecodeString(member.User.ID)
	if err != nil {
		return "", fmt.Errorf("failed to decode user ID: %w", err)
	}

	if userUUID, found := strings.CutPrefix(string(decoded), "User---"); found {
		return userUUID, nil
	}

	return "", fmt.Errorf("unexpected user ID format")
}

func displayBuilds(builds []buildkite.Build, format output.Format, writer io.Writer) error {
	if format != output.FormatText {
		return output.Write(writer, builds, format)
	}

	const timeFormat = "2006-01-02T15:04:05Z"

	var rows [][]string

	for _, build := range builds {
		message := truncateBuildMessage(build.Message)

		startedAt := "-"
		if build.StartedAt != nil {
			startedAt = build.StartedAt.Format(timeFormat)
		}

		finishedAt := "-"
		duration := "-"
		if build.FinishedAt != nil {
			finishedAt = build.FinishedAt.Format(timeFormat)
			if build.StartedAt != nil {
				dur := build.FinishedAt.Sub(build.StartedAt.Time)
				duration = formatDuration(dur)
			}
		} else if build.StartedAt != nil {
			dur := time.Since(build.StartedAt.Time)
			duration = formatDuration(dur) + " (running)"
		}

		rows = append(rows, []string{
			fmt.Sprintf("%d", build.Number),
			build.State,
			message,
			startedAt,
			finishedAt,
			duration,
			build.WebURL,
		})
	}

	headers := []string{"Number", "State", "Message", "Started (UTC)", "Finished (UTC)", "Duration", "URL"}
	table := output.Table(headers, rows, map[string]string{
		"number":         "bold",
		"state":          "bold",
		"message":        "italic",
		"started (utc)":  "dim",
		"finished (utc)": "dim",
		"duration":       "bold",
		"url":            "dim",
	})
	fmt.Fprint(writer, table)
	return nil
}

func displaySummaryTable(builds []buildkite.Build, writer io.Writer) error {
	var rows [][]string
	for _, build := range builds {
		rows = append(rows, []string{
			fmt.Sprintf("%d", build.Number),
			build.State,
			truncateBuildMessage(singleLineBuildMessage(build.Message)),
			build.Branch,
			build.Commit,
			build.WebURL,
		})
	}

	table := output.Table(
		[]string{"Number", "State", "Message", "Branch", "Commit", "URL"},
		rows,
		map[string]string{"number": "bold", "state": "bold", "message": "italic", "url": "dim"},
	)
	_, err := fmt.Fprint(writer, table)
	return err
}

func truncateBuildMessage(message string) string {
	const (
		maxMessageLength = 22
		truncatedLength  = 19
	)
	if len(message) > maxMessageLength {
		return message[:truncatedLength] + "..."
	}
	return message
}

func formatDuration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%.0fs", d.Seconds())
	}
	if d < time.Hour {
		minutes := d / time.Minute
		seconds := (d % time.Minute) / time.Second
		return fmt.Sprintf("%dm%ds", minutes, seconds)
	}
	hours := d / time.Hour
	minutes := (d % time.Hour) / time.Minute
	return fmt.Sprintf("%dh%dm", hours, minutes)
}
