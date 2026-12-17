# Call the REST and GraphQL APIs with bk api

`bk api` sends a request to the Buildkite API with your login and writes
the response. This guide shows how `bk` finds the URL and the method, how
to send fields and a body, and how to filter the response and get all
pages. It also shows GraphQL queries, inviting users with a mutation, and
errors. For all flags, run `bk api --help`. To read one section, run
`bk help api <section>`.

## Give the endpoint

A path without `/v2` is a path in the current organization. `bk` adds
`v2/organizations/<org>` before it. The first slash is optional:

```sh
bk api /pipelines
bk api /pipelines/my-pipeline/builds/42
```

A path that starts with `/suites` goes to the Test Engine API, at
`v2/analytics/organizations/<org>`. `--analytics` does the same for other
paths of the organization. A path that starts with `/v2` is a path from the API root, and `bk`
does not add the organization:

```sh
bk api /suites
bk api /v2/user
bk api /v2/access-token
```

`bk` replaces `{org}` in the endpoint with the organization slug. A
query string in the endpoint stays in the request:

```sh
bk api "/v2/organizations/{org}/pipelines?per_page=100"
```

A full URL, such as a `url` value from an earlier response, must use the
host of the REST API. `bk` sends your token with each request, so it does
not send a request to a different host. The endpoint `graphql` sends a
GraphQL request. See `bk help api send-a-graphql-query`.

## Choose the method

Without `-X`, `bk` uses `GET`. When you give fields, `--data`, or
`--input`, it uses `POST`. Use `-X` to select a different method. The case
of the method does not matter:

```sh
bk api /pipelines/my-pipeline -X DELETE
bk api /clusters/CLUSTER_UUID -X PUT --data '{"name": "My cluster"}'
```

To send fields in the query string of a `GET` request, add `-X GET`. Without
it, the fields make the method `POST`, unless you give `--paginate`:

```sh
bk api /builds -X GET -f state=running -f branch=main
```

## Send fields

A field is `key=value`. `-f` always sends a string. `-F` changes `true`,
`false`, and `null` to JSON values, and integers to numbers. Other values,
such as `1.5`, stay strings. In a `-F` value, `bk` replaces `{org}` with the
organization slug:

```sh
bk api /pipelines/my-pipeline/builds -f commit=HEAD -f branch=main -F clean_checkout=true
```

`-F key=@file` sends the content of a file as a string. `-F key=@-` reads
stdin. `bk` does not replace `{org}` in the content of a file.

Keys can nest. `key[sub]=value` sets a field of an object.
`key[]=value` adds an item to an array, and `key[]` alone sends an empty
array. `key[][sub]=value` adds a field to the last object of an array.
When that object has the field already, `bk` starts a new object:

```sh
bk api /pipelines/my-pipeline/builds -f commit=HEAD -f branch=main -f env[DEPLOY]=true -f meta_data[ticket]=123
```

For example, `-F "ids[]=1" -F "ids[]=2" -f "steps[][label]=Test"
-f "steps[][label]=Deploy"` sends `{"ids": [1, 2], "steps": [{"label":
"Test"}, {"label": "Deploy"}]}`. For one array, use only `-f` or only `-F`.

For a `GET` request, and with `--input`, `bk` puts the fields in the query
string. Arrays become `key[]=value`, and objects become `key[sub]=value`.
The query string cannot hold a deeper level. For other requests, `bk` sends
the fields as a JSON body.

## Send a request body

`--data` sends a string as the body. `--input` sends the content of a file.
Both read stdin when the value is `-`. `bk` sends the body without changes
and sets `Content-Type: application/json`:

```sh
bk api /pipelines --data '{"name": "My pipeline", "repository": "git@github.com:acme/app.git"}'
bk api /pipelines --input pipeline.json
bk api /pipelines --data - < pipeline.json
```

You cannot use fields with `--data`. With `--input`, fields go in the query
string. Only one of `--data`, `--input`, and a field can read stdin.

## Add headers and show the response headers

`-H` adds a request header in the form `Key: Value`. You can use it more
than once. A header that you give replaces the same header from `bk`, such
as `Accept`:

```sh
bk api /pipelines -H "X-Request-Id: 123"
```

`-i` writes the status line and the response headers before the body.
`--silent` does not write the body:

```sh
bk api /v2/user -i
```

## Filter the response with jq

`--jq` runs a jq expression on the response. You do not need the `jq`
command. `bk` writes each result on its own line. It writes strings without
quotes, as `jq -r` does. It writes other values as compact JSON:

```sh
bk api /pipelines --jq '.[].slug'
bk api /pipelines/my-pipeline/builds/42 --jq '.jobs[].state'
```

`--jq` needs a JSON response. Without `--jq`, `bk` writes the body without
changes. When stdout is a terminal, `bk` indents the JSON.

## Get all pages

