# Create and use hosted queues

A hosted queue is a cluster queue whose agents Buildkite runs for you. You
create the queue, then send pipeline steps to it by its key. You do not
install, scale, or update agents for a hosted queue.

This guide uses two shell variables for values that are different in each
organization. `CLUSTER` holds the cluster UUID and `QUEUE` holds the queue
UUID. To read one section, run `bk help hosted-queues <section>`.

## Find the cluster

Each queue belongs to one cluster. Most commands in this guide need the
cluster UUID.

```sh
bk cluster list
```

The command prints JSON, unless your config or `BUILDKITE_OUTPUT_FORMAT`
sets a different output format.
The `id` field of each cluster is its UUID. To put the UUID in a variable:

```sh
CLUSTER=$(bk cluster list -o json | jq -r '.[] | select(.name == "Default cluster") | .id')
```

## Choose an instance shape

New organizations start with hosted queues in the default cluster, for
example `linux-small`. If one of them is applicable, go to
`bk help hosted-queues send-steps-to-the-queue`.

The instance shape sets the operating system, the CPU architecture, and the
machine size, for example `linux-arm64-2x4`. Get the shapes that are
available for your cluster from the recommendations. Set `CLUSTER` first,
as shown in `bk help hosted-queues find-the-cluster`.

```sh
bk queue recommendations "$CLUSTER"
```

Each recommendation has a queue key, an instance shape and, for macOS, a
macOS version and an Xcode version. To show them as a table, add `-o text`.
The list shows only hosted starter queues that the cluster does not have
yet. It is not a list of all instance shapes. An empty list means that the
cluster already has all the recommended queues.

This command needs the `read_clusters` scope and permission to manage the
cluster.

## Create the queue

Give the queue a key. Pipeline steps use the key to select the queue. A key
can contain only letters, numbers, hyphens, and underscores. Set `CLUSTER`
first, as shown in `bk help hosted-queues find-the-cluster`.

```sh
bk queue create "$CLUSTER" --key linux-arm64 --instance-shape linux-arm64-2x4
```

For a macOS queue, also set the macOS version. Set the Xcode version if your
builds need a specific version.

```sh
bk queue create "$CLUSTER" --key macos --instance-shape macos-arm64-m4-6x28 --macos-version SEQUOIA --xcode-version 16.4
```

If you do not set `--instance-shape`, the command creates a self-hosted
queue. A self-hosted queue gets no agents until you start your own agents.
`--macos-version` and `--xcode-version` are errors without
`--instance-shape`.

You cannot change the instance shape of a queue with `bk`. To change the
size, use the Settings page of the queue in Buildkite. You cannot change the
machine type or the architecture of a queue. To use a different one, create
a new queue and move your steps to its key.

## Send steps to the queue

In `pipeline.yml`, set the queue key in the `agents` attribute of a step, or
at the top level for all steps:

```yaml
agents:
  queue: linux-arm64

steps:
  - label: ":go: Test"
    command: go test ./...
```

Validate the file before you push it:

```sh
bk pipeline validate
```

## Find jobs on the queue

List the jobs that are running on the queue:

```sh
bk job list --queue linux-arm64 --state running
```

To connect to a running hosted job, you need the job UUID. Get it from the
`id` field of each job in the JSON output. `-o json` keeps the output JSON
when your config sets a different format:

```sh
bk job list --queue linux-arm64 --state running -o json
```

Then open a shell on the agent. For a macOS job, you can also connect a VNC
client:

```sh
bk job ssh 0190046e-e199-453b-a302-a21a4d649d31
bk job vnc 0190046e-e199-453b-a302-a21a4d649d31
```

## Find the queue UUID

Each queue command after `create` needs the cluster UUID and the queue UUID.
Set `CLUSTER` first, as shown in `bk help hosted-queues find-the-cluster`.
The `id` field of each queue in the queue list is its UUID:

```sh
bk queue list "$CLUSTER"
QUEUE=$(bk queue list "$CLUSTER" -o json | jq -r '.[] | select(.key == "linux-arm64") | .id')
```

## Pause and resume the queue

Pause the queue to stop new jobs from starting, for example during an
incident. Jobs that started before the pause continue to run. New jobs wait
until you resume the queue. Add a note so that other people know the reason.
Buildkite shows the note on the queue page and on the builds that wait. Set
`CLUSTER` and `QUEUE` first, as shown in
`bk help hosted-queues find-the-queue-uuid`.

```sh
bk queue pause "$CLUSTER" "$QUEUE" --note "Investigating failed builds"
bk queue resume "$CLUSTER" "$QUEUE"
```

## Delete the queue

Delete the queue when no pipeline uses its key. The command asks for
confirmation. Use `--yes` in scripts. Set `CLUSTER` and `QUEUE` first, as
shown in `bk help hosted-queues find-the-queue-uuid`.

```sh
bk queue delete "$CLUSTER" "$QUEUE" --yes
```

## See also

- `bk queue --help` for the flags of each queue command
- `bk cluster --help` for cluster commands
- `bk job ssh --help` and `bk job vnc --help` to connect to hosted jobs
