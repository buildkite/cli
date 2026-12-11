# Configure bk with files, environment variables, and flags

`bk` reads each setting from a flag, an environment variable, a config file
in the repository, or your user config file. This guide shows where each
setting comes from and which source wins. To read one section, run
`bk help config <section>`.

## Know which source wins

For each setting, `bk` uses the first value that it finds in this order:

1. A flag on the command, such as `--org` or `-o`
2. An environment variable, such as `BUILDKITE_OUTPUT_FORMAT`
3. The local config file, `.bk.yaml` in the root of the git repository
4. The user config file
5. The default value

Some settings have no flag, and some settings are read only from the user
config. The table in `bk help config settings-you-can-save` shows the
sources of each setting.

To show the values that `bk` uses after it applies this order, except
settings that are at their default:

```sh
bk config list
```

## Find the config files

The user config file is `bk.yaml` in the first of these directories:

- `$XDG_CONFIG_HOME`, when it is set
- `%AppData%\Buildkite CLI` on Windows
- `~/.config`

The local config file is `.bk.yaml` in the root of the git repository. Its
settings apply only in that repository. Outside a git repository, `bk` uses
`.bk.yaml` in the current directory. Commit the `.bk.yaml` of a repository
to share settings such as the organization with your team:

```yaml
selected_org: my-org
output_format: text
```

`bk auth login` does not write API tokens to either file. It stores them in a
credential store. See `bk help auth log-in`.

## Change a setting

Set a value in your user config:

```sh
bk config set output_format text
```

Add `--local` to set the value in `.bk.yaml` of the current repository:

```sh
bk config set no_pager true --local
```

Show one value, or remove a value so that the default applies again:

```sh
bk config get output_format
bk config unset pager
```

## Settings you can save

| Key | Values | Flag | Environment variable | Local config |
|---|---|---|---|---|
| `selected_org` | organization slug | `--org` | `BUILDKITE_ORGANIZATION_SLUG` | yes |
| `output_format` | `json`, `yaml`, `text` | `-o`, `--json`, `--yaml`, `--text` | `BUILDKITE_OUTPUT_FORMAT` | yes |
| `no_pager` | `true`, `false` | `--no-pager` | `BUILDKITE_NO_PAGER`, `NO_PAGER` | yes |
| `quiet` | `true`, `false` | `-q`, `--quiet` | `BUILDKITE_QUIET` | yes |
| `no_input` | `true`, `false` | `--no-input` | `BUILDKITE_NO_INPUT` | no |
| `pager` | a command, such as `less -R` | none | `PAGER` | no |
| `credential_store` | `auto`, `keyring`, `shm` | `--credential-store` on `bk auth login` | `BUILDKITE_CREDENTIAL_STORE` | no |
| `experiments` | names, separated by commas | none | `BUILDKITE_EXPERIMENTS` | no |

Notes on these settings:

- `output_format` is `json` by default. `bk help` ignores it and shows text
  unless you give `-o`.
- `no_pager` and `quiet` are on when the local config or the user config
  sets them to `true`. A `false` in `.bk.yaml` does not turn off a `true` in
  the user config.
- `quiet` hides progress and status messages, such as spinners and progress
  lines. It also turns off the guided mode of `bk pipeline create`.
- With `no_input`, a command that needs an answer from you does not prompt.
  It fails, or it runs without its interactive steps. `--yes` still accepts
  confirmations.
- A flag can only turn `no_pager`, `quiet`, and `no_input` on. To turn off a
  saved `true` for one command, set `BUILDKITE_NO_PAGER`, `BUILDKITE_QUIET`,
  or `BUILDKITE_NO_INPUT` to `false`.
- `bk` starts the pager only when the output goes to a terminal.
- An empty `BUILDKITE_EXPERIMENTS` turns off all experiments.

The order for `selected_org` has one more step. See
`bk help auth work-with-more-than-one-organization`.

## Use environment variables in CI

Environment variables are the easiest way to configure `bk` in CI, because
CI machines have no user config. For example:

```sh
export BUILDKITE_API_TOKEN=bkua_example
export BUILDKITE_ORGANIZATION_SLUG=my-org
export BUILDKITE_OUTPUT_FORMAT=json
bk build list
```

A flag on one command has priority over these variables:

```sh
bk build list -o text
```

## Other environment variables

These variables have no config key:

| Variable | Effect |
|---|---|
| `BUILDKITE_API_TOKEN` | API token. It has priority over a stored token. |
| `BUILDKITE_NO_KEYRING` | Do not use the system keyring in `auto` mode. `CI` and `BUILDKITE` do the same. See `bk help auth use-a-token-in-ci-and-scripts`. |
| `BUILDKITE_CREDENTIAL_STORE_PATH` | File for the `shm` credential store, in place of `/dev/shm` |
| `BUILDKITE_REST_API_ENDPOINT` | REST API URL, in place of `https://api.buildkite.com/` |
| `BUILDKITE_GRAPHQL_ENDPOINT` | GraphQL API URL, in place of `https://graphql.buildkite.com/v1` |
| `BUILDKITE_HOST` | Host name for OAuth login and token refresh, in place of `buildkite.com` |
| `BUILDKITE_TABLE_MAX_WIDTH` | Maximum width of text tables, in characters |
| `NO_COLOR` | Turn off colors. `TERM=dumb` does the same. |

## See also

- `bk config --help` for the flags of each config command
- `bk help auth` to log in and select an organization
