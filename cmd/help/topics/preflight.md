# Test local changes on CI before you commit

Preflight builds your uncommitted changes on a Buildkite pipeline. It
pushes a snapshot of your working tree to a temporary branch, starts a
build of that branch, and stops when the build starts to fail. Preflight is
an experiment, so its behaviour can change. For all flags, run
`bk preflight --help`. To read one section, run
`bk help preflight <section>`.

## Before you start

Preflight is on by default. To turn it off, remove `preflight` from the
`experiments` setting or from `BUILDKITE_EXPERIMENTS`.

Run preflight from inside a git repository. Preflight pushes to the
`origin` remote, so you must have push access to it.

Preflight finds the pipeline in the same way as the build commands. For
the order, run `bk help build know-which-pipeline-bk-uses`. In scripts,
give the pipeline:

```sh
bk preflight --pipeline my-pipeline
```

## Test your changes

`bk preflight` is the same as `bk preflight run`:

```sh
bk preflight
```

Preflight then does these steps:

1. It makes a commit that contains your staged, unstaged, and untracked
   files. Files that `.gitignore` ignores are not in it. Your index,
   branch, and files do not change.
2. It pushes the commit to a new `bk/preflight/<id>` branch on `origin`.
3. It starts a build of that commit. Pipeline branch filters do not stop
   this build.
4. It shows the jobs that fail while the build runs.
5. It deletes the branch when it stops.

Preflight makes a new commit also when you have no changes. To start the
build and not wait for it, use `--no-watch`. Then preflight does not delete
the branch. For how to remove it later, run
`bk help preflight clean-up-preflight-branches`.

## Skip steps in preflight builds

Preflight sets these environment variables on the build:

- `PREFLIGHT` is `true`.
- `PREFLIGHT_SOURCE_COMMIT` is the commit that your changes start from.
- `PREFLIGHT_SOURCE_BRANCH` is your current branch. It is not set when
  your repository has a detached `HEAD`.

Use `PREFLIGHT` in a step condition to skip steps, such as deploys, in
preflight builds:

```yaml
steps:
  - label: "Deploy"
    command: "scripts/deploy.sh"
    if: build.env("PREFLIGHT") != "true"
```

## Choose when preflight stops

By default, preflight stops when the build changes to the `failing` state.
This occurs when the first job fails, although other jobs can still run.
Then preflight cancels the build, so it does not use agents that you do not
need.

To see the result of all the jobs, wait until the build finishes:

```sh
bk preflight --exit-on build-terminal
```

With `--no-cleanup`, preflight does not cancel the build or delete the
branch when it stops.

If a block or input step stops the build, preflight continues to wait.
Unblock it in Buildkite, or run the `bk job unblock` command that preflight
shows. When you press Ctrl-C, preflight cancels the build and deletes the
branch.

## Read the exit code

The exit code tells you the result:

- `0`: the build passed. With `--no-watch`, preflight started the build.
- `9`: the build finished and did not pass, for example because it failed
  or someone canceled it.
- `10`: the build started to fail, and preflight stopped before it
  finished.
- `130`: you stopped preflight, for example with Ctrl-C.

Other codes that are not zero tell you that preflight could not do its
work. For example, the push or the API request failed.

## Use preflight in scripts and agents

`--text` shows plain lines and not the terminal interface. `--json` writes
one JSON object for each event. The `type` field of each object is one of
`operation`, `build_status`, `job_failure`, `job_retry_passed`,
`job_promised_failure`, or `build_summary`. When the build finishes, or
when preflight stops because the build starts to fail, preflight writes one
`build_summary` object. For a failed build, it contains the failed jobs
and, if Test Engine has them, the test results. Ctrl-C and `--no-watch`
write no summary.

This command shows the names of the failed jobs:

```sh
set -o pipefail
bk preflight --pipeline my-pipeline --json | jq -r 'select(.type == "build_summary") | .failed_jobs[]?.name'
```

Without `pipefail`, the shell gives the exit code of `jq` and not of `bk`.

## Wait for test results

Test Engine can need some seconds after the build to process test results.
To include the results in the summary, tell preflight to wait before it
reads them:

```sh
bk preflight --await-test-results
bk preflight --await-test-results=2m
```

Without a value, preflight waits 30 seconds. It waits for all of this time
and then reads the results one time. It does not wait when the build has
no Test Engine results.

## Clean up preflight branches

A preflight branch stays on `origin` when you use `--no-watch` or
`--no-cleanup`, or when the delete fails. It also stays when preflight
stops with an error while a block step stops the build.

`bk preflight cleanup` deletes a `bk/preflight/` branch when its build in
the pipeline finished, or when the branch has no build. It keeps a branch
that has a build that still runs or waits on a block step. It looks for
these builds in all the pipelines of the organization that you can see,
because a push of a preflight branch can also start builds in other
pipelines of the repository. In other pipelines, a build that waits on a
block step can look finished, so cleanup can delete its branch.

Show what it deletes before you delete:

```sh
bk preflight cleanup --pipeline my-pipeline --dry-run
bk preflight cleanup --pipeline my-pipeline
```

To delete one branch, give the ID from its name:

```sh
bk preflight cleanup --preflight-uuid 0193f1c2-7b9e-7c3a-9f00-2a4b6c8d0e1f
```
