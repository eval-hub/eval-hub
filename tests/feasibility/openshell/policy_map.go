package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/ai-openshell/sdk-go/openshell/v1/types"
)

// decodeNativePolicy decodes a policy document (JSON bytes) into the native
// structs. Unknown fields at every level are rejected; the returned errors
// never include values from the document.
func decodeNativePolicy(raw []byte) (*nativePolicy, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var policy nativePolicy
	if err := dec.Decode(&policy); err != nil {
		return nil, safeDecodeError(err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("policy file: unexpected content after the document")
	}
	if policy.Version == nil {
		return nil, fmt.Errorf("field version: required")
	}
	if *policy.Version != 1 {
		return nil, fmt.Errorf("field version: expected 1")
	}
	return &policy, nil
}

// safeDecodeError converts a decoder error into a diagnostic that identifies
// the field or the expected type without echoing any value from the input.
func safeDecodeError(err error) error {
	var unmarshalType *json.UnmarshalTypeError
	if errors.As(err, &unmarshalType) {
		field := unmarshalType.Field
		if unmarshalType.Struct != "" {
			if field != "" {
				field = unmarshalType.Struct + "." + field
			} else {
				field = unmarshalType.Struct
			}
		}
		return fmt.Errorf("field %q: expected %s", field, unmarshalType.Type)
	}
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) {
		return fmt.Errorf("policy file: invalid JSON syntax")
	}
	var invalid *json.InvalidUnmarshalError
	if errors.As(err, &invalid) {
		return fmt.Errorf("policy file: cannot decode document")
	}
	// DisallowUnknownFields reports `json: unknown field "name"`. The field
	// name is a schema identifier, not a policy value; keep it and nothing else.
	if msg := err.Error(); strings.HasPrefix(msg, "json: unknown field ") {
		field := strings.TrimPrefix(msg, "json: unknown field ")
		field = strings.Trim(field, "\"")
		return fmt.Errorf("unknown field %q", field)
	}
	return fmt.Errorf("policy file does not match the policy schema")
}

func derefUint32(p *uint32) uint32 {
	if p == nil {
		return 0
	}
	return *p
}

