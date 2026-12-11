# Find, create, and manage cluster queues

A cluster queue is a key that connects pipeline steps to the agents of a
cluster. This guide shows how to find queues, create a self-hosted queue,
connect agents to it, change it, pause it, and delete it. For queues whose
agents Buildkite runs for you, read `bk help hosted-queues`. To read one
section, run `bk help queue <section>`.

## Find the queues of a cluster

Each queue command needs the cluster UUID. To find it, read
`bk help cluster`. This guide keeps the cluster UUID in `CLUSTER` and the
queue UUID in `QUEUE`.

```sh
bk queue list "$CLUSTER" -o text
```

The table shows the key, the description, the pause state, and the ID of
each queue. The ID is the queue UUID. The command shows at most 100 queues.
Use `--limit` to show more. To put the UUID of a queue in a variable:

```sh
QUEUE=$(bk queue list "$CLUSTER" -o json | jq -r '.[] | select(.key == "build") | .id')
```

In the JSON output, a hosted queue has `"hosted": true`. A self-hosted
queue does not have the `hosted` field. To list only self-hosted keys:

```sh
bk queue list "$CLUSTER" -o json | jq -r '.[] | select(.hosted | not) | .key'
```

To see all the settings of one queue, including who paused it and why:

```sh
bk queue view "$CLUSTER" "$QUEUE" -o text
```

## Find missing hosted queues

`bk queue recommendations` lists the hosted starter queues that the cluster
does not have yet. It does not create queues. With `-o json`, each item is
the data to create that queue. For more, read
`bk help hosted-queues choose-an-instance-shape`.

```sh
bk queue recommendations "$CLUSTER" -o text
```

## Create a self-hosted queue

Without `--instance-shape`, `bk queue create` makes a self-hosted queue.
Steps use the key to select the queue. The description is optional.

```sh
bk queue create "$CLUSTER" --key build --description "Linux build agents"
```

`--retry-agent-affinity` is optional. It accepts only `prefer-warmest` or
`prefer-different`:

```sh
bk queue create "$CLUSTER" --key deploy --retry-agent-affinity prefer-different
```

A self-hosted queue has no agents until you start agents for it.

## Connect agents to the queue

An agent selects its queue with the tag `queue=<key>`. `bk agent run` and
`bk agent install` create a cluster agent token and write this tag for
you. `--queue` must be the exact key of a self-hosted queue. A hosted queue
does not accept these agents.

```sh
bk agent run --cluster-uuid "$CLUSTER" --queue build
bk agent install --cluster-uuid "$CLUSTER" --queue build
```

Without `--queue`, `bk` uses the default queue of the cluster. If the key
is not correct, `bk` lists the self-hosted keys of the cluster and stops.

Find the agents that have the tag:

```sh
bk agent list --tags queue=build
```

To send steps to the queue, set `queue: build` in the `agents` attribute
of `pipeline.yml`. For an example, read
`bk help hosted-queues send-steps-to-the-queue`.

## Change the queue settings

You can change the description and the retry agent affinity. Give one or
both flags. You cannot change the key with `bk`.

```sh
bk queue update "$CLUSTER" "$QUEUE" --description "Linux build agents"
bk queue update "$CLUSTER" "$QUEUE" --retry-agent-affinity prefer-warmest
```

An empty `--description` does not remove the description. `bk` does not
send it.

## Pause and resume dispatch

Pause the queue to stop Buildkite from giving jobs to its agents. The
queue stays paused until you resume it. There is no duration flag.
`--note` is optional. Use it to tell other people the reason.

```sh
bk queue pause "$CLUSTER" "$QUEUE" --note "Disk full on build agents"
bk queue resume "$CLUSTER" "$QUEUE"
```

Jobs that started before the pause continue to run. New jobs wait until
you resume the queue. `bk queue view` shows
the note, the time of the pause, and who paused the queue. The `Paused`
column of `bk queue list -o text` shows which queues are paused.

To pause one agent and not the full queue, use `bk agent pause`.

## Find jobs on the queue

`bk job list --queue` takes a queue key, not a UUID:

```sh
bk job list --queue build --state scheduled
bk job list --queue build --state running -o json
```

`bk` looks for the key in all the clusters of the organization. The match
ignores uppercase and lowercase. If two clusters have the same key, the
list has jobs from both. This needs the `read_clusters` scope. If no
cluster has the key, `bk` finds jobs whose agent rules contain
`queue=<key>`.

## Delete a queue

The command asks for confirmation. Use `--yes` in scripts. With
`--no-input` and without `--yes`, the command fails and does not delete
the queue.

```sh
bk queue delete "$CLUSTER" "$QUEUE"
bk queue delete "$CLUSTER" "$QUEUE" --yes
```

`bk` does not examine the queue before it deletes it. If Buildkite does
not let you delete the queue, `bk` shows the error from the API. Before
you delete a queue, move the steps that use its key to a different queue.

## See also

- `bk queue --help` for the flags of each queue command
- `bk help cluster` for clusters and their UUIDs
- `bk help hosted-queues` for queues that Buildkite runs for you
- `bk agent --help` for agent commands
