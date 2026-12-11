# Start, follow, and fix builds

This guide shows how to start a build, follow it until it finishes, find
the jobs that failed, read their logs, and retry them. To read one section,
run `bk help build <section>`.

## Know which pipeline bk uses

Most build commands need a pipeline. `bk` uses the first pipeline that it
finds in this order:

1. `--pipeline`, or `-p`, such as `my-pipeline` or `my-org/my-pipeline`
2. The pipelines that `bk` found before for this repository. `bk` saves
   them in `.bk.yaml`. When there is more than one, it asks you to select
   one.
3. The pipelines whose repository URL matches the `origin` remote of the
   current repository. When more than one matches, `bk` asks you to select
   one.

`bk build list` uses only the first two.

Outside a git repository, or in scripts, use `--pipeline`:

```sh
bk build list --pipeline my-pipeline
```

A command that takes a build can also take `my-org/my-pipeline/123` or a
Buildkite build URL. Then `--pipeline` is not necessary.

## Start a build

Start a build of the latest commit on the default branch of the pipeline:

```sh
bk build create --pipeline my-pipeline
```

`bk` does not read your current git branch for this command. Use `--branch`
to build a different branch. `--commit` is `HEAD` by default, which is the
latest commit on the branch in Buildkite, not your local commit:

```sh
bk build create --pipeline my-pipeline --branch feature-x --message "Test the fix"
```

Set environment variables and metadata for the build:

```sh
bk build create --pipeline my-pipeline -e "DEPLOY_ENV=staging" -M "release=1.2"
```

The command prints the URL of the new build. Add `--web` to open it.

## Follow a build

Watch a build until it finishes. Without a build number, `bk` watches the
latest build on your current git branch:

```sh
bk build watch --pipeline my-pipeline
bk build watch 429 --pipeline my-pipeline --timeout 20m
```

The exit status tells you the result, so `bk build watch && ./deploy.sh`
does not deploy after a build that failed:

- `0`: the build passed, or a block step stopped it. A build that waits on
  a block step has not finished.
- `13`: the build finished and did not pass. Its state is `failed`,
  `canceled`, `skipped`, or `not_run`.
- `130`: you pressed Ctrl-C. That stops the watch, not the build.

Other codes that are not zero tell you that the watch did not get a
result. For example, `bk` could not find the build, the API failed, or
`--timeout` stopped the watch.

To see why a build did not pass, view it after the watch:

```sh
bk build view 429 --pipeline my-pipeline --summary -o json
```

## Find what failed

Show a build with its jobs. Without a build number, `bk` shows the latest
build on your current git branch:

```sh
bk build view --pipeline my-pipeline
bk build view 429 --pipeline my-pipeline -s failed,broken
```

For a build that triggers other builds, `--recursive` finds the failed jobs
in all of them, with links to their logs:

```sh
bk build view my-org/my-pipeline/429 --recursive --json
```

List the tests that failed in the build, from Test Engine, and the
annotations of the build:

```sh
bk build failed-tests my-org/my-pipeline/429 --text
bk build annotations my-org/my-pipeline/429 --text
```

## Read the log of a job

Each job has a UUID. Get the UUIDs of the failed jobs from the JSON output
of the build:

```sh
bk job list --pipeline my-pipeline --build 429 --state failed -o json
```

Then read the log. Add `--agent` to get a short log for an LLM:

```sh
bk job log 0190046e-e199-453b-a302-a21a4d649d31
bk job log 0190046e-e199-453b-a302-a21a4d649d31 --agent
```

## Retry failed jobs

Retry one job:

```sh
bk job retry 0190046e-e199-453b-a302-a21a4d649d31
```

Retry all the failed jobs of a build. The command asks for confirmation.
A retry runs the job again, so it can repeat a deployment or other side
effects:

```sh
bk build retry-failed-jobs my-org/my-pipeline/429
bk build retry-failed-jobs my-org/my-pipeline/429 --states failed --yes
```

To run all the jobs again in a new build, use `rebuild`:

```sh
bk build rebuild 429 --pipeline my-pipeline
```

## Unblock or cancel a build

A block step stops a build until someone continues it. Unblock its job by
UUID. Add `--data` if the step has fields:

```sh
bk job unblock 0190046e-e199-453b-a302-a21a4d649d31
bk job unblock 0190046e-e199-453b-a302-a21a4d649d31 --data '{"release-name": "1.2"}'
```

Cancel a build. The command asks for confirmation. Use `--yes` in scripts:

```sh
bk build cancel 429 --pipeline my-pipeline
bk build cancel 429 --pipeline my-pipeline --yes
```

## See also

- `bk build --help` and `bk job --help` for the flags of each command
- `bk help output` to use JSON output in scripts
