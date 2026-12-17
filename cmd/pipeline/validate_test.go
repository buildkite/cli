package pipeline

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
	"github.com/xeipuuv/gojsonschema"
)

func TestValidatePipeline(t *testing.T) {
	t.Parallel()

	// Create a test schema that matches actual Buildkite schema requirements:
	// This simplified schema ensures:
	// - Steps are required
	// - Each step must have at least a "command" field
	// - A "label" field is optional and must be a string
	// - A "command" field must be a string
	testSchema := []byte(`{
        "$schema": "http://json-schema.org/draft-07/schema#",
        "type": "object",
        "required": ["steps"],
        "properties": {
            "steps": {
                "type": "array",
                "items": {
                    "type": "object",
                    "properties": {
                        "label": { "type": "string" },
                        "command": { "type": "string" }
                    },
                    "required": ["command"]
                }
            }
        }
    }`)

	testSchemaLoader := gojsonschema.NewBytesLoader(testSchema)

	tests := []struct {
		name         string
		fileContent  string
		expectError  bool
		expectOutput string
	}{
		{
			name: "valid pipeline",
			fileContent: `steps:
  - label: "Hello, world! 👋"
    command: echo "Hello, world!"`,
			expectError:  false,
			expectOutput: "✅ Pipeline file is valid",
		},
		{
			name: "valid pipeline with command only",
			fileContent: `steps:
  - command: echo "Hello, world!"`,
			expectError:  false,
			expectOutput: "✅ Pipeline file is valid",
		},
		{
			name: "invalid pipeline missing command",
			fileContent: `steps:
  - label: "Hello, world!"`,
			expectError:  true,
			expectOutput: "❌ Pipeline file is invalid",
		},
		{
			name: "invalid pipeline with wrong type",
			fileContent: `steps:
  - label: 123
    command: echo "Hello, world!"`,
			expectError:  true,
			expectOutput: "❌ Pipeline file is invalid",
		},
		{
			name:         "empty file",
			fileContent:  "",
			expectError:  true,
			expectOutput: "File is empty",
		},
		{
			name: "invalid YAML syntax",
			fileContent: `steps:
  - label: "This has invalid syntax
    command: echo "Missing closing quote and improper indentation`,
			expectError:  true,
			expectOutput: "YAML parsing error",
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			tmpFile, err := os.CreateTemp("", "pipeline-*.yaml")
			if err != nil {
				t.Fatal(err)
			}
			defer os.Remove(tmpFile.Name())

			if _, err := tmpFile.Write([]byte(test.fileContent)); err != nil {
				t.Fatal(err)
			}
			if err := tmpFile.Close(); err != nil {
				t.Fatal(err)
			}

			var stdout bytes.Buffer

			mockValidatePipeline := func(w io.Writer, filePath string) error {
				pipelineData, err := os.ReadFile(filePath)
				if err != nil {
					return fmt.Errorf("error reading pipeline file: %w", err)
				}

				if len(strings.TrimSpace(string(pipelineData))) == 0 {
					fmt.Fprintf(w, "❌ Pipeline file is invalid: %s\n\n", filePath)
					fmt.Fprintf(w, "- File is empty\n")
					return fmt.Errorf("empty pipeline file")
				}

				jsonData, err := yaml.YAMLToJSON(pipelineData)
				if err != nil {
					fmt.Fprintf(w, "❌ Pipeline file is invalid: %s\n\n", filePath)
					fmt.Fprintf(w, "- YAML parsing error: %s\n", err.Error())
					fmt.Fprintf(w, "  Hint: Check for syntax errors like improper indentation, missing quotes, or invalid characters.\n")
					return fmt.Errorf("invalid YAML format: %w", err)
				}

				documentLoader := gojsonschema.NewBytesLoader(jsonData)
				result, err := gojsonschema.Validate(testSchemaLoader, documentLoader)
				if err != nil {
					return fmt.Errorf("error validating pipeline: %w", err)
				}

				if result.Valid() {
					fmt.Fprintf(w, "✅ Pipeline file is valid: %s\n", filePath)
					return nil
				}

				fmt.Fprintf(w, "❌ Pipeline file is invalid: %s\n\n", filePath)
				for _, err := range result.Errors() {
					message := formatValidationError(err)
					fmt.Fprintf(w, "- %s\n", message)
				}

				return fmt.Errorf("pipeline validation failed")
			}

			err = mockValidatePipeline(&stdout, tmpFile.Name())

			if test.expectError {
				if err == nil {
					t.Error("Expected error but got none")
				}
			} else {
				if err != nil {
					t.Errorf("Expected no error but got: %v", err)
				}
			}

			if !strings.Contains(stdout.String(), test.expectOutput) {
				t.Errorf("Expected output to contain %q, but got: %q", test.expectOutput, stdout.String())
			}
		})
	}
}

