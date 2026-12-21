package main

import (
	"fmt"
	"strings"

	"github.com/ai-openshell/sdk-go/openshell/v1/types"
)

func deleteOutcomeString(o types.DeletionOutcome) string {
	switch o {
	case types.DeletionCompleted:
		return "completed"
	case types.DeletionAccepted:
		return "accepted"
	case types.DeletionAlreadyAbsent:
		return "already_absent"
	default:
		return fmt.Sprintf("unspecified(%d)", int32(o))
	}
}

func deleteOutcomeStringSafe(del *types.DeletionResult) string {
	if del == nil {
		return "no_result"
	}
	return deleteOutcomeString(del.Outcome)
}

func apparentAdmin(user *types.CurrentUser) bool {
	if user == nil {
		return false
	}
	for _, role := range user.Roles {
		if strings.Contains(strings.ToLower(role), "admin") {
			return true
		}
	}
	return false
}

func driverStrings(drivers []types.ComputeDriverInfo) []string {
	names := make([]string, 0, len(drivers))
	for _, d := range drivers {
		name := d.Name
		if name == "" {
			name = d.DriverName
		}
		version := d.DriverVersion
		if version == "" {
			version = "unknown"
		}
		names = append(names, name+":"+version)
	}
	return names
}

func extensionStrings(extensions []types.ExtensionInfo) []string {
	names := make([]string, 0, len(extensions))
	for _, ext := range extensions {
		name := ext.ConfiguredName
		if name == "" {
			name = ext.ImplementationName
		}
		version := ext.ImplementationVersion
		if version == "" {
			version = "unknown"
		}
		names = append(names, fmt.Sprintf("%s/%s:%s", ext.Kind, name, version))
	}
	return names
}

func sandboxPhaseString(phase types.SandboxPhase) string {
	if phase == "" {
		return "Unknown"
	}
	return string(phase)
}

func policyStatusString(status types.PolicyLoadStatus) string {
	return status.String()
}
