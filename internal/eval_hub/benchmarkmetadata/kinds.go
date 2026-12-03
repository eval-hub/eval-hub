package benchmarkmetadata

import (
	"reflect"

	"github.com/eval-hub/eval-hub/pkg/api"
)

// valueMatchesType reports whether value is a literal of the given JSON Schema
// subset type. integer accepts integral numbers only; number accepts both.
func valueMatchesType(value any, parameterType string) bool {
	kind := jsonKind(value)
	switch parameterType {
	case api.BenchmarkParameterTypeString:
		return kind == "string"
	case api.BenchmarkParameterTypeInteger:
		number, ok := numericValue(value)
		return ok && number == float64(int64(number))
	case api.BenchmarkParameterTypeNumber:
		_, ok := numericValue(value)
		return ok
	case api.BenchmarkParameterTypeBoolean:
		return kind == "boolean"
	case api.BenchmarkParameterTypeArray:
		return kind == "array"
	case api.BenchmarkParameterTypeObject:
		return kind == "object"
	default:
		return false
	}
}

func valuesEqual(left, right any) bool {
	leftNumber, leftOK := numericValue(left)
	rightNumber, rightOK := numericValue(right)
	if leftOK && rightOK {
		return leftNumber == rightNumber
	}
	return reflect.DeepEqual(left, right)
}

func jsonKind(value any) string {
	if value == nil {
		return "null"
	}
	switch reflect.ValueOf(value).Kind() {
	case reflect.String:
		return "string"
	case reflect.Bool:
		return "boolean"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "integer"
	case reflect.Float32, reflect.Float64:
		return "number"
	case reflect.Slice, reflect.Array:
		return "array"
	case reflect.Map:
		return "object"
	default:
		return "unknown"
	}
}

func numericValue(value any) (float64, bool) {
	if value == nil {
		return 0, false
	}
	reflected := reflect.ValueOf(value)
	switch reflected.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return float64(reflected.Int()), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return float64(reflected.Uint()), true
	case reflect.Float32, reflect.Float64:
		return reflected.Float(), true
	default:
		return 0, false
	}
}

func arrayElements(value any) []any {
	if value == nil {
		return nil
	}
	reflected := reflect.ValueOf(value)
	if reflected.Kind() != reflect.Slice && reflected.Kind() != reflect.Array {
		return nil
	}
	elements := make([]any, reflected.Len())
	for i := range elements {
		elements[i] = reflected.Index(i).Interface()
	}
	return elements
}
