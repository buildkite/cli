package graphql

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"
)

// TestOperationsMatchSchema checks every .graphql file in the repository
// against schema.graphql, so a field or argument the API does not have fails
// here instead of at run time.
func TestOperationsMatchSchema(t *testing.T) {
	root := filepath.Join("..", "..")
	schemaSource, err := os.ReadFile(filepath.Join(root, "schema.graphql"))
	if err != nil {
		t.Fatal(err)
	}
	schema, gqlErr := gqlparser.LoadSchema(&ast.Source{Name: "schema.graphql", Input: string(schemaSource)})
	if gqlErr != nil {
		t.Fatalf("load schema: %v", gqlErr)
	}

	var files int
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && strings.HasPrefix(d.Name(), ".") && path != root {
			return filepath.SkipDir
		}
		if d.IsDir() || filepath.Ext(path) != ".graphql" || d.Name() == "schema.graphql" {
			return nil
		}
		files++

		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		doc, errs := gqlparser.LoadQueryWithRules(schema, string(source), nil)
		if errs != nil {
			t.Errorf("%s: %v", rel, errs)
			return nil
		}
		if len(doc.Operations) != 1 || doc.Operations[0].Name == "" {
			t.Errorf("%s: want one named operation, got %d", rel, len(doc.Operations))
			return nil
		}
		if m := operationName.FindStringSubmatch(string(source)); m == nil || m[1] != doc.Operations[0].Name {
			t.Errorf("%s: client would send operation name %v, want %q", rel, m, doc.Operations[0].Name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files == 0 {
		t.Fatal("found no .graphql files")
	}
}
