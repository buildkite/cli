# Choose output formats for people, scripts, and agents

Most `bk` commands print JSON, YAML, or text. This guide shows how to
select the format, how to use the output in scripts, and how to control
colors, tables, and the pager. To read one section, run
`bk help output <section>`.

## Select a format

Commands that show data print JSON by default. Use `-o` or a shorthand flag
to select a different format for one command:

```sh
bk pipeline list -o text
bk pipeline list --yaml
bk pipeline list --json
```

`-o text` shows a table or a list of fields for people to read. JSON and
YAML contain all the fields that the API returns. Text shows only some of
them.

To change the default, set `output_format`. A flag on a command has
priority over it:

```sh
bk config set output_format text
```

`BUILDKITE_OUTPUT_FORMAT` has priority over the config files. See
`bk help config know-which-source-wins`.

Some commands that do an action, such as `bk build cancel`, and commands that
stream output, such as `bk build watch` and `bk job log`, do not have
`-o`.

## Use JSON in scripts

Use `-o json` in scripts, even if JSON is your default. The output then
does not change when someone sets `output_format`. Get fields with `jq`:

```sh
bk pipeline list -o json | jq -r '.[].slug'
```

In scripts, give each value with a flag or an argument, and add
`--no-input`. A command then fails, or skips its interactive steps, and does
not wait for an answer. Some `bk build` commands also do not prompt when the
format is JSON or YAML.

A command that fails exits with a status other than 0 and writes the error
to stderr. Some errors start with their kind, such as `Validation Error:`
or `API Error:`, and other errors start with `Error:`. A second line that
starts with `Tip:` can tell you what to do.
When you answer no to a confirmation question, the command does not make
the change, writes `Aborted: canceled` to stderr, and exits with status
130. `bk build list` is different. When you answer no to its question
about more builds, it shows the builds that it has and exits with status 0.
Check the exit status before you read stdout. `bk api` also
writes the error body from the API to stdout.

## Call the API directly

When no command shows the data that you need, use `bk api`. It sends the
request with your login and writes the response body without changes:

```sh
bk api /pipelines
bk api /v2/user
```

Use `--jq` to filter the response without a separate `jq` command. A string
result has no quotes:

```sh
bk api /pipelines --jq '.[].slug'
```

Use `--paginate` to get all pages of a list:

```sh
bk api /pipelines --paginate --jq '.[].slug'
```

`bk help api` shows how to send fields, a request body, and GraphQL
queries.

## Read job logs as an agent

`bk job log` prints the raw log of a job. For an agent or an LLM, add
`--agent`. It removes ANSI codes and timestamps, and collapses repeated lines
and progress lines. When the log has a failure, it keeps only the lines near
it. `--no-window` keeps all lines:

```sh
bk job log 0190046e-e199-453b-a302-a21a4d649d31 --agent
```

Add `--format markdown` for Markdown, and `--max-tokens` to limit the size:

```sh
bk job log 0190046e-e199-453b-a302-a21a4d649d31 --agent --format markdown --max-tokens 2000
```

To read the help as an agent, use `bk help -o json`. It lists each topic
with its sections. Then read one section with `bk help <topic> <section>`.

## Control colors, tables, and the pager

`bk` shows colors only when the output goes to a terminal. Set `NO_COLOR`
or `TERM=dumb` to turn off colors in a terminal.

Text tables fit the width of the terminal. When the output does not go to a
terminal, tables have a fixed width. Set `BUILDKITE_TABLE_MAX_WIDTH` to set
the maximum width, in characters.

Long text output opens in a pager, `less -R` by default, when the output
goes to a terminal. To turn off the pager for one command, use
`--no-pager`. To change the pager, set `PAGER` or `pager`:

```sh
bk pipeline list -o text --no-pager
bk config set pager "less -RFX"
```

## See also

- `bk help config` for `output_format` and the other settings
- `bk help api` for API requests
- `bk job log --help` for the flags of `--agent`
