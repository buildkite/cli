package preflight

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"strconv"
	"strings"

	buildstate "github.com/buildkite/cli/v3/internal/build/state"
	buildkite "github.com/buildkite/go-buildkite/v5"
)

// BranchBuild represents a preflight branch and its associated build status.
type BranchBuild struct {
	Branch string
	Ref    string
	Build  *buildkite.Build
}

// IsCompleted returns true if the associated build has reached a terminal state
// (passed, failed, canceled, etc.), or if no build was found for the branch.
// A build blocked on a block or input step is not completed: it can resume and
// still needs the branch.
func (bb BranchBuild) IsCompleted() bool {
	if bb.Build == nil {
		return true
	}
	return !bb.Build.Blocked && buildstate.IsTerminal(buildstate.State(bb.Build.State))
}

// ListRemotePreflightBranches returns all remote branches matching bk/preflight/*.
func ListRemotePreflightBranches(dir string, debug bool) ([]BranchBuild, error) {
	return lsRemotePreflightBranches(dir, "refs/heads/bk/preflight/*", debug)
}

// LookupRemotePreflightBranch returns the remote bk/preflight/<uuid> branch if it
// exists, or nil if no such branch is present on the remote.
func LookupRemotePreflightBranch(dir, uuid string, debug bool) (*BranchBuild, error) {
	branches, err := lsRemotePreflightBranches(dir, "refs/heads/bk/preflight/"+uuid, debug)
	if err != nil {
		return nil, err
	}
	if len(branches) == 0 {
		return nil, nil
	}
	return &branches[0], nil
}

// lsRemotePreflightBranches runs ls-remote against origin with the given ref
// pattern and parses the results into BranchBuild entries.
func lsRemotePreflightBranches(dir, pattern string, debug bool) ([]BranchBuild, error) {
	out, err := gitOutput(dir, nil, debug, "ls-remote", "origin", pattern)
	if err != nil {
		return nil, fmt.Errorf("listing remote preflight branches: %w", err)
	}

	if out == "" {
		return nil, nil
	}

	var results []BranchBuild
	for line := range strings.SplitSeq(out, "\n") {
		if line == "" {
			continue
		}

		parts := strings.Fields(line)
		if len(parts) < 2 {
			continue
		}

		ref := parts[1]
		branch := strings.TrimPrefix(ref, "refs/heads/")
		results = append(results, BranchBuild{Branch: branch, Ref: ref})
	}

	return results, nil
}

// maxResolveBuildPages is the maximum number of API pages to fetch when
// resolving builds. This prevents runaway pagination when orphaned branches
// have no matching builds.
const (
	maxResolveBuildPages       = 10
	resolveBuildsPerPage       = 100
	maxResolveBuildQueryLength = 6000
)

// ResolveBuilds looks up the most recent build in the pipeline for each
// preflight branch and populates the Build field. Other pipelines that build
// the same repository can also build a preflight branch, so a build of the
// branch that has not finished anywhere in the organization replaces the
// pipeline's build. Branches with no build in the pipeline and no unfinished
// build in the organization retain a nil Build.
func ResolveBuilds(ctx context.Context, client *buildkite.Client, org, pipeline string, branches []BranchBuild) error {
	if len(branches) == 0 {
		return nil
	}

	names := make([]string, 0, len(branches))
	for i := range branches {
		names = append(names, branches[i].Branch)
	}

	resolved, err := latestBuilds(names, func(opts *buildkite.BuildsListOptions) ([]buildkite.Build, *buildkite.Response, error) {
		return client.Builds.ListByPipeline(ctx, org, pipeline, opts)
	})
	if err != nil {
		return err
	}

	unfinished, err := latestBuilds(names, func(opts *buildkite.BuildsListOptions) ([]buildkite.Build, *buildkite.Response, error) {
		opts.State = []string{
			string(buildstate.Scheduled),
			string(buildstate.Running),
			string(buildstate.Blocked),
			string(buildstate.Canceling),
			string(buildstate.Failing),
		}
		return client.Builds.ListByOrg(ctx, org, opts)
	})
	if err != nil {
		return err
	}
	maps.Copy(resolved, unfinished)

	for i := range branches {
		branches[i].Build = resolved[branches[i].Branch]
	}

	return nil
}

// latestBuilds returns the most recent build that list finds for each branch.
func latestBuilds(branches []string, list func(*buildkite.BuildsListOptions) ([]buildkite.Build, *buildkite.Response, error)) (map[string]*buildkite.Build, error) {
	resolved := make(map[string]*buildkite.Build, len(branches))
	for _, branchBatch := range resolveBuildBranchBatches(branches) {
		opts := &buildkite.BuildsListOptions{
			Branch:      branchBatch,
			ListOptions: buildkite.ListOptions{PerPage: resolveBuildsPerPage},
			// Only build state/branch are used, so skip the heavyweight job and
			// pipeline payloads (important for large builds).
			ExcludeJobs:     true,
			ExcludePipeline: true,
		}

		for page := 0; page < maxResolveBuildPages; page++ {
			builds, resp, err := list(opts)
			if err != nil {
				return nil, fmt.Errorf("listing builds for preflight branches: %w", err)
			}

			for i := range builds {
				if _, exists := resolved[builds[i].Branch]; !exists {
					resolved[builds[i].Branch] = &builds[i]
				}
			}

			if len(builds) == 0 || len(resolved) >= len(branches) || resp.NextPage == 0 {
				break
			}
			opts.Page = resp.NextPage
		}

		if len(resolved) >= len(branches) {
			break
		}
	}

	return resolved, nil
}

func resolveBuildBranchBatches(branches []string) [][]string {
	if len(branches) == 0 {
		return nil
	}

	batches := make([][]string, 0, 1)
	current := make([]string, 0, len(branches))
	for _, branch := range branches {
		if len(current) > 0 && resolveBuildQueryLength(append(current, branch)) > maxResolveBuildQueryLength {
			batches = append(batches, current)
			current = []string{branch}
			continue
		}
		current = append(current, branch)
	}

	if len(current) > 0 {
		batches = append(batches, current)
	}

	return batches
}

func resolveBuildQueryLength(branches []string) int {
	query := url.Values{
		"branch[]": append([]string(nil), branches...),
	}
	query.Set("per_page", strconv.Itoa(resolveBuildsPerPage))
	query.Set("page", strconv.Itoa(maxResolveBuildPages))
	return len(query.Encode())
}
