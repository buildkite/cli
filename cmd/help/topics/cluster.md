# Create and manage clusters

A cluster is a group of queues, agents, agent tokens, and secrets in an
organization. This guide shows how to find a cluster, create and change
it, give people permission to manage it, connect agents, and delete it.
To read one section, run `bk help cluster <section>`.

## Know what belongs to a cluster

Each of these belongs to one cluster:

- Queues. Pipeline steps select a queue by its key. See `bk help queue`.
- Hosted queues. Buildkite runs their agents. See `bk help hosted-queues`.
- Secrets. Jobs on the agents of the cluster can read them. See
  `bk help secret`.
- Agent tokens. An agent uses a token to connect to the cluster.
- Cache registries. See `bk cache registry --help`.
- Maintainers. These users and teams can manage the cluster.

Most of these commands need the cluster UUID. The queue, cache registry,
and maintainer commands take it as the first argument. The secret commands
take it with `--cluster-uuid`.

## Find a cluster and its UUID

List the clusters of the organization:

```sh
bk cluster list -o text
```

The `ID` column is the UUID of each cluster. If the organization has only
one cluster, the text output shows all the fields of that cluster.

Without `-o`, the command prints JSON, unless your config sets a different
format. See `bk help output select-a-format`. In JSON, the `id` field is
the UUID. To put the UUID in a variable:

```sh
CLUSTER=$(bk cluster list -o json | jq -r '.[] | select(.name == "Default cluster") | .id')
```

The API returns clusters in pages, and `bk cluster list` reads only the
first page. If a cluster is not in the list, get all the pages with
`bk api`:

```sh
bk api /clusters --paginate --jq 'map({id, name})'
```

Show all the fields of one cluster, such as its default queue:

```sh
bk cluster view "$CLUSTER" -o text
```

## Create a cluster

`--name` is necessary. The description, emoji, and color are optional:

```sh
bk cluster create --name "Mobile" --description "iOS and Android builds" --emoji :iphone: --color "#1E90FF"
```

The JSON output contains the new cluster. To keep its UUID:

```sh
CLUSTER=$(bk cluster create --name "Mobile" -o json | jq -r '.id')
```

Then create queues in the new cluster. See `bk help queue` and
`bk help hosted-queues`.

## Change a cluster

Give the cluster UUID and one or more fields to change. The command fails
if you do not give a field:

```sh
bk cluster update "$CLUSTER" --name "Mobile apps" --description "iOS and Android builds"
```

`bk` sends only the fields that you give. You cannot use
`bk cluster update` to clear a field, because `bk` ignores empty values.

## Set the default queue

Agents that connect to the cluster without a queue get jobs from the
default queue. Get the queue UUID from the `id` field of the queue list:

```sh
QUEUE=$(bk queue list "$CLUSTER" -o json | jq -r '.[] | select(.key == "default") | .id')
bk cluster update "$CLUSTER" --default-queue-id "$QUEUE"
```

In the JSON output of `bk cluster view`, the `default_queue_id` field
shows the default queue.

To set the default cache registry, use `--default-cache-registry-uuid`.
See `bk help cache set-the-default-cache-registry`.

## Give people permission to manage a cluster

A cluster maintainer is a user or a team that can manage the cluster. Give
the UUID of one user or one team, not both:

```sh
TEAM=$(bk team list -o json | jq -r '.[] | select(.slug == "mobile") | .id')
bk maintainer create "$CLUSTER" --team "$TEAM"
```

To remove a maintainer, you need the assignment ID. This is the `id` field
of the maintainer list. It is not the user or team UUID, which is in
`actor.id`:

```sh
ASSIGNMENT=$(bk maintainer list "$CLUSTER" -o json | jq -r --arg team "$TEAM" '.[] | select(.actor.id == $team) | .id')
bk maintainer delete "$CLUSTER" "$ASSIGNMENT" --yes
```

`bk maintainer delete` asks for confirmation unless you give `--yes`.

## Connect agents to a cluster

`bk agent run` creates an agent token on a cluster. By default,
`bk agent install` also creates one. Without a cluster option, they use
the cluster with the exact name `Default`, or if there is none,
`Default cluster`. To use a different cluster, give its name or UUID:

```sh
bk agent run --cluster-uuid "$CLUSTER" --queue default
```

Without `--queue`, they use the default queue of the cluster. A local
agent can use only a self-hosted queue. `bk agent run` revokes its token
when the agent stops.

## Delete a cluster

The Buildkite API deletes the queues and agent tokens of the cluster with
it. `bk` does not check if the cluster has queues or agents.

The command asks for confirmation. Use `--yes` in scripts:

```sh
bk cluster delete "$CLUSTER" --yes
```

With `--no-input` and without `--yes`, the command fails. If you answer
no to the question, the command does not delete the cluster, writes
`Aborted: canceled` to stderr, and exits with status 130.

## Know the token scopes

A token needs the `read_clusters` scope to list and view clusters and
maintainers. It needs `write_clusters` to create, change, or delete them.
By default, `bk auth login` requests all scopes. See
`bk help auth log-in`.

## See also

- `bk cluster --help` for the flags of each cluster command
- `bk maintainer --help` for cluster maintainers
- `bk help queue` to create and manage queues
- `bk help hosted-queues` for queues that Buildkite runs for you
- `bk help secret` for cluster secrets