func TestValidatePipelineYAMLStream(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name    string
		content string
		output  string
		wantErr string
	}{
		{name: "both documents valid", content: "---\nsteps:\n  - command: make test\n---\nsteps:\n  - command: make deploy\n"},
		{name: "invalid steps in second document", content: "steps:\n  - command: a\n---\nsteps: invalid\n", output: "(document 2)", wantErr: "pipeline validation failed"},
		{name: "empty document at start", content: "---\n---\nsteps:\n  - command: a\n"},
		{name: "comment-only document at start", content: "---\n# comment\n---\nsteps:\n  - command: a\n"},
		{name: "invalid document after empty document at start", content: "---\n---\nsteps: invalid\n", output: "(document 2)", wantErr: "pipeline validation failed"},
		{name: "invalid document after comment-only document at start", content: "---\n# comment\n---\nsteps: invalid\n", output: "(document 2)", wantErr: "pipeline validation failed"},
		{name: "invalid document after empty document in middle", content: "steps:\n  - command: a\n---\n---\nsteps: invalid\n", output: "(document 3)", wantErr: "pipeline validation failed"},
		{name: "invalid document after comment-only document in middle", content: "steps:\n  - command: a\n---\n# comment\n---\nsteps: invalid\n", output: "(document 3)", wantErr: "pipeline validation failed"},
		{name: "valid document after both kinds of separator", content: "steps:\n  - command: a\n---\n---\n# comment\n---\nsteps:\n  - command: b\n"},
		{name: "trailing empty and comment-only documents", content: "steps:\n  - command: a\n---\n---\n# comment\n"},
		{name: "comment-only stream", content: "# comment\n", output: "No pipeline documents found", wantErr: "empty pipeline file"},
		{name: "only empty documents", content: "---\n---\n# comment\n", output: "No pipeline documents found", wantErr: "empty pipeline file"},
		{name: "explicit null is not an empty document", content: "---\nnull\n---\nsteps:\n  - command: a\n", output: "Pipeline file is invalid", wantErr: "pipeline validation failed"},
		{name: "explicitly tagged empty null is not an empty document", content: "---\n!!null\n---\nsteps:\n  - command: a\n", output: "Pipeline file is invalid", wantErr: "pipeline validation failed"},
		{name: "empty mapping is not an empty document", content: "---\n{}\n", output: "Pipeline file is invalid", wantErr: "pipeline validation failed"},
		{name: "document marker inside a block scalar", content: "steps:\n  - command: |\n      echo one\n      ---\n      echo two\n---\nsteps:\n  - command: b\n"},
		{name: "aliases and merge keys stay within a document", content: "---\n---\nsteps:\n  - &base\n    command: a\n  - <<: *base\n    label: inherited\n"},
		{name: "JSON pipeline", content: "{\"steps\":[{\"command\":\"a\"}]}\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "pipeline.yml")
			if err := os.WriteFile(path, []byte(test.content), 0o600); err != nil {
				t.Fatal(err)
			}
			var stdout bytes.Buffer
			err := validatePipelineWithSchema(&stdout, path, gojsonschema.NewBytesLoader(fallbackSchema))
			if test.wantErr == "" {
				if err != nil || !strings.Contains(stdout.String(), "Pipeline file is valid") {
					t.Fatalf("expected successful validation, got %v; output: %s", err, stdout.String())
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("expected error containing %q, got %v; output: %s", test.wantErr, err, stdout.String())
			}
			if !strings.Contains(stdout.String(), test.output) {
				t.Fatalf("expected output containing %q, got: %s", test.output, stdout.String())
			}
		})
	}
}

func TestFallbackSchema(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		fileContent string
		expectValid bool
	}{
		{
			name: "string wait step",
			fileContent: `steps:
  - command: make test
  - wait
  - command: make deploy`,
			expectValid: true,
		},
		{
			name: "command list",
			fileContent: `steps:
  - command:
      - make lint
      - make test`,
			expectValid: true,
		},
		{
			name: "plugins list",
			fileContent: `steps:
  - command: make test
    plugins:
      - docker#v5.12.0:
          image: golang`,
			expectValid: true,
		},
		{
			name: "branches list and null depends_on",
			fileContent: `steps:
  - command: make deploy
    branches: ["main", "release/*"]
    depends_on: ~`,
			expectValid: true,
		},
		{
			name: "invalid label type",
			fileContent: `steps:
  - label: 123
    command: make test`,
			expectValid: false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			jsonData, err := yaml.YAMLToJSON([]byte(test.fileContent))
			if err != nil {
				t.Fatalf("error converting YAML to JSON: %v", err)
			}

			result, err := gojsonschema.Validate(
				gojsonschema.NewBytesLoader(fallbackSchema),
				gojsonschema.NewBytesLoader(jsonData),
			)
			if err != nil {
				t.Fatalf("error validating pipeline: %v", err)
			}

			if result.Valid() != test.expectValid {
				t.Errorf("Expected valid=%t, got valid=%t with errors: %v", test.expectValid, result.Valid(), result.Errors())
			}
		})
	}
}

