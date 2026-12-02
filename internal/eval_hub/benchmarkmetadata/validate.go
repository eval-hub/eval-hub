// Package benchmarkmetadata decodes and validates the declarative benchmark
// metadata block declared at providers[].benchmarks[].metadata.
//
// The schema is closed and every error names the field path a caller can act
// on, for example benchmarks[0].metadata.model_roles[1].role. A benchmark that
// declares no metadata is valid: it keeps today's behaviour (implicit target
// role, data_set accepted, parameters passed through).
package benchmarkmetadata

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/eval-hub/eval-hub/pkg/api"
	"sigs.k8s.io/yaml"
)

// Format identifies the encoding of a provider document.
type Format string

const (
	FormatYAML Format = "yaml"
	FormatJSON Format = "json"
)

// FieldError is a metadata validation error that names the offending field
// path. Handlers return it to the caller verbatim, and the bundled loader
// includes it in the provider loading error.
type FieldError struct {
	Path    string
	Message string
}

func (e *FieldError) Error() string {
	return fmt.Sprintf("%s: %s", e.Path, e.Message)
}

func fieldError(path, format string, args ...any) error {
	return &FieldError{Path: path, Message: fmt.Sprintf(format, args...)}
}

// metadataKeys is the closed set of keys accepted in a benchmark metadata block.
var metadataKeys = []string{
	"schema_version",
	"evaluation_targets",
	"parameters",
	"model_roles",
	"tokenizer",
	"test_data",
}

// ValidateDocument validates every benchmarks[].metadata block in a provider
// document and rejects a provider-level metadata key. A document with no
// metadata is valid.
func ValidateDocument(raw []byte, format Format) error {
	var document any
	switch format {
	case FormatJSON:
		if err := json.Unmarshal(raw, &document); err != nil {
			return fmt.Errorf("decode provider document: %w", err)
		}
	case FormatYAML:
		jsonBytes, err := yaml.YAMLToJSON(raw)
		if err != nil {
			return fmt.Errorf("decode provider document: %w", err)
		}
		if err := json.Unmarshal(jsonBytes, &document); err != nil {
			return fmt.Errorf("decode provider document: %w", err)
		}
	default:
		return fmt.Errorf("unsupported provider document format %q", format)
	}

	root, ok := document.(map[string]any)
	if !ok {
		return nil
	}
	// There is no provider-level metadata block and nothing to inherit: the
	// value is per benchmark and the collection-level answer is the union.
	for _, key := range sortedKeys(root) {
		if strings.EqualFold(key, "metadata") {
			return fieldError(key, "is not supported at provider level; declare it under benchmarks[].metadata")
		}
	}
	// The document is decoded case-insensitively by Viper, while this validator
	// looks keys up by their canonical spelling. A key that differs only by case
	// would therefore load with its metadata block never validated, so reject
	// the spelling instead of silently skipping the block.
	if err := rejectNoncanonicalKey(root, "", "benchmarks"); err != nil {
		return err
	}

	benchmarks, _ := root["benchmarks"].([]any)
	for i, entry := range benchmarks {
		benchmark, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		if err := rejectNoncanonicalKey(benchmark, fmt.Sprintf("benchmarks[%d]", i), "metadata"); err != nil {
			return err
		}
		value, ok := benchmark["metadata"]
		if !ok || value == nil {
			continue
		}
		path := fmt.Sprintf("benchmarks[%d].metadata", i)
		metadata, err := decodeMetadata(value, path)
		if err != nil {
			return err
		}
		if err := Validate(metadata, path); err != nil {
			return err
		}
	}
	return nil
}

