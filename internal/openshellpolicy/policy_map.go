package openshellpolicy

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/ai-openshell/sdk-go/openshell/v1/types"
)

// decodeNativePolicy decodes a policy document (JSON bytes) into the native
// structs. Unknown fields at every level are rejected; the returned errors
// never include values from the document.
func decodeNativePolicy(raw []byte) (*nativePolicy, error) {
	// JSON v2 rejects duplicate names throughout the document, including
	// arbitrary middleware config maps, and matches struct fields exactly.
	var policy nativePolicy
	if err := json.Unmarshal(raw, &policy, json.RejectUnknownMembers(true)); err != nil {
		if errors.Is(err, jsontext.ErrDuplicateName) {
			return nil, errors.New("duplicate policy field")
		}
		if e, ok := errors.AsType[*json.SemanticError](err); ok && errors.Is(err, json.ErrUnknownName) {
			return nil, fmt.Errorf("unknown field %q", e.JSONPointer.LastToken())
		}
		return nil, errors.New("invalid policy field or type")
	}
	if policy.Version == nil {
		return nil, fmt.Errorf("field version: required")
	}
	if *policy.Version != 1 {
		return nil, fmt.Errorf("field version: expected 1")
	}
	return &policy, nil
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

// OpenShell v0.1.12 accepts a scalar glob or an object containing an
// array of alternatives. Only params may contain nested objects.
func matcher(value any) (types.L7QueryMatcher, error) {
	if glob, ok := value.(string); ok && glob != "" {
		return types.L7QueryMatcher{Glob: glob}, nil
	}
	object, _ := value.(map[string]any)
	alternatives, _ := object["any"].([]any)
	if len(object) != 1 || len(alternatives) == 0 {
		return types.L7QueryMatcher{}, errors.New("invalid matcher")
	}
	patterns := make([]string, len(alternatives))
	for i, value := range alternatives {
		pattern, ok := value.(string)
		if !ok || pattern == "" {
			return types.L7QueryMatcher{}, errors.New("invalid matcher alternative")
		}
		patterns[i] = pattern
	}
	return types.L7QueryMatcher{Any: patterns}, nil
}

// The wire format uses dot-separated parameter names. Never let a literal
// dotted key overwrite an equivalent nested key (or vice versa).
func flattenParams(out map[string]types.L7QueryMatcher, params map[string]any, prefix string, depth int) error {
	if depth > 64 {
		return errors.New("parameter nesting exceeds limit")
	}
	for key, value := range params {
		path := prefix + key
		if child, ok := value.(map[string]any); ok {
			if _, leaf := child["any"]; !leaf && len(child) > 0 {
				if err := flattenParams(out, child, path+".", depth+1); err != nil {
					return err
				}
				continue
			}
		}
		if _, duplicate := out[path]; duplicate {
			return errors.New("duplicate parameter matcher")
		}
		match, err := matcher(value)
		if err != nil {
			return err
		}
		out[path] = match
	}
	return nil
}

func mapL7Criteria(in nativeL7Criteria) (types.L7Allow, error) {
	out := types.L7Allow{
		Method: in.Method, Path: in.Path, Command: in.Command,
		OperationType: in.OperationType, OperationName: in.OperationName, Fields: in.Fields,
	}
	if len(in.Query) > 0 {
		out.Query = make(map[string]types.L7QueryMatcher, len(in.Query))
		for key, value := range in.Query {
			match, err := matcher(value)
			if err != nil {
				return out, err
			}
			out.Query[key] = match
		}
	}
	if len(in.Params) > 0 || in.Tool != nil {
		out.Params = make(map[string]types.L7QueryMatcher, len(in.Params))
		// The native MCP tool selector is shorthand for params.name.
		if in.Tool != nil {
			tool, err := matcher(in.Tool)
			if err != nil {
				return out, err
			}
			out.Params["name"] = tool
		}
		if err := flattenParams(out.Params, in.Params, "", 0); err != nil {
			return out, err
		}
	}
	return out, nil
}

func mapEndpoint(ep nativeNetworkPolicyEndpoint) (*types.PolicyNetworkEndpoint, error) {
	// Match OpenShell's native parser before hashing. The list takes precedence.
	if len(ep.Ports) > 0 {
		ep.Port = ep.Ports[0]
	} else if ep.Port != 0 {
		ep.Ports = []uint32{ep.Port}
	}
	out := &types.PolicyNetworkEndpoint{
		Host:                         ep.Host,
		CredentialSigning:            ep.CredentialSigning,
		SigningRegion:                ep.SigningRegion,
		SigningService:               ep.SigningService,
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
		allow, err := mapL7Criteria(*rule.Allow)
		if err != nil {
			return nil, err
		}
		out.Rules = append(out.Rules, types.L7Rule{Allow: &allow})
	}
	for i := range ep.DenyRules {
		deny, err := mapL7Criteria(ep.DenyRules[i])
		if err != nil {
			return nil, err
		}
		out.DenyRules = append(out.DenyRules, types.L7DenyRule(deny))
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
	// Both native sections use the same SDK body limit.
	if ep.Mcp != nil {
		if ep.JSONRPC != nil {
			return nil, errors.New("use only one of mcp and json_rpc")
		}
		if ep.Mcp.Versions != nil && len(ep.Mcp.Versions) == 0 {
			return nil, errors.New("empty MCP version list")
		}
		out.JSONRPCMaxBodyBytes = ep.Mcp.MaxBodyBytes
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
		out.JSONRPCMaxBodyBytes = ep.JSONRPC.MaxBodyBytes
	}
	return out, nil
}

func mapNetworkRule(name string, rule nativeNetworkPolicyRule) (types.NetworkPolicyRule, error) {
	if rule.Name != "" {
		name = rule.Name
	}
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
				return nil, fmt.Errorf("network rule: %w", err)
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
