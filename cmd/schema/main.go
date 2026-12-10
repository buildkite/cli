// Command schema downloads the Buildkite GraphQL schema to schema.graphql.
// Run it from the repository root with BUILDKITE_GRAPHQL_TOKEN set.
package main

import (
	"context"
	"fmt"
	"net/http"
	"os"

	"github.com/suessflorian/gqlfetch"
)

func main() {
	const schemaFile = "schema.graphql"

	token := os.Getenv("BUILDKITE_GRAPHQL_TOKEN")
	if token == "" {
		fmt.Fprintln(os.Stderr, "BUILDKITE_GRAPHQL_TOKEN must be set")
		os.Exit(1)
	}
	headers := http.Header{"Authorization": []string{"Bearer " + token}}

	schema, err := gqlfetch.BuildClientSchemaWithHeaders(context.Background(), "https://graphql.buildkite.com/v1", headers, false)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := os.WriteFile(schemaFile, []byte(schema), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("Schema written to %s\n", schemaFile)
}
