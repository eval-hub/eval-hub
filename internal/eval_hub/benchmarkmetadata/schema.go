package benchmarkmetadata

import (
	"fmt"
	"strings"

	"github.com/eval-hub/eval-hub/pkg/api"
)

// Validate checks the semantics of one decoded metadata block. path is the
// field path of the block, for example benchmarks[0].metadata, and every error
// names a path below it.
func Validate(metadata *api.BenchmarkMetadata, path string) error {
	if metadata == nil {
		return nil
	}
	if metadata.SchemaVersion != api.BenchmarkMetadataSchemaVersion {
		if metadata.SchemaVersion == 0 {
			return fieldError(path+".schema_version", "is required and must be %d", api.BenchmarkMetadataSchemaVersion)
		}
		return fieldError(path+".schema_version", "unsupported schema version %d; supported versions: %d", metadata.SchemaVersion, api.BenchmarkMetadataSchemaVersion)
	}
	if len(metadata.EvaluationTargets) == 0 {
		return fieldError(path+".evaluation_targets", "must declare at least one evaluation target (%s)", strings.Join(api.EvaluationTargets(), ", "))
	}
	for _, target := range metadata.EvaluationTargets {
		if !contains(api.EvaluationTargets(), target) {
			return fieldError(path+".evaluation_targets", "unknown evaluation target %q; accepted values: %s", target, strings.Join(api.EvaluationTargets(), ", "))
		}
	}

	parameters := make(map[string]*api.BenchmarkParameter, len(metadata.Parameters))
	for i := range metadata.Parameters {
		parameter := &metadata.Parameters[i]
		parameterPath := fmt.Sprintf("%s.parameters[%d]", path, i)
		if strings.TrimSpace(parameter.Name) == "" {
			return fieldError(parameterPath+".name", "is required")
		}
		if _, duplicate := parameters[parameter.Name]; duplicate {
			return fieldError(parameterPath+".name", "duplicate parameter name %q", parameter.Name)
		}
		parameters[parameter.Name] = parameter
		if err := validateParameter(parameter, parameterPath); err != nil {
			return err
		}
	}
	for i := range metadata.Parameters {
		parameterPath := fmt.Sprintf("%s.parameters[%d]", path, i)
		if err := validateRequiredWhen(metadata.Parameters[i].RequiredWhen, parameters, parameterPath+".required_when"); err != nil {
			return err
		}
	}

	roles := make(map[string]*api.BenchmarkModelRole, len(metadata.ModelRoles))
	for i := range metadata.ModelRoles {
		role := &metadata.ModelRoles[i]
		rolePath := fmt.Sprintf("%s.model_roles[%d]", path, i)
		if strings.TrimSpace(role.Role) == "" {
			return fieldError(rolePath+".role", "is required")
		}
		if !contains(api.ModelRoles(), role.Role) {
			return fieldError(rolePath+".role", "unknown model role %q; accepted values: %s", role.Role, strings.Join(api.ModelRoles(), ", "))
		}
		if _, duplicate := roles[role.Role]; duplicate {
			return fieldError(rolePath+".role", "duplicate model role %q", role.Role)
		}
		roles[role.Role] = role
		for j, capability := range role.Capabilities {
			if !contains(api.ModelCapabilities(), capability) {
				return fieldError(fmt.Sprintf("%s.capabilities[%d]", rolePath, j), "unknown model capability %q; accepted values: %s", capability, strings.Join(api.ModelCapabilities(), ", "))
			}
		}
		if err := validateRequiredWhen(role.RequiredWhen, parameters, rolePath+".required_when"); err != nil {
			return err
		}
	}
	if err := validateRoleDefaults(metadata.ModelRoles, roles, path); err != nil {
		return err
	}

	if metadata.Tokenizer != nil && metadata.Tokenizer.Source != "" {
		if !contains(api.TokenizerSources(), metadata.Tokenizer.Source) {
			return fieldError(path+".tokenizer.source", "unknown tokenizer source %q; accepted values: %s", metadata.Tokenizer.Source, strings.Join(api.TokenizerSources(), ", "))
		}
	}

	if metadata.TestData != nil {
		for i, acceptedType := range metadata.TestData.AcceptedTypes {
			if !contains(api.TestDataTypes(), acceptedType) {
				return fieldError(fmt.Sprintf("%s.test_data.accepted_types[%d]", path, i), "unknown test data type %q; accepted values: %s", acceptedType, strings.Join(api.TestDataTypes(), ", "))
			}
		}
	}
	return nil
}