// decodeMetadata decodes one metadata block strictly. Unknown keys at any level
// are rejected so a typo cannot silently switch validation off for a benchmark.
func decodeMetadata(raw any, path string) (*api.BenchmarkMetadata, error) {
	object, ok := raw.(map[string]any)
	if !ok {
		return nil, fieldError(path, "must be an object")
	}
	for _, key := range sortedKeys(object) {
		if !contains(metadataKeys, key) {
			return nil, fieldError(path, "unknown key %q", key)
		}
	}

	metadata := &api.BenchmarkMetadata{}
	if value, ok := object["schema_version"]; ok {
		if err := strictDecode(value, path+".schema_version", &metadata.SchemaVersion); err != nil {
			return nil, err
		}
	}
	if value, ok := object["evaluation_targets"]; ok {
		if err := strictDecode(value, path+".evaluation_targets", &metadata.EvaluationTargets); err != nil {
			return nil, err
		}
	}
	if value, ok := object["parameters"]; ok {
		entries, ok := value.([]any)
		if !ok {
			return nil, fieldError(path+".parameters", "must be an array")
		}
		for i, entry := range entries {
			entryPath := fmt.Sprintf("%s.parameters[%d]", path, i)
			var parameter api.BenchmarkParameter
			if err := strictDecode(entry, entryPath, &parameter); err != nil {
				return nil, err
			}
			metadata.Parameters = append(metadata.Parameters, parameter)
		}
	}
	if value, ok := object["model_roles"]; ok {
		entries, ok := value.([]any)
		if !ok {
			return nil, fieldError(path+".model_roles", "must be an array")
		}
		for i, entry := range entries {
			entryPath := fmt.Sprintf("%s.model_roles[%d]", path, i)
			var role api.BenchmarkModelRole
			if err := strictDecode(entry, entryPath, &role); err != nil {
				return nil, err
			}
			metadata.ModelRoles = append(metadata.ModelRoles, role)
		}
	}
	if value, ok := object["tokenizer"]; ok {
		// The schema requires tokenizer.required, but a bool field decoded
		// without this check cannot tell a missing key from an explicit false.
		if err := requireBooleanField(value, path+".tokenizer", "required"); err != nil {
			return nil, err
		}
		var tokenizer api.BenchmarkTokenizer
		if err := strictDecode(value, path+".tokenizer", &tokenizer); err != nil {
			return nil, err
		}
		metadata.Tokenizer = &tokenizer
	}
	if value, ok := object["test_data"]; ok {
		var testData api.BenchmarkTestData
		if err := strictDecode(value, path+".test_data", &testData); err != nil {
			return nil, err
		}
		metadata.TestData = &testData
	}
	return metadata, nil
}

// rejectNoncanonicalKey rejects a key that matches canonical case-insensitively
// but is spelled differently. path is the field path of object and may be empty
// for the document root.
func rejectNoncanonicalKey(object map[string]any, path, canonical string) error {
	for _, key := range sortedKeys(object) {
		if key == canonical || !strings.EqualFold(key, canonical) {
			continue
		}
		keyPath := key
		if path != "" {
			keyPath = path + "." + key
		}
		return fieldError(keyPath, "must be spelled %q", canonical)
	}
	return nil
}

// requireBooleanField rejects an object that omits key or supplies a
// non-boolean value for it, so an explicitly authored false stays
// distinguishable from a missing key.
func requireBooleanField(raw any, path, key string) error {
	object, ok := raw.(map[string]any)
	if !ok {
		return fieldError(path, "must be an object")
	}
	value, ok := object[key]
	if !ok {
		return fieldError(path+"."+key, "is required")
	}
	if _, ok := value.(bool); !ok {
		return fieldError(path+"."+key, "must be a boolean")
	}
	return nil
}

// strictDecode re-encodes a decoded YAML or JSON value and decodes it into out
// with unknown fields disallowed, so the schema is closed at every level.
func strictDecode(raw any, path string, out any) error {
	data, err := json.Marshal(raw)
	if err != nil {
		return fieldError(path, "cannot decode value: %v", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		var unmarshalTypeError *json.UnmarshalTypeError
		if errors.As(err, &unmarshalTypeError) {
			fieldPath := path
			if unmarshalTypeError.Field != "" {
				fieldPath = path + "." + unmarshalTypeError.Field
			}
			return fieldError(fieldPath, "must be %s", jsonTypeName(unmarshalTypeError.Type.String()))
		}
		return fieldError(path, "%s", cleanDecodeError(err))
	}
	return nil
}

func cleanDecodeError(err error) string {
	message := err.Error()
	const unknownPrefix = `json: unknown field `
	if len(message) > len(unknownPrefix) && message[:len(unknownPrefix)] == unknownPrefix {
		return "unknown key " + message[len(unknownPrefix):]
	}
	const jsonPrefix = "json: "
	if len(message) > len(jsonPrefix) && message[:len(jsonPrefix)] == jsonPrefix {
		return message[len(jsonPrefix):]
	}
	return message
}

func jsonTypeName(goType string) string {
	switch goType {
	case "string":
		return "a string"
	case "bool":
		return "a boolean"
	case "int", "int8", "int16", "int32", "int64":
		return "an integer"
	case "float32", "float64":
		return "a number"
	case "[]string", "[]interface {}":
		return "an array"
	case "map[string]interface {}":
		return "an object"
	default:
		// A package-qualified struct is an object to the caller.
		if strings.HasPrefix(goType, "api.") {
			return "an object"
		}
		return goType
	}
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func contains(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}
