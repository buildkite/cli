# Start a new pipeline with a starter file

This guide shows what `bk init` writes, how it selects a template, how to
use it in scripts, and what to do after it writes the file. To read one
section, run `bk help init <section>`.

## Create a pipeline file

Run `bk init` in your repository. It needs no API token and no login:

```sh
bk init
```

`bk init` writes `.buildkite/pipeline.yaml` in the root of the git
repository, also when you run it in a subdirectory. Outside a git
repository, it writes the file in the current directory.

First, `bk init` looks for a pipeline file. It looks in the same order as
the Buildkite agent: `buildkite.yml`, `buildkite.yaml`, and
`buildkite.json` in the root, then `pipeline.yml`, `pipeline.yaml`, and
`pipeline.json` in `.buildkite`, then in `buildkite`. When it finds a file,
it does not change it, does not write a new file, and exits with status
`0`. This is also true when you give `--template`:

```sh
bk init --template go
```

## Select a template

Each template except `empty` writes one step with the label `Tests`.
Each template adds different commands:

- `go`: `go test -v ./...` and `go vet ./...`
- `node`: installs packages, then runs the `test` script of
  `package.json`
- `pipenv`: `pipenv install --dev` and `pipenv run pytest`
- `ruby`: `bundle install` and `bundle exec rspec`
- `empty`: no steps. Add your own steps before you build.

Except for `empty`, a comment at the top of the file gives the source of
the template and the tools that the agent must have.

Without `--template`, `bk init` recommends a template from the files in
the root:

1. `go` when there is a `go.mod` file
2. `node` when `package.json` has a `test` script
3. `pipenv` when there is a `Pipfile.lock` and `Pipfile` has `pytest` in
   `[dev-packages]`
4. `ruby` when there is a `Gemfile.lock` and `Gemfile` has the `rspec` gem
5. `empty` in all other projects

For `node`, `bk` selects npm, pnpm, Yarn, or Bun from the lock file or
the `packageManager` field of `package.json`. The default is npm. With a
lock file, the install command does not change the lock file. For example,
npm uses `npm ci`. With `Pipfile.lock`, the `pipenv` template uses
`pipenv install --deploy --dev`.

`--template node` fails when there is no `package.json`, when it has no
`test` script, or when `bk` cannot select one package manager. Then `bk`
does not write a file.
The other templates do not check the project files.

## Use bk init in scripts

In a terminal, without `--template`, `bk init` shows a list of all the
templates. The recommended template is first. Enter the number of a
template to select it.

`bk init` does not show the list, and uses the recommended template, when
one of these is true:

- You give `--no-input`, set `BUILDKITE_NO_INPUT=true`, or set `no_input`
  in the configuration.
- Stdin is not a terminal, for example in CI or a pipe.

To get the same result each time, give the template:

```sh
bk init --no-input --template empty
```

## Next steps

1. Review `.buildkite/pipeline.yaml` and add or change the steps. See
   `bk help pipeline write-a-pipeline-file`.
2. Check the file. See `bk help pipeline validate-a-pipeline-file`.
3. Commit the file and push it. A build reads the file from the
   repository, not from your computer.
4. Create the pipeline in Buildkite. See
   `bk help pipeline create-a-pipeline`.
5. Start a build. See `bk help build start-a-build`.

```sh
bk pipeline validate
git add .buildkite/pipeline.yaml
git commit -m "Add Buildkite pipeline"
git push
bk build create --pipeline my-pipeline
```

## See also

- `bk init --help` for the flags of the command
- `bk help pipeline` to write, check, and create pipelines
- `bk help build` to start and follow builds
