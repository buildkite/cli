# Store and use cluster secrets

A Buildkite secret is a value, such as an API key, that belongs to a
cluster. Jobs on the agents of that cluster can read it. This guide shows
how to create a secret safely, limit which builds can read it, change it,
and move secrets from GitHub Actions. To read one section, run
`bk help secret <section>`.

## Find the cluster UUID

Each secret command needs the UUID of the cluster. Get it from the `id`
field of the cluster list:

```sh
CLUSTER=$(bk cluster list -o json | jq -r '.[] | select(.name == "Default cluster") | .id')
```

## Create a secret

Do not put the value on the command line, because your shell history and
the process list can show it. Without a value, `bk` asks for it and hides
what you type:

```sh
bk secret create --cluster-uuid "$CLUSTER" --key DEPLOY_TOKEN
```

In a script, read the value from a file, or from stdin with
`--value-file -`. `bk` stores the content without changes, including the
last newline:

```sh
bk secret create --cluster-uuid "$CLUSTER" --key DEPLOY_TOKEN --value-file ./token.txt
bk secret create --no-input --cluster-uuid "$CLUSTER" --key DEPLOY_TOKEN --value-file - < ./token.txt
```

With `--no-input`, a command that needs a value that you did not give
fails and does not prompt.

## Limit which builds can read a secret

Without a policy, every job in the cluster can read the secret. A policy is
YAML. It contains rules, and a build can read the secret if it matches all
the conditions of one rule. This policy lets only builds of `deploy` on
`main` read the secret:

```yaml
- pipeline_slug: "deploy"
  build_branch: "main"
```

Give the policy when you create or update the secret:

```sh
bk secret create --cluster-uuid "$CLUSTER" --key DEPLOY_TOKEN --value-file ./token.txt --policy "$(cat policy.yml)"
```

Other conditions include `build_creator`, `build_creator_team`, and
`cluster_queue_key`. Buildkite sets `pipeline_id`, `build_source`, and
`cluster_queue_id` itself, so they are safer than conditions such as
`pipeline_slug` and `build_branch`. The Buildkite documentation for access
policies lists all of them.

## Find and change a secret

List the secrets of a cluster. `bk` does not show secret values:

```sh
bk secret list --cluster-uuid "$CLUSTER" -o text
```

The update and delete commands need the ID of the secret. Get it from the
`id` field of the list:

```sh
SECRET=$(bk secret list --cluster-uuid "$CLUSTER" -o json | jq -r '.[] | select(.key == "DEPLOY_TOKEN") | .id')
```

Change the description or the policy. Add `--update-value` to change the
value. `bk` asks for the new value and hides what you type:

```sh
bk secret update --cluster-uuid "$CLUSTER" --secret-id "$SECRET" --policy "$(cat policy.yml)"
bk secret update --cluster-uuid "$CLUSTER" --secret-id "$SECRET" --update-value
```

Delete a secret. The command asks for confirmation. Use `--yes` in
scripts:

```sh
bk secret delete --cluster-uuid "$CLUSTER" --secret-id "$SECRET" --yes
```

## Move secrets from GitHub Actions

GitHub does not let anyone read the values of Actions secrets. So `bk`
writes a workflow for your repository that sends the values from GitHub
Actions to Buildkite. The values do not go through `bk` or your computer.

In the GitHub repository, prepare the workflow. Select secrets by name or
by pattern:

```sh
bk secret migrate github-actions prepare --match "DEPLOY_*" --secret API_KEY --output .github/workflows/migrate-buildkite-secrets.yml
```

Review the workflow, then commit it to the default branch without changes.
Then run it:

```sh
bk secret migrate github-actions run --workflow .github/workflows/migrate-buildkite-secrets.yml
```

This needs `gh` with a login to the repository, and a Buildkite token with
`read_pipelines`, `read_secrets_details`, and `write_secrets`. It moves at
most 40 secrets at a time, and it does not replace secrets that exist in
Buildkite. By default, only the pipeline of the repository can read the
new secrets.

## See also

- `bk secret --help` for the flags of each command
- `bk help hosted-queues find-the-cluster` to find the cluster
