package k8s

import (
	"context"
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	modelAPIKeySuffix  = "_api-key"
	modelSATokenSuffix = "_sa_token"
	modelURLSuffix     = "_url"
	modelHFTokenKey    = "hf-token"
	modelCACertKey     = "ca_cert"
	modelSingleAPIKey  = "api-key"
)

// isModelCredentialKey reports whether k is a proxy-injectable credential key
// (api-key, *_api-key, *_sa_token, or *_url).
func isModelCredentialKey(k string) bool {
	return k == modelSingleAPIKey ||
		strings.HasSuffix(k, modelAPIKeySuffix) ||
		strings.HasSuffix(k, modelSATokenSuffix) ||
		strings.HasSuffix(k, modelURLSuffix)
}

// hasModelRoleURL reports whether the Secret declares a role endpoint.
func hasModelRoleURL(data map[string][]byte) bool {
	for key, value := range data {
		if strings.HasSuffix(key, modelURLSuffix) && strings.TrimSpace(string(value)) != "" {
			return true
		}
	}
	return false
}

// incompleteModelRoleURLKeys returns the sorted <role>_url keys in the secret
// data that declare a non-empty endpoint but have no usable credential
// reference for that role. A role is usable when it pairs a <role>_url with
// either a non-empty <role>_api-key or a <role>_sa_token entry of any value:
// an empty _sa_token is a valid configuration (it tells the sidecar to inject
// the job's service-account token), while an empty _api-key is not (the sidecar
// rejects empty api-key credentials at request time). Without the pairing the
// sidecar proxy cannot route or authenticate the role when no model URL
// configures a default target, so callers fail these setups loudly instead of
// rewriting an endpoint the adapter cannot use.
func incompleteModelRoleURLKeys(data map[string][]byte) []string {
	var incomplete []string
	for key, value := range data {
		if !strings.HasSuffix(key, modelURLSuffix) || strings.TrimSpace(string(value)) == "" {
			continue
		}
		role := strings.TrimSuffix(key, modelURLSuffix)
		_, hasSAToken := data[role+modelSATokenSuffix]
		if hasSAToken || strings.TrimSpace(string(data[role+modelAPIKeySuffix])) != "" {
			continue
		}
		incomplete = append(incomplete, key)
	}
	slices.Sort(incomplete)
	return incomplete
}

// modelSecretInfo holds the result of inspecting the model credential secret.
type modelSecretInfo struct {
	// hasCredentialKeys is true when the secret contains at least one proxy-injectable
	// key (api-key, *_api-key, *_sa_token, or *_url), meaning credential injection should be activated.
	hasCredentialKeys bool
	// data is the full secret data, populated when hasCredentialKeys is true so callers
	// can build the internalModelRef secret without a second API call.
	data map[string][]byte
}

// inspectModelSecret reads the model credential secret and reports whether it contains
// proxy-injectable credential keys. When hasCredentialKeys=true the full data map is
// returned so the caller can pass it directly to buildInternalModelRefSecret without a
// second GetSecret call. When hasCredentialKeys=false (e.g. ca_cert-only secret), no
// internalModelRef secret is created and no model proxy is started.
func inspectModelSecret(ctx context.Context, namespace, secretName string, helper *KubernetesHelper) (modelSecretInfo, error) {
	realSecret, err := helper.GetSecret(ctx, namespace, secretName)
	if err != nil {
		return modelSecretInfo{}, fmt.Errorf("get model credential secret %q: %w", secretName, err)
	}
	for k := range realSecret.Data {
		if isModelCredentialKey(k) {
			return modelSecretInfo{hasCredentialKeys: true, data: realSecret.Data}, nil
		}
	}
	return modelSecretInfo{}, nil
}

// buildInternalModelRefSecret creates the ephemeral internalModelRef secret in namespace
// from the already-read model credential secret data. Only called when hasCredentialKeys=true
// (verified by inspectModelSecret, which also provides the data to avoid a second API call).
//
// Key filtering rules applied to model credential secret keys:
//
//   - "api-key"          → value becomes "api-key:ref" (sidecar injects real key)
//   - "*_api-key" suffix → value becomes "<key>:ref"   (sidecar injects real key)
//   - "*_sa_token" suffix → value becomes "<key>:ref"   (sidecar injects SA token when value empty)
//   - "*_url" suffix     → value becomes sidecarProxyURL with the original URL path preserved
//     (same rewrite as primary model.url via rewriteModelURLForSidecar)
//   - "hf-token"         → omitted; projected directly from the model credential secret
//   - "ca_cert"          → omitted; projected directly from the model credential secret
//   - all other keys     → omitted (conservative; avoids leaking unknown fields)
//
// The internalModelRef secret contains only synthetic ref/placeholder values — no real credentials.
func buildInternalModelRefSecret(
	ctx context.Context,
	namespace string,
	refSecretName string,
	data map[string][]byte,
	sidecarProxyURL string,
	labels map[string]string,
	helper *KubernetesHelper,
) (*corev1.Secret, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("model credential secret data is empty")
	}

	refData := make(map[string][]byte, len(data))
	for k, v := range data {
		switch {
		case isModelCredentialKey(k):
			if strings.HasSuffix(k, modelURLSuffix) {
				rewritten, err := rewriteModelURLForSidecar(sidecarProxyURL, string(v))
				if err != nil {
					return nil, fmt.Errorf("model credential secret key %q: %w", k, err)
				}
				refData[k] = []byte(rewritten)
			} else {
				refData[k] = []byte(k + modelRefValueSuffix)
			}
		case k == modelHFTokenKey || k == modelCACertKey:
			// projected directly from the model credential secret into the adapter volume
		default:
			// unknown key — omitted from the internalModelRef secret (conservative; avoids leaking unknown fields)
		}
	}

	if len(refData) == 0 {
		return nil, fmt.Errorf("model credential secret data contains no recognised credential keys (expected %q or keys with %q, %q, or %q suffix)",
			modelSingleAPIKey, modelAPIKeySuffix, modelSATokenSuffix, modelURLSuffix)
	}

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      refSecretName,
			Namespace: namespace,
			Labels:    labels,
		},
		Data: refData,
	}
	return helper.CreateSecret(ctx, namespace, secret)
}

// modelRefValueSuffix is shared between secret_builder.go and model_proxy.go.
// Defined here so both sides stay in sync without a cross-package import cycle.
const modelRefValueSuffix = ":ref"
