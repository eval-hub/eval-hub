package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	yamlv3 "go.yaml.in/yaml/v3"
	"sigs.k8s.io/yaml"

	"github.com/ai-openshell/sdk-go/openshell/v1/types"
)

func loadPolicyFile(path string) (*types.SandboxPolicy, string, string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, "", "", fmt.Errorf("read policy file: %w", err)
	}
	if len(raw) > maxPolicyFileBytes {
		return nil, "", "", fmt.Errorf("policy file exceeds %d bytes", maxPolicyFileBytes)
	}
	digest := sha256.Sum256(raw)

	// Both accepted formats — JSON and YAML — decode through the same
	// strictly-typed native schema: unknown fields are rejected at every
	// level, and decoder errors carry field/type diagnostics only, never
	// values from the document.
	policy, err := decodeNativePolicy(raw)
	if err != nil {
		converted, yamlErr := yamlToJSON(raw)
		if yamlErr != nil {
			return nil, "", "", fmt.Errorf("policy file is neither valid JSON nor valid YAML matching the policy schema: %v", err)
		}
		if policy, err = decodeNativePolicy(converted); err != nil {
			return nil, "", "", fmt.Errorf("decode policy file: %w", err)
		}
	}
	mapped, mapErr := nativeToSDK(policy)
	if mapErr != nil {
		return nil, "", "", fmt.Errorf("decode policy file: %w", mapErr)
	}
	return mapped, path, hex.EncodeToString(digest[:]), nil
}

func yamlToJSON(raw []byte) ([]byte, error) {
	// YAMLToJSONStrict only reads the first document. Check the entire
	// stream before converting so the policy covers the file we hashed.
	dec := yamlv3.NewDecoder(bytes.NewReader(raw))
	var document yamlv3.Node
	if err := dec.Decode(&document); err != nil {
		return nil, err
	}
	if err := dec.Decode(&document); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("policy file: unexpected content after the document")
	}
	return yaml.YAMLToJSONStrict(raw)
}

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