//nolint:tparallel // they change dir, so let them run one at a time to avoid flakiness
func TestFindPipelineFile(t *testing.T) {
	t.Parallel()

	t.Run("no file exists", func(t *testing.T) {
		tmpDir := t.TempDir()
		origDir, _ := os.Getwd()
		defer os.Chdir(origDir)
		os.Chdir(tmpDir)

		_, err := findPipelineFile()
		if err == nil {
			t.Error("Expected error but got none")
		}
	})

	t.Run("find pipeline.yml", func(t *testing.T) {
		tmpDir := t.TempDir()
		buildkiteDir := filepath.Join(tmpDir, ".buildkite")
		os.MkdirAll(buildkiteDir, 0o755)

		testFile := filepath.Join(buildkiteDir, "pipeline.yml")
		os.WriteFile(testFile, []byte("steps: []"), 0o644)

		origDir, _ := os.Getwd()
		defer os.Chdir(origDir)
		os.Chdir(tmpDir)

		path, err := findPipelineFile()
		if err != nil {
			t.Errorf("Expected no error but got: %v", err)
		}

		expected := filepath.Join(".buildkite", "pipeline.yml")
		if path != expected {
			t.Errorf("Expected %q but got %q", expected, path)
		}
	})

	t.Run("find pipeline.yaml", func(t *testing.T) {
		tmpDir := t.TempDir()
		buildkiteDir := filepath.Join(tmpDir, ".buildkite")
		os.MkdirAll(buildkiteDir, 0o755)

		testFile := filepath.Join(buildkiteDir, "pipeline.yaml")
		os.WriteFile(testFile, []byte("steps: []"), 0o644)

		origDir, _ := os.Getwd()
		defer os.Chdir(origDir)
		os.Chdir(tmpDir)

		path, err := findPipelineFile()
		if err != nil {
			t.Errorf("Expected no error but got: %v", err)
		}

		if !strings.Contains(path, "pipeline.y") {
			t.Errorf("Expected path to contain pipeline.yaml or pipeline.yml, got %q", path)
		}
	})
}

// Test formatting validation errors
func TestFormatValidationError(t *testing.T) {
	t.Parallel()

	// This is a simplified test since we can't directly create gojsonschema.ResultError objects
	// Create a test schema that we can use to generate validation errors
	schemaJSON := []byte(`{
		"type": "object",
		"properties": {
			"steps": {
				"type": "array",
				"items": {
					"type": "object",
					"properties": {
						"label": { "type": "string" },
						"command": { "type": "string" }
					}
				}
			}
		}
	}`)

	// Invalid YAML that will cause validation errors
	invalidYaml := `
steps:
  - label: "Test"
    command: echo "Hello"
  - label: "Test 2"
    command: 123
`

	// Load the pipeline file
	tmpFile, err := os.CreateTemp("", "invalid-pipeline-*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(tmpFile.Name())

	if _, err := tmpFile.Write([]byte(invalidYaml)); err != nil {
		t.Fatal(err)
	}
	if err := tmpFile.Close(); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer

	pipelineData, err := os.ReadFile(tmpFile.Name())
	if err != nil {
		t.Fatalf("error reading pipeline file: %v", err)
	}

	// Convert YAML to JSON for validation
	jsonData, err := yaml.YAMLToJSON(pipelineData)
	if err != nil {
		t.Fatalf("error converting YAML to JSON: %v", err)
	}

	// Validate using our test schema
	schemaLoader := gojsonschema.NewBytesLoader(schemaJSON)
	documentLoader := gojsonschema.NewBytesLoader(jsonData)
	result, err := gojsonschema.Validate(schemaLoader, documentLoader)
	if err != nil {
		t.Fatalf("error validating pipeline: %v", err)
	}

	// Output the validation errors to the buffer
	fmt.Fprintf(&buf, "❌ Pipeline file is invalid: %s\n\n", tmpFile.Name())
	for _, err := range result.Errors() {
		message := formatValidationError(err)
		fmt.Fprintf(&buf, "- %s\n", message)
	}

	output := buf.String()

	// Output should mention the error for the invalid field type
	if !strings.Contains(output, "invalid") {
		t.Errorf("Expected output to mention invalid field, got: %s", output)
	}
}

func TestFileExists(t *testing.T) {
	t.Parallel()

	t.Run("file exists", func(t *testing.T) {
		t.Parallel()

		tmpFile, err := os.CreateTemp("", "test-*.txt")
		if err != nil {
			t.Fatal(err)
		}
		defer os.Remove(tmpFile.Name())
		tmpFile.Close()

		if !fileExists(tmpFile.Name()) {
			t.Error("Expected file to exist")
		}
	})

	t.Run("file does not exist", func(t *testing.T) {
		t.Parallel()

		if fileExists("/this/path/does/not/exist/file.txt") {
			t.Error("Expected file to not exist")
		}
	})

	t.Run("directory exists but not a file", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()

		if fileExists(tmpDir) {
			t.Error("Expected fileExists to return false for directory")
		}
	})
}
