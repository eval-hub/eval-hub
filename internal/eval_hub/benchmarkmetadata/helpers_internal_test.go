package benchmarkmetadata

import (
	"errors"
	"strings"
	"testing"

	"github.com/eval-hub/eval-hub/pkg/api"
)

func TestValueMatchesType(t *testing.T) {
	tests := []struct {
		name          string
		value         any
		parameterType string
		want          bool
	}{
		{name: "string", value: "text", parameterType: api.BenchmarkParameterTypeString, want: true},
		{name: "string rejects integer", value: 1, parameterType: api.BenchmarkParameterTypeString, want: false},
		{name: "integer", value: 3, parameterType: api.BenchmarkParameterTypeInteger, want: true},
		{name: "integer rejects fraction", value: 3.5, parameterType: api.BenchmarkParameterTypeInteger, want: false},
		{name: "number accepts integer", value: 3, parameterType: api.BenchmarkParameterTypeNumber, want: true},
		{name: "number accepts fraction", value: 3.5, parameterType: api.BenchmarkParameterTypeNumber, want: true},
		{name: "number rejects string", value: "3", parameterType: api.BenchmarkParameterTypeNumber, want: false},
		{name: "boolean", value: true, parameterType: api.BenchmarkParameterTypeBoolean, want: true},
		{name: "array", value: []any{"a"}, parameterType: api.BenchmarkParameterTypeArray, want: true},
		{name: "object", value: map[string]any{"a": 1}, parameterType: api.BenchmarkParameterTypeObject, want: true},
		{name: "unknown parameter type", value: "text", parameterType: "unsupported", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := valueMatchesType(tt.value, tt.parameterType); got != tt.want {
				t.Fatalf("valueMatchesType(%v, %q) = %t, want %t", tt.value, tt.parameterType, got, tt.want)
			}
		})
	}
}

func TestValuesEqual(t *testing.T) {
	tests := []struct {
		name        string
		left, right any
		want        bool
	}{
		{name: "numeric across Go types", left: 1, right: float64(1), want: true},
		{name: "different numbers", left: 1, right: 2, want: false},
		{name: "same strings", left: "a", right: "a", want: true},
		{name: "different strings", left: "a", right: "b", want: false},
		{name: "deep equal slices", left: []any{"a", 1}, right: []any{"a", 1}, want: true},
		{name: "mixed kinds", left: "1", right: 1, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := valuesEqual(tt.left, tt.right); got != tt.want {
				t.Fatalf("valuesEqual(%v, %v) = %t, want %t", tt.left, tt.right, got, tt.want)
			}
		})
	}
}

func TestJSONKind(t *testing.T) {
	tests := []struct {
		name  string
		value any
		want  string
	}{
		{name: "nil", value: nil, want: "null"},
		{name: "string", value: "x", want: "string"},
		{name: "bool", value: false, want: "boolean"},
		{name: "int", value: 1, want: "integer"},
		{name: "int8", value: int8(1), want: "integer"},
		{name: "uint", value: uint(1), want: "integer"},
		{name: "uint32", value: uint32(1), want: "integer"},
		{name: "float32", value: float32(1), want: "number"},
		{name: "float64", value: 1.5, want: "number"},
		{name: "slice", value: []string{"a"}, want: "array"},
		{name: "array", value: [2]int{1, 2}, want: "array"},
		{name: "map", value: map[string]any{}, want: "object"},
		{name: "struct", value: struct{}{}, want: "unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := jsonKind(tt.value); got != tt.want {
				t.Fatalf("jsonKind(%v) = %q, want %q", tt.value, got, tt.want)
			}
		})
	}
}

func TestNumericValue(t *testing.T) {
	tests := []struct {
		name   string
		value  any
		want   float64
		wantOK bool
	}{
		{name: "nil", value: nil},
		{name: "int", value: 2, want: 2, wantOK: true},
		{name: "int64", value: int64(2), want: 2, wantOK: true},
		{name: "uint", value: uint(2), want: 2, wantOK: true},
		{name: "uint16", value: uint16(2), want: 2, wantOK: true},
		{name: "float32", value: float32(2.5), want: 2.5, wantOK: true},
		{name: "float64", value: 2.5, want: 2.5, wantOK: true},
		{name: "string", value: "2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := numericValue(tt.value)
			if ok != tt.wantOK || got != tt.want {
				t.Fatalf("numericValue(%v) = (%v, %t), want (%v, %t)", tt.value, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestArrayElements(t *testing.T) {
	if got := arrayElements(nil); got != nil {
		t.Fatalf("arrayElements(nil) = %v, want nil", got)
	}
	if got := arrayElements("text"); got != nil {
		t.Fatalf("arrayElements(string) = %v, want nil", got)
	}
	if got := arrayElements([]string{"a", "b"}); len(got) != 2 || got[1] != "b" {
		t.Fatalf("arrayElements([]string) = %v, want [a b]", got)
	}
	if got := arrayElements([2]int{1, 2}); len(got) != 2 || got[0] != 1 {
		t.Fatalf("arrayElements([2]int) = %v, want [1 2]", got)
	}
}

func TestJSONTypeName(t *testing.T) {
	tests := map[string]string{
		"string":                  "a string",
		"bool":                    "a boolean",
		"int":                     "an integer",
		"int64":                   "an integer",
		"float32":                 "a number",
		"float64":                 "a number",
		"[]string":                "an array",
		"[]interface {}":          "an array",
		"map[string]interface {}": "an object",
		"api.BenchmarkTokenizer":  "an object",
		"customType":              "customType",
	}
	for goType, want := range tests {
		if got := jsonTypeName(goType); got != want {
			t.Errorf("jsonTypeName(%q) = %q, want %q", goType, got, want)
		}
	}
}

func TestCleanDecodeError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{name: "unknown field", err: errors.New(`json: unknown field "extra"`), want: `unknown key "extra"`},
		{name: "json prefix", err: errors.New("json: cannot unmarshal number into Go value"), want: "cannot unmarshal number into Go value"},
		{name: "plain error", err: errors.New("boom"), want: "boom"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := cleanDecodeError(tt.err); got != tt.want {
				t.Fatalf("cleanDecodeError(%v) = %q, want %q", tt.err, got, tt.want)
			}
		})
	}
}

func TestStrictDecodeRejectsUnencodableValue(t *testing.T) {
	var out api.BenchmarkMetadata
	err := strictDecode(make(chan int), "benchmarks[0].metadata", &out)
	if err == nil || !strings.Contains(err.Error(), "cannot decode value") {
		t.Fatalf("strictDecode(chan) = %v, want a cannot decode value error", err)
	}
}

func TestValidateNilMetadata(t *testing.T) {
	if err := Validate(nil, "benchmarks[0].metadata"); err != nil {
		t.Fatalf("Validate(nil) = %v, want nil", err)
	}
}
