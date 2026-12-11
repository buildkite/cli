# Log in and select an organization

`bk` sends each API request with a token for one organization. This guide
shows how to log in, how `bk` selects the organization for a command, and
how to supply a token in CI and scripts. To read one section, run
`bk help auth <section>`.

## Log in

Log in with OAuth. The command opens a browser and stores the token in the
credential store of your system:

```sh
bk auth login
```

By default, `bk` requests all scopes. Buildkite grants only the scopes that
your account has. To request fewer scopes, use `--scopes`. The `read_only`
group includes all `read_*` scopes:

```sh
bk auth login --scopes read_only
bk auth login --scopes "read_only write_builds"
```

Login selects the organization in your user config. Later commands use it,
unless `.bk.yaml` in a repository or `BUILDKITE_ORGANIZATION_SLUG` selects a
different organization.

## Log in on a headless machine

On a remote shell or a machine without a browser, use device authorization.
The command shows a URL and a code. Open the URL in a browser on any device
and approve the request. `--org` selects the organization on that page, but
you can select a different one there:

```sh
bk auth login --device --org my-org
```

`bk` stores tokens in the system keyring. On Linux without a keyring, it uses
a file in `/dev/shm`, which is in memory and is cleared when the machine
restarts. To use that store every time, set it in your config:

```sh
bk config set credential_store shm
bk auth login --device
```

OAuth login fails if no credential store is available. Use an API token, as
shown in `bk help auth use-a-token-in-ci-and-scripts`.

## Check the login

Show the selected organization and the user, scopes, and expiry of its
token:

```sh
bk auth status
```

List the organizations that you logged in to:

```sh
bk organization list -o text
```

## Work with more than one organization

Log in to each organization. Each organization has its own token. To change
the selected organization, use `switch`. Without an argument, it shows a
list to select from:

```sh
bk auth switch my-other-org
bk auth switch
```

Inside a git repository, `switch` saves the selection in `.bk.yaml` at the
root of the repository. That selection applies only in that repository and
has priority over your user config. Outside a repository, `switch` changes
your user config.

To use a different organization for one command only, use `--org`. It does
not change any config file:

```sh
bk --org my-other-org pipeline list
```

`bk` uses the first organization that it finds in this order:

1. `--org`
2. The organization in a pipeline or build target such as
   `my-org/my-pipeline` or a Buildkite URL. An `--org` that names a
   different organization is an error.
3. The `BUILDKITE_ORGANIZATION_SLUG` environment variable
4. `selected_org` in `.bk.yaml` in the current repository
5. `selected_org` in your user config

## Use a token in CI and scripts

When `CI`, `BUILDKITE`, or `BUILDKITE_NO_KEYRING` is set, `bk` does not use
the system keyring. It uses only a `/dev/shm` credential file that already
exists, unless `credential_store` is set to `keyring` or `shm`. In CI, set
the token and the organization in the environment:

```sh
export BUILDKITE_API_TOKEN=bkua_example
export BUILDKITE_ORGANIZATION_SLUG=my-org
bk build list
```

Create the token in Buildkite at Personal Settings > API Access Tokens.
Give it only the scopes that the job needs.

`BUILDKITE_API_TOKEN` has priority over a stored token. When it hides a
stored token, `bk` shows a warning.

On a machine with a credential store, you can store an API token in place of
an OAuth login:

```sh
bk auth login --org my-org --token bkua_example
```

## Pass the token to other tools

Print the token of the selected organization, for example to call the API
with `curl`:

```sh
bk auth token
```

To see when the token expires, use `--json`:

```sh
bk auth token --json
```

## Log out

Remove the stored token of the selected organization, of one organization,
or of all organizations:

```sh
bk auth logout
bk --org my-other-org auth logout
bk auth logout --all
```

## See also

- `bk auth --help` for the flags of each auth command
- `bk config --help` for the settings in `.bk.yaml` and your user config
