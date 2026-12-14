# List and download build artifacts

Artifacts are files that the jobs of a build upload. This guide shows how
to select the build, list and filter its artifacts, download them, and use
the output in scripts. It also shows how `bk build download` is different.
To read one section, run `bk help artifacts <section>`.

## Select the build

`bk artifacts` finds the pipeline in the same way as most build commands.
See `bk help build know-which-pipeline-bk-uses`. Outside a git repository,
or in scripts, use `--pipeline`.

`bk artifacts list` takes the build as an argument. `bk artifacts download`
takes it with `--build`, or `-b`:

```sh
bk artifacts list 429 --pipeline my-pipeline
bk artifacts download --build 429 --pipeline my-pipeline
```

The build can also be `my-org/my-pipeline/429` or a Buildkite build URL,
such as `https://buildkite.com/my-org/my-pipeline/builds/429`. Then
`--pipeline` is not necessary.

Without a build, `bk` uses the latest build of the pipeline on your current
git branch. Outside a git repository, it uses the latest build on any
branch. When there is no build, `list` shows no artifacts and `download`
fails.

## List the artifacts of a build

List all the artifacts of a build as a table for people to read:

```sh
bk artifacts list 429 --pipeline my-pipeline -o text
```

The table shows the ID, path, size, and a URL of each artifact. You need
the ID to download one artifact.

## Filter artifacts

Use `--path` to filter by path. A path can be exact, or it can use `*` as
a wildcard. The Buildkite API does the match. Repeat `--path` to match
more than one path. `bk` shows each artifact one time:

```sh
bk artifacts list 429 --pipeline my-pipeline --path "log/rspec*.json"
bk artifacts list 429 --pipeline my-pipeline --path "log/rspec*.json" --path "log/minitest.log"
```

Use `--state` to filter by state. The state must be `new`, `finished`,
`error`, `deleted`, or `expired`. `bk` refuses other values before it
calls the API:

```sh
bk artifacts list 429 --pipeline my-pipeline --state finished
```

Use `--job-uuid`, or `-j`, to get the artifacts of one job. Get the UUIDs
of the jobs from the JSON output of `bk job list`:

```sh
bk job list --pipeline my-pipeline --build 429 -o json
bk artifacts list 429 --pipeline my-pipeline --job-uuid 0193903e-ecd9-4c51-9156-0738da987e87
```

You can use these filters together. `bk artifacts download` has the same
filters.

## Download artifacts

Without an artifact ID, `bk` downloads all the artifacts that match the
filters. It puts them in `artifacts-build-<number>` in the current
directory:

```sh
bk artifacts download --build 429 --pipeline my-pipeline --path "coverage/*"
```

With an artifact ID, `bk` downloads only that artifact. It puts the file
in the current directory. You cannot use `--path` or `--state` with an ID.
Add `--job-uuid` to find the artifact faster:

```sh
bk artifacts download 0191727d-b5ce-4576-b37d-477ae0ca830c --build 429 --pipeline my-pipeline
```

`bk` keeps the path of each artifact. For example, `log/rspec.json` goes
to `artifacts-build-429/log/rspec.json`, or to `log/rspec.json` when you
give an ID. `bk` makes the directories that are necessary. It removes
`..` and `/` from the start of a path, so it does not write outside the
directory.

`bk` replaces files that exist and does not ask. When two or more
artifacts have the same path, for example one from each parallel job,
`bk` keeps all of them. It puts each of these artifacts in a directory
with the name of its artifact ID, such as
`artifacts-build-429/<artifact-id>/log/rspec.json`. Paths that are
different only in case count as the same path. When the path of one
artifact is a directory in the path of a different artifact, such as
`coverage` and `coverage/index.html`, `bk` puts the file `coverage` in
its artifact ID directory. `bk` also does this when the path starts with
the ID of a different artifact.

When no artifact matches, `bk` tells you and exits with status 0. When a
download fails, `bk` stops. The files that it wrote stay on disk.

## Use artifacts in scripts

`bk artifacts list` has `-o`. Use `-o json` in scripts. The JSON contains
fields such as `id`, `job_id`, `path`, `state`, `file_size`, and
`sha1sum`:

```sh
bk artifacts list 429 --pipeline my-pipeline --state finished -o json | jq -r '.[].path'
```

To download a set of artifacts one at a time, get their IDs first:

```sh
IDS=$(bk artifacts list 429 --pipeline my-pipeline --path "dist/*" -o json | jq -r '.[].id')
```

`bk artifacts download` does not have `-o`. It prints the path of each
file that it writes. Give the build and the pipeline in scripts, so that
`bk` does not use your git branch or ask you to select a pipeline.

## Download a build with its logs

`bk build download` downloads the logs of the command jobs and the
artifacts of a build. It puts them in `build-<build UUID>`, not
`artifacts-build-<number>`:

```sh
bk build download 429 --pipeline my-pipeline --artifacts-path "log/*"
```

It is different from `bk artifacts download` in these ways:

- It does not keep the artifact directories. Each artifact file is
  `artifact-<ID>-<file name>`. Each log file has the name of the job UUID.
- `--artifacts-path` takes only one path, and there is no job filter.
- `-b` is `--branch`, not `--build`.
- Without a build number, it uses the latest build that you created on
  the branch. The branch is `--branch` or your current git branch. Use
  `--user` to select a different person.

## See also

- `bk artifacts --help` for the flags of each command
- `bk help build` to find and follow builds
- `bk help output` to use JSON output in scripts