// lookupEnum maps the documented native string values onto SDK enum values.
// An unknown non-empty value is a schema violation, reported with the field
// name and the allowed values only — never the input.
func lookupEnum[T ~int32](value string, allowed map[string]T, field string) (T, error) {
	var zero T
	if value == "" {
		return zero, nil
	}
	if v, ok := allowed[value]; ok {
		return v, nil
	}
	keys := make([]string, 0, len(allowed))
	for k := range allowed {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return zero, fmt.Errorf("field %s: expected one of %s", field, strings.Join(keys, ", "))
}

func mapL7Matcher(in map[string]nativeL7QueryMatcher) map[string]types.L7QueryMatcher {
	if in == nil {
		return nil
	}
	out := make(map[string]types.L7QueryMatcher, len(in))
	for k, v := range in {
		out[k] = types.L7QueryMatcher{Glob: v.Glob, Any: v.Any}
	}
	return out
}

func mapL7Criteria(in *nativeL7Criteria) *types.L7Allow {
	if in == nil {
		return nil
	}
	return &types.L7Allow{
		Method:        in.Method,
		Path:          in.Path,
		Command:       in.Command,
		Query:         mapL7Matcher(in.Query),
		OperationType: in.OperationType,
		OperationName: in.OperationName,
		Fields:        in.Fields,
		Params:        mapL7Matcher(in.Params),
	}
}

func mapL7Deny(in nativeL7Criteria) types.L7DenyRule {
	return types.L7DenyRule{
		Method:        in.Method,
		Path:          in.Path,
		Command:       in.Command,
		Query:         mapL7Matcher(in.Query),
		OperationType: in.OperationType,
		OperationName: in.OperationName,
		Fields:        in.Fields,
		Params:        mapL7Matcher(in.Params),
	}
}

func mapEndpoint(ep nativeNetworkPolicyEndpoint) (*types.PolicyNetworkEndpoint, error) {
	out := &types.PolicyNetworkEndpoint{
		Host:                         ep.Host,
		Port:                         ep.Port,
		Ports:                        ep.Ports,
		Protocol:                     ep.Protocol,
		AllowedIPs:                   ep.AllowedIPs,
		Path:                         ep.Path,
		AllowEncodedSlash:            ep.AllowEncodedSlash,
		PersistedQueries:             ep.PersistedQueries,
		GraphqlMaxBodyBytes:          derefUint32(ep.GraphqlMaxBodyBytes),
		WebsocketCredentialRewrite:   ep.WebsocketCredentialRewrite,
		RequestBodyCredentialRewrite: ep.RequestBodyCredentialRewrite,
		AllowUninspectedCredentials:  ep.AllowUninspectedCredentials,
	}
	var err error
	if out.TLS, err = lookupEnum(ep.TLS, nativeTLSValues, "tls"); err != nil {
		return nil, err
	}
	if out.Enforcement, err = lookupEnum(ep.Enforcement, nativeEnforcementValues, "enforcement"); err != nil {
		return nil, err
	}
	if out.Access, err = lookupEnum(ep.Access, nativeAccessValues, "access"); err != nil {
		return nil, err
	}
	for i := range ep.Rules {
		rule := &ep.Rules[i]
		if rule.Allow == nil {
			return nil, fmt.Errorf("field rules[%d].allow: required", i)
		}
		out.Rules = append(out.Rules, types.L7Rule{Allow: mapL7Criteria(rule.Allow)})
	}
	for i := range ep.DenyRules {
		out.DenyRules = append(out.DenyRules, mapL7Deny(ep.DenyRules[i]))
	}
	if ep.GraphqlPersistedQueries != nil {
		out.GraphqlPersistedQueries = make(map[string]types.GraphqlOperation, len(ep.GraphqlPersistedQueries))
		for name, op := range ep.GraphqlPersistedQueries {
			out.GraphqlPersistedQueries[name] = types.GraphqlOperation{
				OperationType: op.OperationType,
				OperationName: op.OperationName,
				Fields:        op.Fields,
			}
		}
	}
	if ep.Mcp != nil {
		out.Mcp = &types.McpOptions{
			StrictToolNames:         ep.Mcp.StrictToolNames,
			AllowAllKnownMcpMethods: ep.Mcp.AllowAllKnownMcpMethods,
			Versions:                ep.Mcp.Versions,
		}
	}
	if ep.CredentialBinding != nil {
		out.CredentialBinding = &types.NetworkCredentialBinding{Provider: ep.CredentialBinding.Provider}
	}
	if ep.JSONRPC != nil {
		out.JSONRPCMaxBodyBytes = derefUint32(ep.JSONRPC.JSONRPCMaxBodyBytes)
	}
	return out, nil
}

func mapNetworkRule(name string, rule nativeNetworkPolicyRule) (types.NetworkPolicyRule, error) {
	out := types.NetworkPolicyRule{Name: name}
	for i := range rule.Endpoints {
		mapped, err := mapEndpoint(rule.Endpoints[i])
		if err != nil {
			return out, fmt.Errorf("network policy rule endpoint %d: %w", i, err)
		}
		out.Endpoints = append(out.Endpoints, *mapped)
	}
	for i := range rule.Binaries {
		out.Binaries = append(out.Binaries, types.PolicyNetworkBinary{Path: rule.Binaries[i].Path})
	}
	return out, nil
}

func nativeToSDK(policy *nativePolicy) (*types.SandboxPolicy, error) {
	out := &types.SandboxPolicy{}
	if policy.Version != nil {
		out.Version = *policy.Version
	}
	if policy.Filesystem != nil {
		out.Filesystem = &types.FilesystemPolicy{
			IncludeWorkdir: policy.Filesystem.IncludeWorkdir,
			ReadOnly:       policy.Filesystem.ReadOnly,
			ReadWrite:      policy.Filesystem.ReadWrite,
		}
	}
	if policy.Landlock != nil {
		out.Landlock = &types.LandlockPolicy{Compatibility: policy.Landlock.Compatibility}
	}
	if policy.Process != nil {
		out.Process = &types.ProcessPolicy{
			RunAsUser:  policy.Process.RunAsUser,
			RunAsGroup: policy.Process.RunAsGroup,
		}
	}
	if policy.NetworkPolicies != nil {
		out.NetworkPolicies = make(map[string]types.NetworkPolicyRule, len(policy.NetworkPolicies))
		for name, rule := range policy.NetworkPolicies {
			mapped, err := mapNetworkRule(name, rule)
			if err != nil {
				return nil, fmt.Errorf("network rule %q: %w", name, err)
			}
			out.NetworkPolicies[name] = mapped
		}
	}
	if policy.NetworkMiddlewares != nil {
		out.NetworkMiddlewares = make(map[string]types.NetworkMiddlewareConfig, len(policy.NetworkMiddlewares))
		for name, middleware := range policy.NetworkMiddlewares {
			cfg := types.NetworkMiddlewareConfig{
				Name:       middleware.Name,
				Middleware: middleware.Middleware,
				Config:     middleware.Config,
				OnError:    middleware.OnError,
				Order:      middleware.Order,
			}
			if cfg.Name == "" {
				cfg.Name = name // documented default: display name defaults to the key
			}
			if middleware.Endpoints != nil {
				cfg.Endpoints = &types.MiddlewareEndpointSelector{
					Include: middleware.Endpoints.Include,
					Exclude: middleware.Endpoints.Exclude,
				}
			}
			out.NetworkMiddlewares[name] = cfg
		}
	}
	return out, nil
}
