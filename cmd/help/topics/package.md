# Push packages and manage Package Registries

Buildkite Package Registries store packages, such as Debian packages,
Python packages, and Terraform modules. This guide shows how to find a
registry, push a package to it from your computer or from a job, and make
a registry public or private. For all flags, run `bk package --help`. To
read one section, run `bk help package <section>`.

## Find the registry slug

Each `bk package` command needs the slug of the registry. The URL of the
registry in Buildkite shows it.

`bk` has no command that lists registries. Use `bk api` to get them from
the REST API. `bk` replaces `{org}` with the organization slug:

```sh
bk api "/v2/packages/organizations/{org}/registries" --jq "map({slug, name, ecosystem, public})"
```

Your token needs the `read_registries` scope for this request.

## Push a package

Give the registry slug and the path of the package file. A registry for
generic files accepts any file. This example pushes the `README.md` of
the current directory to `my-files`, a registry of that type:

```sh
bk package push my-files --file-path README.md
```

The file must exist and be a regular file, or `bk` stops before it calls
the API. `bk` does not look at the type of the file. It sends the name of
the file without the directory. `bk` uses the REST API. The Buildkite
documentation recommends the REST API to publish for these ecosystems:
Alpine, Debian, generic files, standard Helm charts, Python, Red Hat, and
Terraform. For OCI images, Helm OCI charts, Maven, Gradle, npm, and
RubyGems, it recommends the native tool of the ecosystem.

`bk` uses the organization from `--org`, `BUILDKITE_ORGANIZATION_SLUG`, or
your configuration. It uses your Buildkite API token. It does not use a
registry token or an OIDC token. The Buildkite documentation lists the
`write_packages` scope to publish a package. Registry tokens can only read
packages.

Without an API token, the command fails before it sends a request.

When the push is complete, `bk` writes the web URL of the new package to
stdout and exits with status 0. The command has no `-o` flag. To keep the
URL, put the output in a variable. Add `--web`, or `-w`, to open the page
of the new package in a browser:

```sh
URL=$(bk package push my-files --file-path README.md)
bk package push my-files --file-path README.md --web
```

To read the package from stdin, give its file name with
`--stdin-file-name` and give `-` as the last argument. Stdin can be a file
redirect or a pipe. For example, run
`tar -czf - src | bk package push my-files --stdin-file-name src.tar.gz -`.

## Push a package from a pipeline

A command step can run `bk package push`. The agent must have `bk` in its
`PATH`. The agent sets `BUILDKITE_ORGANIZATION_SLUG` in each job, and
`bk` uses it.

Keep the API token in a Buildkite secret. A secret key cannot start with
`buildkite` or `bk` in any case, but the step can put the value in
`BUILDKITE_API_TOKEN`. This needs agent version 3.106.0 or later:

```yaml
steps:
  - label: "Push package"
    command: bk package push my-registry --file-path dist/my-tool_1.2.0_amd64.deb
    secrets:
      BUILDKITE_API_TOKEN: PACKAGES_API_TOKEN
```

To create the secret, run `bk help secret create-a-secret`. Give the
token only the scopes that the job needs.

`bk` does not get an OIDC token from the agent. The Buildkite
documentation for OIDC in Package Registries shows how to publish with an
OIDC token and the native tool of the ecosystem.

## Make a registry public or private

Set the visibility of a registry with `--visibility`. The value must be
`public` or `private`:

```sh
bk package registry update my-registry --visibility public -o text
bk package registry update my-registry --visibility private --org my-org
```

Your token needs the `write_registries` scope.

`bk` checks the `public` field of the registry that the API returns. If it
does not match the value that you gave, `bk` shows an error and exits
with a status that is not 0.

Without `-o`, `bk` writes the registry in your output format, which is
JSON by default. With `-o text`, it writes one line, such as
`Packages registry my-org/my-registry is public`.

## See also

- `bk package --help` for the flags of each command
- `bk help auth use-a-token-in-ci-and-scripts` to give `bk` a token in CI
- `bk help api` to use `bk api`
- `bk help secret` to store the token as a cluster secret