`--paginate` follows the `rel="next"` URL in the `Link` header of each REST
response. It stops when a response has no next URL. It works only with
`GET`. Without `-X`, `--paginate` keeps the method `GET` and sends the
fields in the query string. Put `per_page` in the endpoint or in a field to
get fewer and larger pages:

```sh
bk api "/pipelines?per_page=100" --paginate --jq '.[].slug'
bk api /builds -f per_page=100 -f state=failed --paginate
```

When each page is a JSON array, `bk` writes one array with the items of all
pages. `bk` does not merge other pages. When stdout is not a terminal, it
writes each of them on one line, so the output is JSON Lines.

`--jq` runs on each page. `--slurp` writes one JSON array that holds each
page as one item. You cannot use `--slurp` with `--jq` or `-i`. With `-i`,
`bk` writes each page after its headers and does not merge the arrays.

## Send a GraphQL query

The endpoint `graphql` sends a `POST` request to the GraphQL API. The
`query` field holds the query. The other fields are variables, and
`operationName` selects one operation. When the query has more than one
operation and you do not give `operationName`, the first one runs:

```sh
bk api graphql -f query='query { viewer { user { name } } }'
```

Keep a long query in a file. `-F query=@file` reads it. Use `-F` for the
variables, so that `bk` replaces `{org}` and changes numbers:

```sh
cat > pipelines.graphql <<'EOF'
query($org: ID!, $endCursor: String) {
  organization(slug: $org) {
    pipelines(first: 100, after: $endCursor) {
      pageInfo { hasNextPage endCursor }
      edges { node { slug } }
    }
  }
}
EOF
bk api graphql -F query=@pipelines.graphql -F org={org} --paginate --jq '.data.organization.pipelines.edges[].node.slug'
```

With `--paginate`, the query must declare `$endCursor` and select
`pageInfo { hasNextPage endCursor }`. `bk` uses the first `pageInfo` in the
response. So select it before other connections. For each next request,
`bk` sets the `endCursor` variable from the page before. It stops when
`hasNextPage` is false. `bk` does not merge GraphQL pages. When stdout is
not a terminal, it writes each page on one line. Use `--jq` to get the
items of each page, or `--slurp` to get one array of pages.

To send the full request body, use `--data` or `--input` without fields.
Then `--paginate` does not work.

## Invite users to an organization

To send organization invitations from the terminal, use `bk user invite`:

```sh
bk user invite alice@example.com bob@example.com
```

You can also send invitations directly with `bk api graphql`. That lets you
pass optional fields from `OrganizationInvitationCreateInput`, such as
`role` or `teams`. First get the GraphQL ID of the organization, then run
the `organizationInvitationCreate` mutation:

```sh
org_id=$(bk api /v2/organizations/{org} --jq '.graphql_id')
cat > invite.graphql <<'EOF'
mutation($org: ID!, $emails: [String!]!) {
  organizationInvitationCreate(input: { organizationID: $org, emails: $emails }) {
    invitationEdges {
      node { uuid email state }
    }
  }
}
EOF
bk api graphql -F query=@invite.graphql -f org="$org_id" -f "emails[]=alice@example.com" -f "emails[]=bob@example.com"
```

Both commands need an organization administrator token with GraphQL access.
`bk user invite` and the `/v2/organizations/{org}` lookup also need the
`read_organizations` scope.

## Handle errors

When the API returns an HTTP status of 400 or more, `bk api` writes the
error body to stdout. It writes a summary to stderr and exits with
status 1. The summary has the status, the message from the API if there
is one, the method, and the URL:

```sh
bk api /pipelines/my-pipeline > pipeline.json || exit 1
```

A GraphQL response that has `errors` is also a failure, even with HTTP
status 200. `bk` writes the full response to stdout and exits with status 1.
Check the exit status before you use stdout.

To see each request and response, add `--debug`. `bk` writes them to
stderr. It hides the token, but bodies can contain secrets:

```sh
bk api /v2/user --debug
```

## Know which token and organization bk uses

`bk api` uses the selected organization. To use a different organization
for one command, add `--org`. `bk` puts its slug in the paths and uses the
token for it:

```sh
bk --org my-other-org api /pipelines --jq '.[].slug'
```

`BUILDKITE_API_TOKEN` has priority over the stored token of the
organization. To see the order of all sources, run
`bk help auth work-with-more-than-one-organization`.

`bk` sends REST requests to `BUILDKITE_REST_API_ENDPOINT` and GraphQL
requests to `BUILDKITE_GRAPHQL_ENDPOINT`. Each one has its own default.
If you change one, the other does not change.

## See also

- `bk api --help` for all flags and more examples
- `bk help output call-the-api-directly` for a short introduction
- `bk help auth use-a-token-in-ci-and-scripts` to use a token in CI
- `bk help config other-environment-variables` for the default URLs
