package api

import "encoding/json"

// BenchmarkMetadataSchemaVersion is the only benchmark metadata schema version
// this service understands. A block that declares any other version is rejected
// as a whole instead of being partially interpreted.
const BenchmarkMetadataSchemaVersion = 1

// Evaluation targets accepted by BenchmarkMetadata.EvaluationTargets.
// The value is the kind of AI entity a benchmark evaluates, never a model name.
const (
	EvaluationTargetModel     = "model"
	EvaluationTargetAgent     = "agent"
	EvaluationTargetAIApp     = "ai_app"
	EvaluationTargetRAGSystem = "rag_system"
)

// EvaluationTargets returns the closed set of accepted evaluation target values.
func EvaluationTargets() []string {
	return []string{
		EvaluationTargetModel,
		EvaluationTargetAgent,
		EvaluationTargetAIApp,
		EvaluationTargetRAGSystem,
	}
}

// Parameter types accepted by BenchmarkParameter.Type. The set is a closed JSON
// Schema subset: number covers both integral and fractional values, so there is
// no float type, and union types are not accepted.
const (
	BenchmarkParameterTypeString  = "string"
	BenchmarkParameterTypeInteger = "integer"
	BenchmarkParameterTypeNumber  = "number"
	BenchmarkParameterTypeBoolean = "boolean"
	BenchmarkParameterTypeArray   = "array"
	BenchmarkParameterTypeObject  = "object"
)

// BenchmarkParameterTypes returns the closed set of accepted parameter types.
func BenchmarkParameterTypes() []string {
	return []string{
		BenchmarkParameterTypeString,
		BenchmarkParameterTypeInteger,
		BenchmarkParameterTypeNumber,
		BenchmarkParameterTypeBoolean,
		BenchmarkParameterTypeArray,
		BenchmarkParameterTypeObject,
	}
}

// Model role names accepted by BenchmarkModelRole.Role.
const (
	ModelRoleTarget    = "target"
	ModelRoleJudge     = "judge"
	ModelRoleScorer    = "scorer"
	ModelRoleGrader    = "grader"
	ModelRoleAuditor   = "auditor"
	ModelRoleScenario  = "scenario"
	ModelRoleRealism   = "realism"
	ModelRoleEmbedding = "embedding"
)

// ModelRoles returns the closed set of accepted model role names.
func ModelRoles() []string {
	return []string{
		ModelRoleTarget,
		ModelRoleJudge,
		ModelRoleScorer,
		ModelRoleGrader,
		ModelRoleAuditor,
		ModelRoleScenario,
		ModelRoleRealism,
		ModelRoleEmbedding,
	}
}

// Model capabilities accepted by BenchmarkModelRole.Capabilities. They are
// advisory in this release: no adapter is blocked by a declared capability.
const (
	ModelCapabilityChatCompletions  = "chat_completions"
	ModelCapabilityStructuredOutput = "structured_output"
	ModelCapabilityToolCalling      = "tool_calling"
	ModelCapabilityVision           = "vision"
	ModelCapabilityEmbeddings       = "embeddings"
	ModelCapabilityTokenizerAccess  = "tokenizer_access"
)

// ModelCapabilities returns the closed set of accepted model capability names.
func ModelCapabilities() []string {
	return []string{
		ModelCapabilityChatCompletions,
		ModelCapabilityStructuredOutput,
		ModelCapabilityToolCalling,
		ModelCapabilityVision,
		ModelCapabilityEmbeddings,
		ModelCapabilityTokenizerAccess,
	}
}

// Tokenizer sources accepted by BenchmarkTokenizer.Source.
const (
	TokenizerSourceModelName    = "model_name"
	TokenizerSourceHFRepo       = "hf_repo"
	TokenizerSourceExplicitPath = "explicit_path"
)

// TokenizerSources returns the closed set of accepted tokenizer sources.
func TokenizerSources() []string {
	return []string{
		TokenizerSourceModelName,
		TokenizerSourceHFRepo,
		TokenizerSourceExplicitPath,
	}
}

