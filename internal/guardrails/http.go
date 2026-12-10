package guardrails

import (
	"bytes"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"io"
	"net/http"
)

// Check carries one message to the pod-local sidecar. PolicyVersion binds that
// check to the policy captured when the API admitted the job.
type Check struct {
	Role          string `json:"role"`
	Text          string `json:"text"`
	PolicyVersion string `json:"policy_version"`
}

func (c Check) Valid() bool {
	return (c.Role == InputRole || c.Role == OutputRole) && len(c.Text) > 0 && len(c.Text) <= MaxTextBytes && validIdentifier(c.PolicyVersion)
}

// Decision only carries the safe category across the sidecar boundary. A
// successful check has an empty category. Errors are represented by HTTP status.
type Decision struct {
	Category string `json:"category"`
}

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type railStatus struct {
	Status string `json:"status"`
}

type messageDecision struct {
	Index *int                  `json:"index"`
	Role  string                `json:"role"`
	Rails map[string]railStatus `json:"rails"`
}

type nemoData struct {
	Log struct {
		ActivatedRails []string           `json:"activated_rails"`
		Stats          map[string]float64 `json:"stats"`
	} `json:"log"`
}

type nemoDecision struct {
	Status    string                `json:"status"`
	Aggregate map[string]railStatus `json:"rails_status"`
	Messages  []messageDecision     `json:"messages"`
	Data      *nemoData             `json:"guardrails_data"`
}

// CheckNeMo evaluates one message using the operator-selected NeMo contract.
// The fixed model name identifies the guardrails workload to NeMo.
func CheckNeMo(ctx context.Context, client *http.Client, endpoint, token string, policy Policy, check Check) (Decision, error) {
	if !policy.Valid() || !check.Valid() || check.PolicyVersion != policy.Version || token == "" {
		return Decision{}, ErrUnavailable
	}
	if policy.ChecksAPI == NeMoV1API {
		return checkNeMoV1(ctx, client, endpoint, token, policy.rails(check.Role), check)
	}
	request := struct {
		Model    string    `json:"model"`
		Messages []message `json:"messages"`
	}{"evalhub-collection-generation", []message{{Role: check.Role, Content: check.Text}}}
	var result nemoDecision
	if err := post(ctx, client, endpoint, token, request, &result, MaxResponseBytes); err != nil {
		return Decision{}, err
	}
	return result.decision(policy.rails(check.Role), check.Role)
}

func (r nemoDecision) decision(required []rail, role string) (Decision, error) {
	if r.Status != "success" && r.Status != "blocked" || len(r.Messages) != 1 {
		return Decision{}, ErrUnavailable
	}
	m := r.Messages[0]
	if m.Index == nil || *m.Index != 0 || m.Role != role || len(m.Rails) != len(r.Aggregate) {
		return Decision{}, ErrUnavailable
	}
	categoryByRail := make(map[string]string, len(required))
	for _, check := range required {
		categoryByRail[check.name] = check.category
	}
	hasBlockedRail := false
	for name, result := range m.Rails {
		_, allowed := categoryByRail[name]
		if !allowed || (result.Status != "success" && result.Status != "blocked") || r.Aggregate[name] != result {
			return Decision{}, ErrUnavailable
		}
		if result.Status == "blocked" {
			hasBlockedRail = true
		}
	}
	activatedCategory := ""
	if r.Data != nil {
		for index, name := range r.Data.Log.ActivatedRails {
			category, known := categoryByRail[name]
			if !known || m.Rails[name].Status != "blocked" {
				return Decision{}, ErrUnavailable
			}
			if index == 0 {
				activatedCategory = category
			}
		}
	}
	if r.Status == "blocked" {
		// NeMo preserves the order of activated stop rails. Use the first one
		// when present because the policy's execution order belongs to the
		// configured service and may differ from EvalHub's rail list. Older or
		// reduced responses may omit activation details; in that case use the
		// first blocked rail in EvalHub's stable policy order. The block itself
		// remains a rejection in either case.
		if activatedCategory != "" {
			return Decision{Category: activatedCategory}, nil
		}
		for _, check := range required {
			if m.Rails[check.name].Status == "blocked" {
				return Decision{Category: check.category}, nil
			}
		}
		return Decision{}, ErrUnavailable
	}
	if hasBlockedRail || len(m.Rails) != len(required) {
		return Decision{}, ErrUnavailable
	}
	return Decision{}, nil
}

// CheckSidecar calls the pod-local route, which evaluates the authenticated
// upstream decision and never returns NeMo's response body to the worker.
func CheckSidecar(ctx context.Context, client *http.Client, endpoint string, check Check) (Decision, error) {
	if !check.Valid() {
		return Decision{}, ErrUnavailable
	}
	var result struct {
		Category *string `json:"category"`
	}
	if err := post(ctx, client, endpoint, "", check, &result, MaxResponseBytes); err != nil {
		return Decision{}, err
	}
	if result.Category == nil || (*result.Category != "" && !ValidRejection(check.Role, *result.Category)) {
		return Decision{}, ErrUnavailable
	}
	return Decision{Category: *result.Category}, nil
}

func DecodeCheck(r io.Reader) (Check, error) {
	var check Check
	if err := decode(r, MaxRequestBytes, &check); err != nil || !check.Valid() {
		return Check{}, ErrUnavailable
	}
	return check, nil
}

func post(ctx context.Context, client *http.Client, endpoint, token string, payload, result any, responseLimit int64) error {
	body, err := json.Marshal(payload)
	if err != nil || len(body) > MaxRequestBytes {
		return ErrUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return ErrUnavailable
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := client.Do(req)
	if err != nil {
		return ErrUnavailable
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return ErrUnavailable
	}
	return decode(res.Body, responseLimit, result)
}

func decode(r io.Reader, limit int64, dst any) error {
	body, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || int64(len(body)) > limit {
		return ErrUnavailable
	}
	// The accepted schema has no replacement text or rewrite fields. Unknown
	// response fields and duplicate keys cannot establish a blocking-only pass.
	if err := jsonv2.Unmarshal(body, dst, jsonv2.RejectUnknownMembers(true)); err != nil {
		return ErrUnavailable
	}
	return nil
}
