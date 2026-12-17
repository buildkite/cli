package pipeline

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/alecthomas/kong"
	"github.com/buildkite/cli/v3/internal/cli"
	"github.com/buildkite/cli/v3/pkg/cmd/factory"
	"github.com/goccy/go-yaml"
	"github.com/xeipuuv/gojsonschema"
	yamlv3 "gopkg.in/yaml.v3"
)

const schemaURL = "https://raw.githubusercontent.com/buildkite/pipeline-schema/main/schema.json"

// fallbackSchema is a simplified schema used when the online schema cannot be accessed
// It implements the basic structure validation but doesn't include all checks
var fallbackSchema = []byte(`{
	"$schema": "http://json-schema.org/draft-07/schema#",
	"type": "object",
	"properties": {
		"steps": {
			"type": "array",
			"items": {
				"type": ["object", "string"],
				"properties": {
					"label": { "type": "string" },
					"command": { "type": ["string", "array"] },
					"plugins": { "type": ["object", "array"] },
					"agents": { "type": ["object", "array"] },
					"env": { "type": "object" },
					"branches": { "type": ["string", "array"] },
					"if": { "type": "string" },
					"depends_on": { "type": ["null", "string", "array"] }
				}
			}
		},
		"env": { "type": "object" },
		"agents": { "type": ["object", "array"] }
	},
	"required": ["steps"]
}`)

type ValidateCmd struct {
	File []string `help:"Path to the pipeline YAML file(s) to validate" short:"f"`
}

func (c *ValidateCmd) Help() string {
	return `Validate a pipeline YAML file against the Buildkite pipeline schema.

By default, this command looks for a file at .buildkite/pipeline.yaml or .buildkite/pipeline.yml
in the current directory. You can specify different files using the --file flag.

Note: This command does not require an API token since validation is done locally.

Examples:
  # Validate the default pipeline file
  $ bk pipeline validate

  # Validate a specific pipeline file
  $ bk pipeline validate --file path/to/pipeline.yaml

  # Validate multiple pipeline files
  $ bk pipeline validate --file path/to/pipeline1.yaml --file path/to/pipeline2.yaml
`
}

func (c *ValidateCmd) Run(kongCtx *kong.Context, globals cli.GlobalFlags) error {
	f, err := factory.New(factory.WithDebug(globals.EnableDebug()))
	if err != nil {
		return err
	}

	f.SkipConfirm = globals.SkipConfirmation()
	f.NoInput = f.NoInput || globals.DisableInput()
	f.Quiet = f.Quiet || globals.IsQuiet()

	filePaths := c.File
	if len(filePaths) == 0 {
		defaultPath, err := findPipelineFile()
		if err != nil {
			return err
		}
		filePaths = []string{defaultPath}
	}

	var validationErrors []string
	fileCount := len(filePaths)

	fmt.Printf("Validating %d pipeline file(s)...\n\n", fileCount)

	for _, filePath := range filePaths {
		err := validatePipeline(os.Stdout, filePath)
		if err != nil {
			validationErrors = append(validationErrors, fmt.Sprintf("%s: %v", filePath, err))
		}
	}

	if len(validationErrors) > 0 {
		errorCount := len(validationErrors)
		fmt.Printf("\n%d of %d file(s) failed validation.\n", errorCount, fileCount)
		return fmt.Errorf("pipeline validation failed")
	}

	fmt.Println("\nAll pipeline files passed validation successfully!")
	return nil
}

// findPipelineFile attempts to locate a pipeline file in the default locations
func findPipelineFile() (string, error) {
	// Check for pipeline files in various standard locations
	// The order matches the Buildkite agent's lookup order
	paths := []string{
		"buildkite.yml",
		"buildkite.yaml",
		"buildkite.json",
		filepath.Join(".buildkite", "pipeline.yml"),
		filepath.Join(".buildkite", "pipeline.yaml"),
		filepath.Join(".buildkite", "pipeline.json"),
		filepath.Join("buildkite", "pipeline.yml"),
		filepath.Join("buildkite", "pipeline.yaml"),
		filepath.Join("buildkite", "pipeline.json"),
	}

	// Check each path
	for _, path := range paths {
		if fileExists(path) {
			return path, nil
		}
	}

	// If no file found, provide detailed error message
	return "", fmt.Errorf("could not find pipeline file in default locations. Please specify a file with --file or create one in a standard location:\n" +
		"  • .buildkite/pipeline.yml\n" +
		"  • .buildkite/pipeline.yaml\n" +
		"  • buildkite.yml\n" +
		"  • buildkite.yaml")
}

// fileExists checks if a file exists and is not a directory
func fileExists(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	return !info.IsDir()
}

// validatePipeline validates the given pipeline file against the schema
func validatePipeline(w io.Writer, filePath string) error {
	return validatePipelineWithSchema(w, filePath, gojsonschema.NewReferenceLoader(schemaURL))
}

