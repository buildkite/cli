# Create and manage cache registries

A cache registry belongs to a cluster. It keeps the records of the cache
entries that jobs save, and its policy controls which jobs can save and
restore them. This guide shows how to find, create, change, and delete
cache registries, set the default registry, and use a registry in a
pipeline. To read one section, run `bk help cache <section>`.

## Know what a cache registry is

Buildkite Cache saves files from a job and restores them in later jobs.
Use it for data that a job can make again, such as package downloads.
Each entry has a cache key. A cache store keeps the files. The registry
keeps the records of the entries and controls access to them.

Each cluster has a registry named `Default`. Jobs use the default
registry of their cluster unless they select a different registry. The
jobs must run on cluster agents with Buildkite agent 4.0.3 or later.

`bk` manages the name, the description, and the policy of a registry. It
cannot show or remove cache entries, and it cannot set the cache store.
Use the Buildkite web interface for these. New registries use agent
managed storage.

Cache volumes are a different feature for hosted agents. They are not
part of Buildkite Cache.

## Find the cache registries of a cluster

Each command needs the cluster UUID as the first argument. To find it,
read `bk help cluster find-a-cluster-and-its-uuid`. This guide keeps the
cluster UUID in `CLUSTER` and the registry UUID in `REGISTRY`.

```sh
bk cache registry list "$CLUSTER" -o text
```

The table shows the slug, the name, and the description of each registry.
Below the table, a list gives the UUID of each slug. The command shows at
most 100 registries. Use `--limit` to show more.

The commands of `bk` use the registry UUID. Jobs select a registry by
its slug. To put the UUID of a registry in a variable:

```sh
REGISTRY=$(bk cache registry list "$CLUSTER" -o json | jq -r '.[] | select(.slug == "ruby-gems") | .uuid')
```

The text output does not show which registry is the default. In the JSON
output, the default registry has `"default": true`:

```sh
bk cache registry list "$CLUSTER" -o json | jq -r '.[] | select(.default) | .slug'
```

To see all the fields of one registry, including its policy:

```sh
bk cache registry view "$CLUSTER" "$REGISTRY" -o text
```

## Create a cache registry

`--name` is necessary. Buildkite makes the slug from the name. The
description, emoji, and color are optional:

```sh
bk cache registry create "$CLUSTER" --name "Ruby gems" --description "Shared Ruby dependencies"
```

Without `--policy-file`, the registry gets the default unrestricted
policy. Then all jobs in the cluster can share entries. Use an
unrestricted registry only with builds that you trust.

To give a policy, read it from a YAML or JSON file, or from stdin with
`--policy-file -`:

```sh
bk cache registry create "$CLUSTER" --name "Ruby gems" --policy-file policy.yml
bk cache registry create "$CLUSTER" --name "Ruby gems" --policy-file - < policy.yml
```

The JSON output contains the new registry. To keep its UUID:

```sh
REGISTRY=$(bk cache registry create "$CLUSTER" --name "Ruby gems" -o json | jq -r '.uuid')
```

## Control which jobs can use the cache

The policy file must contain an object. The API changes it to a standard
form, so it does not keep YAML comments or layout. This policy keeps
entries separate for each pipeline. Each job can save entries and restore
the entries of its own pipeline:

```yaml
save:
  scopes:
    pipeline: true
restore:
  scopes:
    - pipeline: "$current"
rules:
  - effect: "allow"
    action: "save"
  - effect: "allow"
    action: "restore"
```

The scopes can use `branch`, `build`, and `pipeline`. Buildkite examines
the rules from top to bottom. The first rule that matches decides. If no
rule matches, Buildkite denies access. A rule can have a `when`
condition. The Buildkite documentation for Buildkite Cache lists the
attributes for conditions.

A pipeline scope does not keep trusted and untrusted builds of the same
pipeline apart. A branch name is not a trust boundary. Do not let
untrusted builds save entries that trusted builds restore.

## Change a cache registry

Give one or more flags. The command fails if you do not give a flag:

```sh
bk cache registry update "$CLUSTER" "$REGISTRY" --description "Gems for all Ruby apps"
bk cache registry update "$CLUSTER" "$REGISTRY" --policy-file policy.yml
```

A new policy replaces all of the old policy. To remove the description,
the emoji, or the color, use `--clear-description`, `--clear-emoji`, or
`--clear-color`. You cannot give a value and its clear flag together.

`--clear-policy` sets the policy to null. Then the registry denies all
saves and restores. It does not set the default unrestricted policy.

A new `--name` also changes the slug. Change the jobs that select the old
slug.

## Set the default cache registry

Give the registry UUID to `bk cluster update`:

```sh
bk cluster update "$CLUSTER" --default-cache-registry-uuid "$REGISTRY"
```

The value must be the UUID of a registry in the same cluster. A cluster
always has a default registry, so you cannot remove it. If you can
manage the cluster, the JSON output of `bk cluster view` and
`bk cluster list` shows the `default_cache_registry_uuid` field.

## Use a registry in a pipeline

The file `.buildkite/cache.yml` in the repository defines each cache. In
a step, `buildkite-agent cache restore` and `buildkite-agent cache save`
use the default registry of the cluster. To select a different registry,
give its slug in the `BUILDKITE_AGENT_CACHE_REGISTRY` environment
variable:

```yaml
env:
  BUILDKITE_AGENT_CACHE_REGISTRY: "ruby-gems"

steps:
  - label: "Test"
    command:
      - "buildkite-agent cache restore --name gems"
      - "bundle install"
      - "buildkite-agent cache save --name gems"
```

The `--registry` option of these commands also takes a slug. The value
`~` selects the default registry.

Hosted agents get a cache store automatically. Self-hosted agents need
an Amazon S3 or S3-compatible store. Set its URL in
`BUILDKITE_AGENT_CACHE_STORE_URL`.

## Delete a cache registry

You cannot delete the default registry of a cluster. First, set a
different registry as the default. Then delete the registry.

The command asks for confirmation. Use `--yes` in scripts. With
`--no-input` and without `--yes`, the command fails and does not delete
the registry.

```sh
bk cache registry delete "$CLUSTER" "$REGISTRY"
bk cache registry delete "$CLUSTER" "$REGISTRY" --yes
```

`bk` examines the registry before it asks for confirmation. If the
registry is the default, the command fails and tells you how to set a
different default. If you answer no to the question, the command does not
delete the registry and exits with status 130.

## Know the token scopes

A token needs the `read_clusters` scope to list and view registries. It
needs `write_clusters` to create, change, or delete them, and to set the
default registry. You also need permission to manage the cluster. See
`bk help cluster give-people-permission-to-manage-a-cluster`.

## See also

- `bk cache --help` for the flags of each cache registry command
- `bk help cluster` for clusters and their UUIDs
- `bk help api` to send other requests to the Buildkite API
