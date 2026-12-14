# Run, find, pause, and stop agents

A Buildkite agent runs the jobs of your builds. This guide shows how to run
an agent on your computer, install one, find agents, and pause or stop
them. To read one section, run `bk help agent <section>`.

## Choose the cluster and the queue

`bk agent run` and `bk agent install` connect the agent to one queue of one
cluster. They find the cluster and the queue before they download the agent
or create a token. If a cluster name or a queue key does not match, they
list the possible values and stop.

Without a cluster flag, `bk` uses the cluster with the exact name
`Default`. If there is none, it uses the cluster with the exact name
`Default cluster`, which is the name of the first cluster of a new
organization. To use a different cluster, give `--cluster-name` with an
exact name, or `--cluster-uuid`. You cannot use both flags.

Without `--queue`, `bk` uses the default queue of the cluster. This queue
can have a key other than `default`. If the cluster has no default queue,
use `--queue` with the exact key of the queue:

```sh
bk agent run --cluster-name "My cluster" --queue deploy
```

The queue must be self-hosted. A hosted queue does not accept agents that
you run. To create a self-hosted queue, run
`bk help queue create-a-self-hosted-queue`.

## Run an agent for a short time

`bk agent run` starts a temporary agent in the current terminal:

```sh
bk agent run
bk agent run --version 3.112.0 --queue deploy
```

The command does these steps:

1. It finds the cluster and the queue.
2. It makes a temporary directory with a name that starts with
   `bk-agent-run-` in the temporary directory of your system.
3. It downloads the agent from the GitHub releases of `buildkite/agent`.
   It checks the SHA-256 checksum, then puts `buildkite-agent` in the
   temporary directory. The default version is the latest release. The
   archive goes in a different temporary file, which `bk` deletes.
4. It creates an agent token in the cluster.
5. It writes `buildkite-agent.cfg` in the temporary directory. The file
   has the token, the queue tag, and a `builds` directory for jobs.
6. It starts `buildkite-agent start` with that file. The agent uses your
   terminal for input and output.

Press Ctrl-C to stop the agent. When the agent stops, `bk` revokes the
token and deletes the temporary directory, which includes the builds. If
`bk` cannot revoke the token in 30 seconds, it shows a command that revokes
it.

`bk` sends SIGTERM to the agent each time that `bk` gets SIGTERM. When `bk`
gets SIGHUP, it sends SIGTERM to the agent one time.

After the agent starts, a signal makes `bk` exit with status 0. If the
agent stops with an error and `bk` did not get a signal, the exit status is
not 0. Ctrl-C during the download stops `bk` at once and can leave the
temporary directory.

## Install an agent

`bk agent install` puts the agent on your computer for a longer time. It
does not start the agent:

```sh
bk agent install
bk agent install --version 3.112.0 --queue deploy
```

The command downloads the agent from the GitHub releases of
`buildkite/agent`, and checks the SHA-256 checksum. Then it writes these
files on Linux and macOS:

- The binary, in `~/.buildkite-agent/bin`. Use `--dest` to change it.
- A new agent token, in the cluster.
- The config file `~/.buildkite-agent/buildkite-agent.cfg`. Use
  `--config-path` to change it. The file has the token, the build path,
  and the queue tag. A new file gets mode 0600.

The builds go in `~/.buildkite-agent/builds`. For a config file in
`/etc/buildkite-agent/` on Linux, they go in
`/var/lib/buildkite-agent/builds`. Use `--build-path` to change it. On
Windows, the default directory for all of these files is
`%LOCALAPPDATA%\Buildkite`.

`bk` does not add the binary to your `PATH`. If `buildkite-agent` is in
your `PATH`, `bk` runs it with `--version`. If it is a different file, `bk`
shows a warning.

If the config file exists, the command stops before it downloads the
agent. Use `--force` to replace the file. `bk` writes a new file, so the
other settings in the old file are lost. `bk` does not revoke the token in
the old file.

To install only the binary, without a token or a config file, use
`--no-token`. You cannot use `--queue` with `--no-token`:

```sh
bk agent install --no-token --dest ~/.local/bin
```

Start the installed agent:

```sh
~/.buildkite-agent/bin/buildkite-agent start --config ~/.buildkite-agent/buildkite-agent.cfg
```

## Find an agent ID

The pause, resume, stop, and view commands need the ID of the agent. Get
it from the `id` field of the agent list:

```sh
bk agent list --hostname my-server-01 -o json | jq -r '.[].id'
```

The list shows up to 100 agents. Use `--limit` to change this number. The
API filters `--name`, `--hostname`, and `--version`. `bk` filters
`--state` and `--tags` after it gets each page:

```sh
bk agent list --state paused -o text
bk agent list --tags queue=deploy --tags os=linux -o text
```

The state `running` means that the agent has a job. `paused` means that
the agent is paused. A paused agent with a job matches both states.
`idle` means that the agent has no job and is not paused. A tag must match
the `key=value` text of the agent exactly. An agent must match all the
tags.

Show one agent. Add `--web` to open it in a browser:

```sh
bk agent view 0198d108-a532-4a62-9bd7-b2e744bf5c45 -o text
```

`bk agent view` and `bk agent stop` also accept `my-org/ID` or the
Buildkite URL of the agent.

## Pause and resume an agent

Pause an agent to stop new jobs on it, for example during maintenance.
The job that is running continues. Add a note to tell other people the
reason:

```sh
bk agent pause 0198d108-a532-4a62-9bd7-b2e744bf5c45 --note "Disk upgrade" --timeout-in-minutes 60
```

The agent resumes after the timeout. The default timeout is 5 minutes.
`bk` accepts from 1 to 1440 minutes. Resume the agent before the timeout:

```sh
bk agent resume 0198d108-a532-4a62-9bd7-b2e744bf5c45
```

These two commands accept only the agent ID. They use the current
organization.

## Stop agents

Stop an agent. Without `--force`, the agent takes no new jobs and stops
after its current job. With `--force`, Buildkite cancels the current job
and its build:

```sh
bk agent stop 0198d108-a532-4a62-9bd7-b2e744bf5c45
bk agent stop 0198d108-a532-4a62-9bd7-b2e744bf5c45 --force
```

The command does not ask for confirmation. `--force` applies to all the
agents in the command.

To stop many agents, give more IDs, or send one ID on each line of stdin.
When you give IDs as arguments, `bk` does not read stdin. When you give
no IDs and stdin is not a terminal, `bk` reads the IDs from stdin:

```sh
bk agent list --tags queue=old -o json | jq -r '.[].id' | bk agent stop
```

`bk` sends 5 requests at the same time. Use `--limit` to change this
number. If one agent does not stop, `bk` shows the error, continues with
the other agents, and exits with a status that is not 0.

## See also

- `bk agent --help` for the flags of each command
- `bk help queue` to create and manage queues
- `bk help cluster` to find clusters
- `bk help hosted-queues` for queues whose agents Buildkite runs