func validatePipelineWithSchema(w io.Writer, filePath string, schemaLoader gojsonschema.JSONLoader) error {
	// Read the pipeline file
	pipelineData, err := os.ReadFile(filePath)
	if err != nil {
		return fmt.Errorf("error reading pipeline file: %w", err)
	}

	// Trim whitespace to handle empty files more gracefully
	if len(strings.TrimSpace(string(pipelineData))) == 0 {
		fmt.Fprintf(w, "❌ Pipeline file is invalid: %s\n\n", filePath)
		fmt.Fprintf(w, "- File is empty\n")
		return fmt.Errorf("empty pipeline file")
	}

	// The goccy decoder can return EOF at an empty document, before the end of the stream.
	decoder := yamlv3.NewDecoder(bytes.NewReader(pipelineData))
	var schema *gojsonschema.Schema
	for document := 1; ; document++ {
		name := filePath
		if document > 1 {
			name = fmt.Sprintf("%s (document %d)", filePath, document)
		}

		var node yamlv3.Node
		if err := decoder.Decode(&node); err != nil {
			if err == io.EOF {
				if schema == nil {
					fmt.Fprintf(w, "❌ Pipeline file is invalid: %s\n\n", filePath)
					fmt.Fprintln(w, "- No pipeline documents found")
					return fmt.Errorf("empty pipeline file")
				}
				fmt.Fprintf(w, "✅ Pipeline file is valid: %s\n", filePath)
				return nil
			}
			fmt.Fprintf(w, "❌ Pipeline file is invalid: %s\n\n", name)
			fmt.Fprintf(w, "- YAML parsing error: %s\n", err.Error())
			fmt.Fprintln(w, "  Hint: Check for syntax errors like improper indentation, missing quotes, or invalid characters.")
			return fmt.Errorf("invalid YAML format: %w", err)
		}

		// Skip implicit empty documents, but still validate explicit null values.
		if len(node.Content) == 0 {
			continue
		}
		root := node.Content[0]
		if root.Kind == yamlv3.ScalarNode && root.ShortTag() == "!!null" && root.Value == "" && root.Style == 0 {
			continue
		}

		// Keep the existing YAML-to-JSON conversion for each document.
		documentData, err := yamlv3.Marshal(&node)
		var jsonData []byte
		if err == nil {
			jsonData, err = yaml.YAMLToJSON(documentData)
		}
		if err != nil {
			fmt.Fprintf(w, "❌ Pipeline file is invalid: %s\n\n", name)
			fmt.Fprintf(w, "- YAML conversion error: %s\n", err.Error())
			return fmt.Errorf("invalid YAML format: %w", err)
		}

		// Reuse the loaded schema for every document in the file.
		if schema == nil {
			schema, err = gojsonschema.NewSchema(schemaLoader)
			if err != nil {
				fmt.Fprintf(w, "⚠️  Warning: Could not access online pipeline schema: %s\n", err.Error())
				fmt.Fprintf(w, "   Using simplified fallback schema for basic validation.\n\n")
				schema, err = gojsonschema.NewSchema(gojsonschema.NewBytesLoader(fallbackSchema))
			}
		}

		if err == nil {
			var result *gojsonschema.Result
			result, err = schema.Validate(gojsonschema.NewBytesLoader(jsonData))
			if err == nil && !result.Valid() {
				fmt.Fprintf(w, "❌ Pipeline file is invalid: %s\n\n", name)
				for _, violation := range result.Errors() {
					fmt.Fprintf(w, "- %s\n", formatValidationError(violation))
				}
				return fmt.Errorf("pipeline validation failed")
			}
		}
		if err != nil {
			fmt.Fprintf(w, "❌ Pipeline file is invalid: %s\n\n", name)
			fmt.Fprintf(w, "- Schema validation error: %s\n", err.Error())
			return fmt.Errorf("schema validation error: %w", err)
		}
	}
}

// formatValidationError formats a validation error for better readability
func formatValidationError(err gojsonschema.ResultError) string {
	field := err.Field()

	if strings.Contains(field, "[") && strings.Contains(field, "]") {
		parts := strings.Split(field, ".")
		for i, part := range parts {
			if strings.Contains(part, "[") {
				index := strings.TrimRight(strings.TrimLeft(part, "["), "]")
				name := strings.Split(part, "[")[0]
				parts[i] = fmt.Sprintf("%s item #%s", name, index)
			}
		}
		field = strings.Join(parts, " > ")
	} else if field != "" {
		field = strings.ReplaceAll(field, ".", " > ")
	}

	message := err.Description()

	// Format the message with the field highlighted
	if field != "" {
		message = fmt.Sprintf("%s: %s", field, message)
	}

	// Include details about what was received vs what was expected if available
	details := err.Details()

	// Add more context about expected values
	var contextParts []string
	if val, ok := details["field"]; ok && val != field {
		contextParts = append(contextParts, fmt.Sprintf("field: %v", val))
	}
	if val, ok := details["expected"]; ok {
		contextParts = append(contextParts, fmt.Sprintf("expected: %v", val))
	}
	if val, ok := details["actual"]; ok {
		contextParts = append(contextParts, fmt.Sprintf("got: %v", val))
	}

	// If we have context parts, add them to the message
	if len(contextParts) > 0 {
		message += fmt.Sprintf(" (%s)", strings.Join(contextParts, ", "))
	}

	// Add a helpful hint based on the error type
	switch err.Type() {
	case "required":
		message += "\n    Hint: This field is required but was not found in your pipeline."
	case "type_error":
		message += "\n    Hint: Check that you're using the correct data type for this field."
	case "enum":
		message += "\n    Hint: The value must be one of the allowed options."
	case "const":
		message += "\n    Hint: This field must have the specific required value."
	case "array_no_items":
		message += "\n    Hint: This array cannot be empty."
	}

	return message
}
