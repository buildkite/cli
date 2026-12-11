# Create, validate, and move pipelines

This guide shows how to write a pipeline file, check it, create the
pipeline in Buildkite, copy a pipeline, and convert a pipeline from a
different CI system. To read one section, run `bk help pipeline <section>`.

## Write a pipeline file

A pipeline file lists the steps of a build. Buildkite reads it from the
repository, usually from `.buildkite/pipeline.yaml` or
`.buildkite/pipeline.yml`. To create a starter file for your project:

```sh
bk init
bk init --template go
```

`bk init` writes `.buildkite/pipeline.yaml`. It does not change a pipeline
file that exists in any standard location. Without `--template`, it
recommends a template from the files in the project and, in a terminal,
lets you select a different one.

## Validate a pipeline file

Check a pipeline file against the pipeline schema before you push it. This
check needs no API token. It downloads the pipeline schema, and without
network access it does only a basic check:

```sh
bk pipeline validate
bk pipeline validate --file .buildkite/deploy.yml
```

Without `--file`, `bk` checks the first file that it finds, in the same
order as the Buildkite agent: `buildkite.yml`, `buildkite.yaml`, and
`buildkite.json` in the current directory, then `pipeline.yml`,
`pipeline.yaml`, and `pipeline.json` in `.buildkite`, then in `buildkite`.

## Create a pipeline

Create a pipeline in Buildkite for a repository. Without
`--repository`, `bk` uses the `origin` remote of the current repository.
Without a name, it uses the name of the repository. In a terminal,
`bk pipeline create` with no arguments also offers to write a starter
pipeline file, as `bk init` does:

```sh
bk pipeline create "My Pipeline" --repository "git@github.com:my-org/my-repo.git"
```

Assign it to a cluster and give a team access. Non-admin users in an
organization with teams must assign a team:

```sh
bk pipeline create "My Pipeline" -r "git@github.com:my-org/my-repo.git" --cluster-name "Default cluster" --team platform=build_and_read
```

To see the pipeline that `bk` would create, without creating it:

```sh
bk pipeline create "My Pipeline" -r "git@github.com:my-org/my-repo.git" --dry-run
```

Add `--create-webhook` to create the webhook that starts builds on a push.
It works for GitHub and GitHub Enterprise only.

## Find a pipeline

List pipelines, or filter them by name or repository. The API matches part
of the name or repository:

```sh
bk pipeline list --name api -o text
bk pipeline list --repository my-repo -o json
```

Show one pipeline, or open it in a browser:

```sh
bk pipeline view my-pipeline -o text
bk pipeline view my-pipeline --web
```

## Copy a pipeline

Copy the steps and settings of a pipeline to a new pipeline. Team access
is not copied. Use `--team` to set it:

```sh
bk pipeline copy my-pipeline --target my-pipeline-v2
bk pipeline copy my-pipeline --target my-pipeline-v2 --team platform=build_and_read
```

To copy to a different organization, put the organization in `--target`.
`bk` does not copy the cluster, because each organization has its own
clusters. Give the cluster with `--cluster-name` or `--cluster-uuid`.
Otherwise `bk` asks for it:

```sh
bk pipeline copy my-pipeline --target other-org/my-pipeline --cluster-name "Default cluster"
```

Add `--dry-run` to see what `bk` would copy.

## Convert a pipeline from a different CI system

Convert a workflow from GitHub Actions, Bitbucket Pipelines, CircleCI,
Jenkins, GitLab CI, Harness CI, or Bitrise to a Buildkite pipeline. `bk`
finds the vendor from the path and name of the file:

```sh
bk pipeline convert --file .github/workflows/ci.yml
```

`bk` sends the file to a Buildkite conversion service and writes the result
to `.buildkite/pipeline.<vendor>.yml`. Use `--vendor` when `bk` cannot find
the vendor, and `-o` to select the output file:

```sh
bk pipeline convert --file ci.yml --vendor circleci -o .buildkite/pipeline.yml
```

Check the result with `bk pipeline validate` before you use it.

## See also

- `bk pipeline --help` for the flags of each command
- `bk help build` to start builds of a pipeline