// Test data types accepted by BenchmarkTestData.AcceptedTypes. The values are
// exactly the TestDataRef.Type values; the section adds no enum of its own.
const (
	TestDataTypeDataSet         = "data_set"
	TestDataTypePreRecordedData = "pre_recorded_data"
)

// TestDataTypes returns the closed set of accepted test data types.
func TestDataTypes() []string {
	return []string{
		TestDataTypeDataSet,
		TestDataTypePreRecordedData,
	}
}

// Test data requirements accepted by BenchmarkTestData.Requirement. The value
// replaces a boolean so a consumer can tell a hard requirement (ATIF) from an
// adapter that can obtain input another way (IBM CLEAR reads traces from
// MLflow) instead of over-blocking a valid configuration.
const (
	// TestDataRequirementRequired - the job must supply a test_data_ref.
	TestDataRequirementRequired = "required"
	// TestDataRequirementOptionalWithAlternatives - a test_data_ref may be
	// supplied, and the adapter can also obtain input through a mechanism that
	// is not a TestDataRef.type.
	TestDataRequirementOptionalWithAlternatives = "optional_with_alternatives"
	// TestDataRequirementBundled - no external data accepted; the data ships
	// with the adapter image.
	TestDataRequirementBundled = "bundled"
	// TestDataRequirementGenerated - no external data accepted; the adapter
	// synthesises its input at run time.
	TestDataRequirementGenerated = "generated"
)

// TestDataRequirements returns the closed set of accepted test data requirements.
func TestDataRequirements() []string {
	return []string{
		TestDataRequirementRequired,
		TestDataRequirementOptionalWithAlternatives,
		TestDataRequirementBundled,
		TestDataRequirementGenerated,
	}
}

// BenchmarkMetadata is the declarative, machine-readable capability metadata a
// benchmark declares for the UI, MCP clients and request validation. It
// describes capability, never values: models, credentials, dataset locations
// and parameter values stay in the evaluation job.
//
// The schema is closed: unknown keys are rejected so a typo cannot silently
// switch validation off for a benchmark. A section a block omits means the
// adapter's documented default path, which is the behaviour of a benchmark
// that declares no metadata at all.
type BenchmarkMetadata struct {
	// SchemaVersion is required and must be BenchmarkMetadataSchemaVersion.
	SchemaVersion int `mapstructure:"schema_version" yaml:"schema_version" json:"schema_version"`

	// EvaluationTargets declares the kind of AI entity this benchmark
	// evaluates. It is required, non-empty and benchmark-only; the
	// collection-level answer is the union of its benchmarks' values.
	EvaluationTargets []string `mapstructure:"evaluation_targets" yaml:"evaluation_targets" json:"evaluation_targets,omitempty"`

	// Parameters holds a parameter schema, not values.
	Parameters []BenchmarkParameter `mapstructure:"parameters" yaml:"parameters" json:"parameters,omitempty"`

	// ModelRoles declares the model roles this benchmark resolves.
	ModelRoles []BenchmarkModelRole `mapstructure:"model_roles" yaml:"model_roles" json:"model_roles,omitempty"`

	// Tokenizer declares whether the benchmark needs a tokenizer and where an
	// adapter may derive it from.
	Tokenizer *BenchmarkTokenizer `mapstructure:"tokenizer" yaml:"tokenizer" json:"tokenizer,omitempty"`

	// TestData declares whether the benchmark needs a test_data_ref.
	TestData *BenchmarkTestData `mapstructure:"test_data" yaml:"test_data" json:"test_data,omitempty"`
}

// BenchmarkParameter is one entry of a benchmark parameter schema. It is
// explicitly distinct from collection and job parameters, which are values.
type BenchmarkParameter struct {
	Name         string                   `mapstructure:"name" yaml:"name" json:"name"`
	Type         string                   `mapstructure:"type" yaml:"type" json:"type"`
	Required     bool                     `mapstructure:"required" yaml:"required" json:"required,omitempty"`
	RequiredWhen *BenchmarkRequiredWhen   `mapstructure:"required_when" yaml:"required_when" json:"required_when,omitempty"`
	Default      any                      `mapstructure:"default" yaml:"default" json:"default"`
	Enum         []any                    `mapstructure:"enum" yaml:"enum" json:"enum,omitempty"`
	Items        *BenchmarkParameterItems `mapstructure:"items" yaml:"items" json:"items,omitempty"`
	Minimum      *float64                 `mapstructure:"minimum" yaml:"minimum" json:"minimum,omitempty"`
	Maximum      *float64                 `mapstructure:"maximum" yaml:"maximum" json:"maximum,omitempty"`
	Description  string                   `mapstructure:"description" yaml:"description" json:"description,omitempty"`
}

