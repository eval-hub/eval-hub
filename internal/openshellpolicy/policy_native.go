package openshellpolicy

// Explicit mapping for the native OpenShell sandbox policy schema (the
// authored YAML/JSON format) onto the SDK's Go types. Decoding straight into
// the SDK types silently drops everything whose name differs from a Go field
// name — network_policies, include_workdir, run_as_user and friends all
// vanish — so the loader decodes into these native structs first, rejects
// unknown fields everywhere, and maps across explicitly. Decode errors are
// safe diagnostics: they identify the field or the expected type and never
// include values from the policy document.

import (
	"github.com/ai-openshell/sdk-go/openshell/v1/types"
)

type nativePolicy struct {
	Version            *uint32                                  `json:"version"`
	Filesystem         *nativeFilesystemPolicy                  `json:"filesystem_policy"`
	Landlock           *nativeLandlockPolicy                    `json:"landlock"`
	Process            *nativeProcessPolicy                     `json:"process"`
	NetworkPolicies    map[string]nativeNetworkPolicyRule       `json:"network_policies"`
	NetworkMiddlewares map[string]nativeNetworkMiddlewareConfig `json:"network_middlewares"`
}

type nativeFilesystemPolicy struct {
	IncludeWorkdir bool     `json:"include_workdir"`
	ReadOnly       []string `json:"read_only"`
	ReadWrite      []string `json:"read_write"`
}

type nativeLandlockPolicy struct {
	Compatibility string `json:"compatibility"`
}

type nativeProcessPolicy struct {
	RunAsUser  string `json:"run_as_user"`
	RunAsGroup string `json:"run_as_group"`
}

type nativeNetworkPolicyRule struct {
	Name      string                        `json:"name"`
	Endpoints []nativeNetworkPolicyEndpoint `json:"endpoints"`
	Binaries  []nativePolicyNetworkBinary   `json:"binaries"`
}

type nativePolicyNetworkBinary struct {
	Path string `json:"path"`
}

type nativeNetworkPolicyEndpoint struct {
	Host                         string                            `json:"host"`
	Port                         uint32                            `json:"port"`
	Ports                        []uint32                          `json:"ports"`
	Protocol                     string                            `json:"protocol"`
	TLS                          string                            `json:"tls"`
	Enforcement                  string                            `json:"enforcement"`
	Access                       string                            `json:"access"`
	Rules                        []nativeL7Rule                    `json:"rules"`
	DenyRules                    []nativeL7Criteria                `json:"deny_rules"`
	AllowedIPs                   []string                          `json:"allowed_ips"`
	Path                         string                            `json:"path"`
	AllowEncodedSlash            bool                              `json:"allow_encoded_slash"`
	PersistedQueries             string                            `json:"persisted_queries"`
	GraphqlPersistedQueries      map[string]nativeGraphqlOperation `json:"graphql_persisted_queries"`
	GraphqlMaxBodyBytes          *uint32                           `json:"graphql_max_body_bytes"`
	CredentialSigning            string                            `json:"credential_signing"`
	SigningService               string                            `json:"signing_service"`
	SigningRegion                string                            `json:"signing_region"`
	JSONRPC                      *nativeJSONRPCOptions             `json:"json_rpc"`
	Mcp                          *nativeMcpOptions                 `json:"mcp"`
	WebsocketCredentialRewrite   bool                              `json:"websocket_credential_rewrite"`
	RequestBodyCredentialRewrite bool                              `json:"request_body_credential_rewrite"`
	AllowUninspectedCredentials  bool                              `json:"allow_uninspected_credentials"`
	CredentialBinding            *nativeCredentialBinding          `json:"credential_binding"`
}

type nativeJSONRPCOptions struct {
	MaxBodyBytes uint32 `json:"max_body_bytes"`
}

type nativeMcpOptions struct {
	MaxBodyBytes            uint32   `json:"max_body_bytes"`
	StrictToolNames         *bool    `json:"strict_tool_names"`
	AllowAllKnownMcpMethods *bool    `json:"allow_all_known_mcp_methods"`
	Versions                []string `json:"versions"`
}

type nativeGraphqlOperation struct {
	OperationType string   `json:"operation_type"`
	OperationName string   `json:"operation_name"`
	Fields        []string `json:"fields"`
}

type nativeCredentialBinding struct {
	Provider string `json:"provider"`
}

type nativeL7Criteria struct {
	Method        string         `json:"method"`
	Path          string         `json:"path"`
	Command       string         `json:"command"`
	Query         map[string]any `json:"query"`
	OperationType string         `json:"operation_type"`
	OperationName string         `json:"operation_name"`
	Fields        []string       `json:"fields"`
	Tool          any            `json:"tool"`
	Params        map[string]any `json:"params"`
}

type nativeL7Rule struct {
	Allow *nativeL7Criteria `json:"allow"`
}

type nativeMiddlewareEndpointSelector struct {
	Include []string `json:"include"`
	Exclude []string `json:"exclude"`
}

type nativeNetworkMiddlewareConfig struct {
	Name       string                            `json:"name"`
	Middleware string                            `json:"middleware"`
	Config     map[string]any                    `json:"config"`
	OnError    string                            `json:"on_error"`
	Endpoints  *nativeMiddlewareEndpointSelector `json:"endpoints"`
	Order      int32                             `json:"order"`
}

var nativeTLSValues = map[string]types.NetworkTLSMode{
	"auto":        types.NetworkTLSModeUnspecified,
	"automatic":   types.NetworkTLSModeUnspecified,
	"skip":        types.NetworkTLSModeSkip,
	"terminate":   types.NetworkTLSModeTerminate,
	"passthrough": types.NetworkTLSModePassthrough,
}

var nativeEnforcementValues = map[string]types.NetworkEnforcementMode{
	"audit":   types.NetworkEnforcementModeAudit,
	"enforce": types.NetworkEnforcementModeEnforce,
}

var nativeAccessValues = map[string]types.NetworkAccessPreset{
	"read-only":  types.NetworkAccessPresetReadOnly,
	"read-write": types.NetworkAccessPresetReadWrite,
	"full":       types.NetworkAccessPresetFull,
}
