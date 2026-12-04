package benchmarkmetadata_test

import (
	"strings"
	"testing"

	"github.com/eval-hub/eval-hub/internal/eval_hub/benchmarkmetadata"
)

func providerDoc(metadata string) string {
	return `id: test_provider
name: Test Provider
benchmarks:
  - id: bench
    name: Benchmark
    metadata:
` + metadata
}

func documentFormat(document string) benchmarkmetadata.Format {
	if strings.HasPrefix(document, "{") {
		return benchmarkmetadata.FormatJSON
	}
	return benchmarkmetadata.FormatYAML
}

func TestValidateDocumentAccepts(t *testing.T) {
	tests := []struct {
		name     string
		document string
	}{
		{
			name:     "no metadata keeps today's behaviour",
			document: "id: p\nname: P\nbenchmarks:\n  - id: b\n    name: B\n",
		},
		{
			name:     "no benchmarks",
			document: "id: p\nname: P\n",
		},
		{
			name:     "evaluation targets only",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n"),
		},
		{
			name: "full block",
			document: providerDoc(`      schema_version: 1
      evaluation_targets: [model, agent]
      parameters:
        - name: scoring_mode
          type: string
          default: reference
          enum: [reference, llm_judge]
          description: How answers are scored
        - name: num_few_shot
          type: integer
          default: 0
          minimum: 0
          maximum: 32
        - name: stop_words
          type: array
          items:
            type: string
          default: [END]
      model_roles:
        - role: target
          required: true
        - role: judge
          required_when:
            parameter: scoring_mode
            equals: llm_judge
          separate_connection: true
          capabilities: [chat_completions, structured_output]
      tokenizer:
        required: true
        source: model_name
        parameter: tokenizer_path
      test_data:
        requirement: optional_with_alternatives
        accepted_types: [data_set, pre_recorded_data]
        example:
          s3:
            bucket: eval-data
`),
		},
		{
			name: "role to role default",
			document: providerDoc(`      schema_version: 1
      evaluation_targets: [model]
      model_roles:
        - role: auditor
          default: judge
        - role: judge
          default: target
`),
		},
		{
			name:     "bundled benchmark accepts no external test data",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      test_data:\n        requirement: bundled\n        accepted_types: []\n"),
		},
		{
			name:     "generated benchmark accepts no external test data",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      test_data:\n        requirement: generated\n        accepted_types: []\n"),
		},
		{
			name:     "required benchmark declares the type it accepts",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [agent]\n      test_data:\n        requirement: required\n        accepted_types: [data_set]\n"),
		},
		{
			name:     "tokenizer required false",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      tokenizer:\n        required: false\n"),
		},
		{
			name:     "json document",
			document: `{"id":"p","benchmarks":[{"id":"b","metadata":{"schema_version":1,"evaluation_targets":["rag_system"]}}]}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := benchmarkmetadata.ValidateDocument([]byte(tt.document), documentFormat(tt.document)); err != nil {
				t.Fatalf("ValidateDocument() = %v, want nil", err)
			}
		})
	}
}

func TestValidateDocumentRejectsStructure(t *testing.T) {
	tests := []struct {
		name     string
		document string
		wantErr  string
	}{
		{
			name:     "provider level metadata",
			document: "id: p\nmetadata:\n  schema_version: 1\nbenchmarks:\n  - id: b\n",
			wantErr:  "metadata: is not supported at provider level",
		},
		{
			name:     "metadata is not an object",
			document: "id: p\nbenchmarks:\n  - id: b\n    metadata: 3\n",
			wantErr:  "benchmarks[0].metadata: must be an object",
		},
		{
			name:     "unknown metadata key",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      paramters: []\n"),
			wantErr:  `benchmarks[0].metadata: unknown key "paramters"`,
		},
		{
			name:     "unknown nested key",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      model_roles:\n        - role: judge\n          seperate_connection: true\n"),
			wantErr:  `benchmarks[0].metadata.model_roles[0]: unknown key "seperate_connection"`,
		},
		{
			name:     "schema version missing",
			document: providerDoc("      evaluation_targets: [model]\n"),
			wantErr:  "benchmarks[0].metadata.schema_version: is required",
		},
		{
			name:     "schema version unsupported",
			document: providerDoc("      schema_version: 2\n      evaluation_targets: [model]\n"),
			wantErr:  "benchmarks[0].metadata.schema_version: unsupported schema version 2",
		},
		{
			name:     "evaluation targets missing",
			document: providerDoc("      schema_version: 1\n"),
			wantErr:  "benchmarks[0].metadata.evaluation_targets: must declare at least one evaluation target",
		},
		{
			name:     "unknown evaluation target",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [inference_server]\n"),
			wantErr:  `benchmarks[0].metadata.evaluation_targets: unknown evaluation target "inference_server"`,
		},
		{
			name:     "unknown tokenizer source",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      tokenizer:\n        required: true\n        source: guess\n"),
			wantErr:  `unknown tokenizer source "guess"`,
		},
		{
			name:     "test data requirement missing",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      test_data:\n        accepted_types: [data_set]\n"),
			wantErr:  "benchmarks[0].metadata.test_data.requirement: is required; accepted values: required, optional_with_alternatives, bundled, generated",
		},
		{
			name:     "unknown test data requirement",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      test_data:\n        requirement: optional\n        accepted_types: [data_set]\n"),
			wantErr:  `benchmarks[0].metadata.test_data.requirement: unknown test data requirement "optional"`,
		},
		{
			name:     "bundled benchmark declares an accepted type",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      test_data:\n        requirement: bundled\n        accepted_types: [data_set]\n"),
			wantErr:  `benchmarks[0].metadata.test_data.accepted_types: must be empty when requirement is "bundled"`,
		},
		{
			name:     "required benchmark declares no accepted type",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      test_data:\n        requirement: required\n        accepted_types: []\n"),
			wantErr:  `benchmarks[0].metadata.test_data.accepted_types: must declare at least one accepted type when requirement is "required"`,
		},
		{
			name:     "test data key from the boolean form",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      test_data:\n        required: true\n        accepted_types: [data_set]\n"),
			wantErr:  `benchmarks[0].metadata.test_data: unknown key "required"`,
		},
		{
			name:     "unknown test data type",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      test_data:\n        requirement: required\n        accepted_types: [csv]\n"),
			wantErr:  `benchmarks[0].metadata.test_data.accepted_types[0]: unknown test data type "csv"`,
		},
		{
			name:     "json provider level metadata",
			document: `{"id":"p","metadata":{"schema_version":1},"benchmarks":[{"id":"b"}]}`,
			wantErr:  "metadata: is not supported at provider level",
		},
		{
			name:     "tokenizer without required",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      tokenizer:\n        source: model_name\n"),
			wantErr:  "benchmarks[0].metadata.tokenizer.required: is required",
		},
		{
			name:     "benchmarks key spelled differently",
			document: "id: p\nBenchmarks:\n  - id: b\n    metadata:\n      schema_version: 1\n      evaluation_targets: [inference_server]\n",
			wantErr:  `Benchmarks: must be spelled "benchmarks"`,
		},
		{
			name:     "benchmark metadata key spelled differently",
			document: "id: p\nbenchmarks:\n  - id: b\n    Metadata:\n      schema_version: 1\n      evaluation_targets: [inference_server]\n",
			wantErr:  `benchmarks[0].Metadata: must be spelled "metadata"`,
		},
		{
			name:     "provider metadata key spelled differently",
			document: "id: p\nMetadata:\n  schema_version: 1\nbenchmarks:\n  - id: b\n",
			wantErr:  "Metadata: is not supported at provider level",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := benchmarkmetadata.ValidateDocument([]byte(tt.document), documentFormat(tt.document))
			if err == nil {
				t.Fatalf("ValidateDocument() = nil, want error containing %q", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("ValidateDocument() = %v, want error containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestValidateDocumentRejectsParameters(t *testing.T) {
	tests := []struct {
		name     string
		document string
		wantErr  string
	}{
		{
			name:     "duplicate parameter name",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      parameters:\n        - name: a\n          type: string\n        - name: a\n          type: integer\n"),
			wantErr:  `benchmarks[0].metadata.parameters[1].name: duplicate parameter name "a"`,
		},
		{
			name:     "parameter name missing",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      parameters:\n        - type: string\n"),
			wantErr:  "benchmarks[0].metadata.parameters[0].name: is required",
		},
		{
			name:     "float parameter type",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      parameters:\n        - name: a\n          type: float\n"),
			wantErr:  `unknown parameter type "float"`,
		},
		{
			name:     "array parameter without items",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      parameters:\n        - name: a\n          type: array\n"),
			wantErr:  "benchmarks[0].metadata.parameters[0].items: is required when type is array",
		},
		{
			name:     "items on a scalar parameter",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      parameters:\n        - name: a\n          type: string\n          items:\n            type: string\n"),
			wantErr:  "benchmarks[0].metadata.parameters[0].items: is only allowed when type is array",
		},
		{
			name:     "enum on a boolean parameter",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      parameters:\n        - name: a\n          type: boolean\n          enum: [true]\n"),
			wantErr:  "benchmarks[0].metadata.parameters[0].enum: is only allowed for string, integer or number parameters",
		},
		{
			name:     "enum member type mismatch",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      parameters:\n        - name: a\n          type: integer\n          enum: [1, two]\n"),
			wantErr:  "benchmarks[0].metadata.parameters[0].enum[1]: must be a integer literal",
		},
		{
			name:     "range on a string parameter",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      parameters:\n        - name: a\n          type: string\n          minimum: 1\n"),
			wantErr:  "benchmarks[0].metadata.parameters[0].minimum: minimum and maximum are only allowed",
		},
		{
			name:     "minimum greater than maximum",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      parameters:\n        - name: a\n          type: integer\n          minimum: 5\n          maximum: 1\n"),
			wantErr:  "benchmarks[0].metadata.parameters[0].maximum: must be greater than or equal to minimum",
		},
		{
			name:     "default type mismatch",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      parameters:\n        - name: a\n          type: integer\n          default: many\n"),
			wantErr:  "benchmarks[0].metadata.parameters[0].default: must be a integer literal",
		},
		{
			name:     "default outside enum",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      parameters:\n        - name: a\n          type: string\n          enum: [first, second]\n          default: third\n"),
			wantErr:  "benchmarks[0].metadata.parameters[0].default: must be one of the declared enum values",
		},
		{
			name:     "default outside range",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      parameters:\n        - name: a\n          type: integer\n          minimum: 1\n          default: 0\n"),
			wantErr:  "benchmarks[0].metadata.parameters[0].default: must be greater than or equal to 1",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := benchmarkmetadata.ValidateDocument([]byte(tt.document), documentFormat(tt.document))
			if err == nil {
				t.Fatalf("ValidateDocument() = nil, want error containing %q", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("ValidateDocument() = %v, want error containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestValidateDocumentRejectsRoles(t *testing.T) {
	tests := []struct {
		name     string
		document string
		wantErr  string
	}{
		{
			name:     "required_when names an unknown parameter",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      model_roles:\n        - role: judge\n          required_when:\n            parameter: enable_judge\n            equals: true\n"),
			wantErr:  `benchmarks[0].metadata.model_roles[0].required_when.parameter: must name a parameter declared by this block; unknown parameter "enable_judge"`,
		},
		{
			name:     "required_when equals type mismatch",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      parameters:\n        - name: enable_judge\n          type: boolean\n      model_roles:\n        - role: judge\n          required_when:\n            parameter: enable_judge\n            equals: 1\n"),
			wantErr:  "benchmarks[0].metadata.model_roles[0].required_when.equals: must be a boolean literal",
		},
		{
			name:     "unknown model role",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      model_roles:\n        - role: pre_recorded_data\n"),
			wantErr:  `unknown model role "pre_recorded_data"`,
		},
		{
			name:     "duplicate model role",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      model_roles:\n        - role: judge\n        - role: judge\n"),
			wantErr:  `benchmarks[0].metadata.model_roles[1].role: duplicate model role "judge"`,
		},
		{
			name:     "unknown capability",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      model_roles:\n        - role: judge\n          capabilities: [telepathy]\n"),
			wantErr:  `unknown model capability "telepathy"`,
		},
		{
			name:     "role default cycle",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      model_roles:\n        - role: judge\n          default: grader\n        - role: grader\n          default: judge\n"),
			wantErr:  "role default cycle detected: judge -> grader -> judge",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := benchmarkmetadata.ValidateDocument([]byte(tt.document), documentFormat(tt.document))
			if err == nil {
				t.Fatalf("ValidateDocument() = nil, want error containing %q", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("ValidateDocument() = %v, want error containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestValidateDocumentDecoding(t *testing.T) {
	t.Run("rejects malformed JSON", func(t *testing.T) {
		err := benchmarkmetadata.ValidateDocument([]byte("{"), benchmarkmetadata.FormatJSON)
		if err == nil || !strings.Contains(err.Error(), "decode provider document") {
			t.Fatalf("ValidateDocument() = %v, want a decode error", err)
		}
	})
	t.Run("rejects malformed YAML", func(t *testing.T) {
		err := benchmarkmetadata.ValidateDocument([]byte("benchmarks: [1"), benchmarkmetadata.FormatYAML)
		if err == nil || !strings.Contains(err.Error(), "decode provider document") {
			t.Fatalf("ValidateDocument() = %v, want a decode error", err)
		}
	})
	t.Run("rejects an unsupported format", func(t *testing.T) {
		err := benchmarkmetadata.ValidateDocument([]byte("id: p"), benchmarkmetadata.Format("toml"))
		if err == nil || !strings.Contains(err.Error(), `unsupported provider document format "toml"`) {
			t.Fatalf("ValidateDocument() = %v, want an unsupported format error", err)
		}
	})
	t.Run("accepts a non-object document", func(t *testing.T) {
		if err := benchmarkmetadata.ValidateDocument([]byte("- 1"), benchmarkmetadata.FormatYAML); err != nil {
			t.Fatalf("ValidateDocument() = %v, want nil", err)
		}
	})
	t.Run("accepts a benchmark entry that is not an object", func(t *testing.T) {
		if err := benchmarkmetadata.ValidateDocument([]byte("benchmarks: [3]"), benchmarkmetadata.FormatYAML); err != nil {
			t.Fatalf("ValidateDocument() = %v, want nil", err)
		}
	})
	t.Run("accepts a null metadata block", func(t *testing.T) {
		document := "benchmarks:\n  - id: b\n    metadata: ~\n"
		if err := benchmarkmetadata.ValidateDocument([]byte(document), benchmarkmetadata.FormatYAML); err != nil {
			t.Fatalf("ValidateDocument() = %v, want nil", err)
		}
	})
}

func TestValidateDocumentRejectsDecoding(t *testing.T) {
	tests := []struct {
		name     string
		document string
		wantErr  string
	}{
		{
			name:     "schema version is not an integer",
			document: providerDoc("      schema_version: one\n      evaluation_targets: [model]\n"),
			wantErr:  "benchmarks[0].metadata.schema_version: must be an integer",
		},
		{
			name:     "evaluation targets is not an array",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: model\n"),
			wantErr:  "benchmarks[0].metadata.evaluation_targets: must be an array",
		},
		{
			name:     "parameters is not an array",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      parameters: {}\n"),
			wantErr:  "benchmarks[0].metadata.parameters: must be an array",
		},
		{
			name:     "parameter entry is not an object",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      parameters: [3]\n"),
			wantErr:  "benchmarks[0].metadata.parameters[0]: must be an object",
		},
		{
			name:     "model roles is not an array",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      model_roles: {}\n"),
			wantErr:  "benchmarks[0].metadata.model_roles: must be an array",
		},
		{
			name:     "tokenizer is not an object",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      tokenizer: 3\n"),
			wantErr:  "benchmarks[0].metadata.tokenizer: must be an object",
		},
		{
			name:     "test data is not an object",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      test_data: []\n"),
			wantErr:  "benchmarks[0].metadata.test_data: must be an object",
		},
		{
			name:     "nested field type names the nested path",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      tokenizer:\n        required: \"yes\"\n"),
			wantErr:  "benchmarks[0].metadata.tokenizer.required: must be a boolean",
		},
		{
			name:     "nested parameter field type names the nested path",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      parameters:\n        - name: a\n          type: integer\n          minimum: low\n"),
			wantErr:  "benchmarks[0].metadata.parameters[0].minimum: must be a number",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := benchmarkmetadata.ValidateDocument([]byte(tt.document), documentFormat(tt.document))
			if err == nil {
				t.Fatalf("ValidateDocument() = nil, want error containing %q", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("ValidateDocument() = %v, want error containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestValidateDocumentRejectsParameterShapes(t *testing.T) {
	tests := []struct {
		name     string
		document string
		wantErr  string
	}{
		{
			name:     "items element type is unknown",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      parameters:\n        - name: a\n          type: array\n          items:\n            type: float\n"),
			wantErr:  `benchmarks[0].metadata.parameters[0].items.type: unknown parameter type "float"`,
		},
		{
			name:     "nested arrays are rejected",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      parameters:\n        - name: a\n          type: array\n          items:\n            type: array\n"),
			wantErr:  "benchmarks[0].metadata.parameters[0].items.type: nested array parameters are not supported",
		},
		{
			name:     "default above maximum",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      parameters:\n        - name: a\n          type: integer\n          maximum: 5\n          default: 6\n"),
			wantErr:  "benchmarks[0].metadata.parameters[0].default: must be less than or equal to 5",
		},
		{
			name:     "array default element type mismatch",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      parameters:\n        - name: a\n          type: array\n          items:\n            type: string\n          default: [1]\n"),
			wantErr:  "benchmarks[0].metadata.parameters[0].default[0]: must be a string literal",
		},
		{
			name:     "parameter required_when has no parameter",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      parameters:\n        - name: a\n          type: string\n          required_when:\n            parameter: \"\"\n            equals: x\n"),
			wantErr:  "benchmarks[0].metadata.parameters[0].required_when.parameter: is required",
		},
		{
			name:     "required_when has no equals",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      parameters:\n        - name: enable_judge\n          type: boolean\n      model_roles:\n        - role: judge\n          required_when:\n            parameter: enable_judge\n"),
			wantErr:  "benchmarks[0].metadata.model_roles[0].required_when.equals: is required",
		},
		{
			name:     "role name is required",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      model_roles:\n        - default: target\n"),
			wantErr:  "benchmarks[0].metadata.model_roles[0].role: is required",
		},
		{
			name:     "parameter required_when must name a declared parameter",
			document: providerDoc("      schema_version: 1\n      evaluation_targets: [model]\n      parameters:\n        - name: a\n          type: string\n          required_when:\n            parameter: missing\n            equals: x\n"),
			wantErr:  `benchmarks[0].metadata.parameters[0].required_when.parameter: must name a parameter declared by this block; unknown parameter "missing"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := benchmarkmetadata.ValidateDocument([]byte(tt.document), documentFormat(tt.document))
			if err == nil {
				t.Fatalf("ValidateDocument() = nil, want error containing %q", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("ValidateDocument() = %v, want error containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestValidateDocumentAcceptsAllParameterTypes(t *testing.T) {
	document := providerDoc(`      schema_version: 1
      evaluation_targets: [model]
      parameters:
        - name: label
          type: string
          enum: [first, second]
          default: first
        - name: count
          type: integer
          default: 3
        - name: ratio
          type: number
          default: 0.5
        - name: enabled
          type: boolean
          default: false
        - name: labels
          type: array
          items:
            type: string
          default: [first]
        - name: extra
          type: object
          default: {}
      model_roles:
        - role: judge
          default: my-judge-model
`)
	if err := benchmarkmetadata.ValidateDocument([]byte(document), benchmarkmetadata.FormatYAML); err != nil {
		t.Fatalf("ValidateDocument() = %v, want nil", err)
	}
}
