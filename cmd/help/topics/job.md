# Find, inspect, and control jobs

A job is one run of a step in a build. This guide shows how to find jobs
across builds, read their environment, find flaky tests, change the order
in which jobs start, cancel or unblock one job, and connect to a running
hosted job. For all flags, run `bk job --help`. To read one section, run
`bk help job <section>`.

To read logs and retry the failed jobs of one build, run
`bk help build read-the-log-of-a-job` and `bk help build retry-failed-jobs`.

## Find jobs

Each job command needs the UUID of the job. `bk job list` shows jobs and
their UUIDs. When you know the build, give it. Then `bk` gets the jobs of
that build only, which is fast:

```sh
bk job list --pipeline my-pipeline --build 429 --state failed -o json
bk job list --pipeline my-pipeline --build 429 --step-key test
```

`--step-key` and `--group-key` need `--build`. With `--build`, `bk` finds
the pipeline in the same way as the build commands. Run
`bk help build know-which-pipeline-bk-uses`.

Without `--build`, `bk` looks at the jobs of the latest 200 builds. It uses
the builds of the organization, or of the pipeline that you give with
`--pipeline`. `--since` and `--until` limit these builds by the time they
were created. Both take a time back from now, such as `1h`. To look at more
builds, add `--no-limit`:

```sh
bk job list --since 1h --state failed
bk job list --pipeline my-pipeline --duration ">10m" --no-limit
```

`--queue` finds the jobs of a queue in all clusters, and the server
filters them by `--state`. `bk` filters `passed`, `failed`, and
`--duration` itself. Then it looks at 2000 jobs at most, unless you add
`--no-limit`. This is the fast way to see what a queue runs:

```sh
bk job list --queue linux-large --state running
bk job list --queue linux-large --state scheduled -o json
```

`--duration` takes `>`, `<`, `>=`, or `<=` and a time such as `10m`. A
time without an operator finds the jobs that ran at least that long, the
same as `>=`. `--order-by duration`
puts the longest jobs first. `bk` shows 100 jobs by
default. Use `--limit` to change that, up to 5000.

## Read the environment of a job

`bk job environment` shows the environment variables of a job. Your token
needs the `read_job_env` scope. The values can contain secrets, and `bk`
does not hide them. Do not put the output in CI logs or shared files, and
check it before you give it to an LLM:

```sh
bk job environment 0190046e-e199-453b-a302-a21a4d649d31 --json | jq -r '.env.BUILDKITE_BRANCH'
```

## Find flaky tests in a failed job

`bk job flaky-tests` lists the tests that failed in a job and that Test
Engine labels flaky now. Your token needs the `read_builds` and
`read_suites` scopes:

```sh
bk job flaky-tests 0190046e-e199-453b-a302-a21a4d649d31 --text
```

A label does not prove that a flaky test caused the failure. An empty list
does not prove that no test is flaky, because Test Engine can have missing
data. Test Engine matches tests to the job by the `build.job_id` tag, which
the collectors set from `BUILDKITE_JOB_ID`.

## Change the order in which jobs start

Each job has a priority, which is 0 by default. When an agent is free, it
gets the waiting job with the highest priority first. Give a job a higher
number to start it before other jobs on the same queue:

```sh
bk job reprioritize 0190046e-e199-453b-a302-a21a4d649d31 10
```

Priority does not stop jobs that run already. A cluster can let only its
maintainers change the priority of its jobs.

## Cancel or unblock one job

`bk job cancel` cancels one job. The other jobs of the build continue. The
command asks for confirmation. Use `--yes` in scripts:

```sh
bk job cancel 0190046e-e199-453b-a302-a21a4d649d31 --yes
```

A running job shows `canceling` until its agent stops it. To cancel the
whole build, use `bk build cancel`.

`bk job unblock` continues a block step. If the step has fields, give
their values as a JSON object with `--data` or on stdin:

```sh
bk job unblock 0190046e-e199-453b-a302-a21a4d649d31 --data '{"release-name": "1.2"}'
bk job unblock 0190046e-e199-453b-a302-a21a4d649d31 < fields.json
```

When the job is unblocked already, `bk` says so and exits with status 0.

## Connect to a running hosted job

On Buildkite hosted agents, you can connect to a job while it runs. This
helps when a job fails only on CI. `bk job ssh` opens a shell on the agent:

```sh
bk job ssh 0190046e-e199-453b-a302-a21a4d649d31
```

For a hosted macOS job, `bk job vnc` opens your VNC client on the screen of
the agent. It stops when you close the client:

```sh
bk job vnc 0190046e-e199-453b-a302-a21a4d649d31
```

Both commands work only on hosted jobs that run. To set up hosted agents,
run `bk help hosted-queues`.

## See also

- `bk job --help` for the flags of each command
- `bk help build` to start, follow, and fix builds
- `bk help output` to read job logs as an agent
