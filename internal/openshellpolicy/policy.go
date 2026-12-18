// Package openshellpolicy loads native OpenShell sandbox policy documents
// (the authored YAML/JSON format) and maps them onto the pinned SDK's Go
// types. Decoding straight into the SDK types silently drops everything
// whose name differs from a Go field name, so the loader decodes into
// native structs first, rejects unknown fields everywhere, and maps across
// explicitly. Decode errors identify the field or the expected type and
// never include values from the policy document.
package openshellpolicy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	yamlv3 "go.yaml.in/yaml/v3"

	"github.com/ai-openshell/sdk-go/openshell/v1/types"
)

const maxPolicyFileBytes = 256 * 1024

// LoadPolicyFile reads, digests and converts a native policy document. It
// returns the SDK policy, the path and the SHA-256 of the raw file; the
// file contents are never returned.
func LoadPolicyFile(path string) (*types.SandboxPolicy, string, string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, "", "", fmt.Errorf("read policy file: %w", err)
	}
	if len(raw) > maxPolicyFileBytes {
		return nil, "", "", fmt.Errorf("policy file exceeds %d bytes", maxPolicyFileBytes)
	}
	digest := sha256.Sum256(raw)

	// Classify syntax before schema validation. Never reinterpret rejected
	// JSON (including duplicate keys) with YAML's scalar coercion rules.
	if !json.Valid(raw) {
		raw, err = yamlToJSON(raw)
		if err != nil {
			return nil, "", "", errors.New("expected one valid JSON or YAML policy document")
		}
	}
	policy, err := decodeNativePolicy(raw)
	if err != nil {
		return nil, "", "", fmt.Errorf("decode policy file: %w", err)
	}
	mapped, mapErr := nativeToSDK(policy)
	if mapErr != nil {
		return nil, "", "", fmt.Errorf("decode policy file: %w", mapErr)
	}
	return mapped, path, hex.EncodeToString(digest[:]), nil
}

func yamlToJSON(raw []byte) ([]byte, error) {
	// Decode once with YAML v3 so plain strings such as on/off stay strings.
	dec := yamlv3.NewDecoder(bytes.NewReader(raw))
	var document any
	if err := dec.Decode(&document); err != nil {
		return nil, err
	}
	if err := dec.Decode(&document); !errors.Is(err, io.EOF) {
		return nil, errors.New("policy file: unexpected content after the document")
	}
	return json.Marshal(document)
}