// BenchmarkParameterItems describes the element type of an array parameter.
type BenchmarkParameterItems struct {
	Type string `mapstructure:"type" yaml:"type" json:"type"`
}

// BenchmarkRequiredWhen is the object form of a conditional requirement. It
// replaces prose such as "required when scoring_mode is reference": Parameter
// names another parameter declared by the same block and Equals holds a
// literal of that parameter's type.
type BenchmarkRequiredWhen struct {
	Parameter string `mapstructure:"parameter" yaml:"parameter" json:"parameter"`
	Equals    any    `mapstructure:"equals" yaml:"equals" json:"equals"`
}

// BenchmarkModelRole is one entry of a benchmark model role declaration.
//
// Default names what a role binding inherits when the job does not supply one:
// the target (the evaluated model), another role name (resolved transitively;
// cycles are rejected), or a literal model name. SeparateConnection means the
// role must not share the target connection; its credentials and endpoint come
// from <role>_api-key and <role>_url in model.auth.secret_ref.
type BenchmarkModelRole struct {
	Role               string                 `mapstructure:"role" yaml:"role" json:"role"`
	Required           bool                   `mapstructure:"required" yaml:"required" json:"required,omitempty"`
	RequiredWhen       *BenchmarkRequiredWhen `mapstructure:"required_when" yaml:"required_when" json:"required_when,omitempty"`
	Default            string                 `mapstructure:"default" yaml:"default" json:"default,omitempty"`
	SeparateConnection bool                   `mapstructure:"separate_connection" yaml:"separate_connection" json:"separate_connection,omitempty"`
	Capabilities       []string               `mapstructure:"capabilities" yaml:"capabilities" json:"capabilities,omitempty"`
}

// BenchmarkTokenizer declares the tokenizer requirement of a benchmark.
// Required is authoritative; Source, Parameter and Default describe how the
// adapter may resolve it.
type BenchmarkTokenizer struct {
	Required  bool   `mapstructure:"required" yaml:"required" json:"required"`
	Source    string `mapstructure:"source" yaml:"source" json:"source,omitempty"`
	Parameter string `mapstructure:"parameter" yaml:"parameter" json:"parameter,omitempty"`
	Default   string `mapstructure:"default" yaml:"default" json:"default,omitempty"`
}

// BenchmarkTestData declares the test data requirement of a benchmark.
// Requirement states whether the benchmark can run without caller-supplied
// test data and is authoritative; AcceptedTypes lists what a job may supply.
// Example is UI prefill only and never reaches an adapter, the init container
// or the sidecar.
type BenchmarkTestData struct {
	// Requirement is required and is one of TestDataRequirements().
	Requirement string `mapstructure:"requirement" yaml:"requirement" json:"requirement"`
	// AcceptedTypes is always rendered: an authored empty list means no
	// external test data is accepted, which differs from omitting the section.
	AcceptedTypes []string       `mapstructure:"accepted_types" yaml:"accepted_types" json:"accepted_types"`
	Example       map[string]any `mapstructure:"example" yaml:"example" json:"example,omitempty"`
}

// MarshalJSON renders accepted_types as [] when it is nil, so an omitted value
// never surfaces as null. For bundled and generated the empty list is the valid
// declaration -- no external test data accepted -- and a null would read as
// "not declared" instead.
func (testData BenchmarkTestData) MarshalJSON() ([]byte, error) {
	type plain BenchmarkTestData
	if testData.AcceptedTypes == nil {
		testData.AcceptedTypes = []string{}
	}
	return json.Marshal(plain(testData))
}
