package benchmarkmetadata

import (
	"fmt"
	"strings"

	"github.com/eval-hub/eval-hub/pkg/api"
)

func validateParameter(parameter *api.BenchmarkParameter, path string) error {
	if !contains(api.BenchmarkParameterTypes(), parameter.Type) {
		return fieldError(path+".type", "unknown parameter type %q; accepted values: %s", parameter.Type, strings.Join(api.BenchmarkParameterTypes(), ", "))
	}
	if parameter.Type == api.BenchmarkParameterTypeArray {
		if parameter.Items == nil {
			return fieldError(path+".items", "is required when type is array")
		}
		if !contains(api.BenchmarkParameterTypes(), parameter.Items.Type) {
			return fieldError(path+".items.type", "unknown parameter type %q; accepted values: %s", parameter.Items.Type, strings.Join(api.BenchmarkParameterTypes(), ", "))
		}
		if parameter.Items.Type == api.BenchmarkParameterTypeArray {
			return fieldError(path+".items.type", "nested array parameters are not supported")
		}
	} else if parameter.Items != nil {
		return fieldError(path+".items", "is only allowed when type is array")
	}

	if len(parameter.Enum) > 0 {
		switch parameter.Type {
		case api.BenchmarkParameterTypeString, api.BenchmarkParameterTypeInteger, api.BenchmarkParameterTypeNumber:
		default:
			return fieldError(path+".enum", "is only allowed for string, integer or number parameters")
		}
		for i, member := range parameter.Enum {
			if !valueMatchesType(member, parameter.Type) {
				return fieldError(fmt.Sprintf("%s.enum[%d]", path, i), "must be a %s literal", parameter.Type)
			}
		}
	}

	if parameter.Minimum != nil || parameter.Maximum != nil {
		if parameter.Type != api.BenchmarkParameterTypeInteger && parameter.Type != api.BenchmarkParameterTypeNumber {
			return fieldError(path+".minimum", "minimum and maximum are only allowed for integer or number parameters")
		}
		if parameter.Minimum != nil && parameter.Maximum != nil && *parameter.Minimum > *parameter.Maximum {
			return fieldError(path+".maximum", "must be greater than or equal to minimum")
		}
	}

	if parameter.Default != nil {
		if err := validateValue(parameter.Default, parameter, path+".default"); err != nil {
			return err
		}
	}
	return nil
}

func validateValue(value any, parameter *api.BenchmarkParameter, path string) error {
	if !valueMatchesType(value, parameter.Type) {
		return fieldError(path, "must be a %s literal", parameter.Type)
	}
	if len(parameter.Enum) > 0 {
		matched := false
		for _, member := range parameter.Enum {
			if valuesEqual(value, member) {
				matched = true
				break
			}
		}
		if !matched {
			return fieldError(path, "must be one of the declared enum values")
		}
	}
	if number, ok := numericValue(value); ok {
		if parameter.Minimum != nil && number < *parameter.Minimum {
			return fieldError(path, "must be greater than or equal to %v", *parameter.Minimum)
		}
		if parameter.Maximum != nil && number > *parameter.Maximum {
			return fieldError(path, "must be less than or equal to %v", *parameter.Maximum)
		}
	}
	if parameter.Type == api.BenchmarkParameterTypeArray && parameter.Items != nil {
		for i, element := range arrayElements(value) {
			if !valueMatchesType(element, parameter.Items.Type) {
				return fieldError(fmt.Sprintf("%s[%d]", path, i), "must be a %s literal", parameter.Items.Type)
			}
		}
	}
	return nil
}

func validateRequiredWhen(condition *api.BenchmarkRequiredWhen, parameters map[string]*api.BenchmarkParameter, path string) error {
	if condition == nil {
		return nil
	}
	if strings.TrimSpace(condition.Parameter) == "" {
		return fieldError(path+".parameter", "is required")
	}
	parameter, ok := parameters[condition.Parameter]
	if !ok {
		return fieldError(path+".parameter", "must name a parameter declared by this block; unknown parameter %q", condition.Parameter)
	}
	if condition.Equals == nil {
		return fieldError(path+".equals", "is required")
	}
	if !valueMatchesType(condition.Equals, parameter.Type) {
		return fieldError(path+".equals", "must be a %s literal to match parameter %q", parameter.Type, parameter.Name)
	}
	return nil
}

// validateTestData validates the test data requirement and its consistency with
// accepted_types: a requirement that forbids external data cannot accept a type,
// and one that needs or allows a test_data_ref must say which types it accepts.
func validateTestData(testData *api.BenchmarkTestData, path string) error {
	if testData.Requirement == "" {
		return fieldError(path+".requirement", "is required; accepted values: %s", strings.Join(api.TestDataRequirements(), ", "))
	}
	if !contains(api.TestDataRequirements(), testData.Requirement) {
		return fieldError(path+".requirement", "unknown test data requirement %q; accepted values: %s", testData.Requirement, strings.Join(api.TestDataRequirements(), ", "))
	}
	for i, acceptedType := range testData.AcceptedTypes {
		if !contains(api.TestDataTypes(), acceptedType) {
			return fieldError(fmt.Sprintf("%s.accepted_types[%d]", path, i), "unknown test data type %q; accepted values: %s", acceptedType, strings.Join(api.TestDataTypes(), ", "))
		}
	}
	switch testData.Requirement {
	case api.TestDataRequirementBundled, api.TestDataRequirementGenerated:
		if len(testData.AcceptedTypes) > 0 {
			return fieldError(path+".accepted_types", "must be empty when requirement is %q: the benchmark accepts no external test data", testData.Requirement)
		}
	default:
		if len(testData.AcceptedTypes) == 0 {
			return fieldError(path+".accepted_types", "must declare at least one accepted type when requirement is %q", testData.Requirement)
		}
	}
	return nil
}

// validateRoleDefaults rejects a role default cycle. A default that names no
// declared role is a literal model name and needs no resolution.
func validateRoleDefaults(roles []api.BenchmarkModelRole, byName map[string]*api.BenchmarkModelRole, path string) error {
	for i := range roles {
		role := &roles[i]
		if role.Default == "" {
			continue
		}
		if _, ok := byName[role.Default]; !ok {
			continue
		}
		seen := make(map[string]struct{}, len(roles))
		chain := make([]string, 0, len(roles))
		current := role.Role
		for {
			if _, cycle := seen[current]; cycle {
				chain = append(chain, current)
				return fieldError(fmt.Sprintf("%s.model_roles[%d].default", path, i), "role default cycle detected: %s", strings.Join(chain, " -> "))
			}
			seen[current] = struct{}{}
			chain = append(chain, current)
			next := byName[current].Default
			if _, ok := byName[next]; !ok {
				break
			}
			current = next
		}
	}
	return nil
}
