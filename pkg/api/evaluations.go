package api

import (
	"fmt"
	"time"
)

// ResultType identifies what kind of data a metric produces, allowing downstream
// consumers (e.g. the EvalHub UI) to select the correct comparison renderer
// without falling back to fragile shape-based inference.
type ResultType string

const (
	ResultTypeNumeric        ResultType = "numeric"
	ResultTypeCategorical    ResultType = "categorical"
	ResultTypeArrayOrdered   ResultType = "array_ordered"
	ResultTypeArrayUnordered ResultType = "array_unordered"
	ResultTypeTimeSeries     ResultType = "time_series"
)

// DefaultResultType is the backward-compatible default for results that predate the field.
const DefaultResultType = ResultTypeNumeric

// MetricSchema describes metadata for a single metric in metrics_schema.
type MetricSchema struct {
	Name string     `json:"name" validate:"required"`
	Type ResultType `json:"type" validate:"required,oneof=numeric categorical array_ordered array_unordered time_series"`
}

// State represents the evaluation state enum
type State string

const (
	StatePending   State = "pending"
	StateRunning   State = "running"
	StateCompleted State = "completed"
	StateFailed    State = "failed"
	StateCancelled State = "cancelled"
)

// IsBenchmarkTerminalState reports whether a benchmark state is terminal
// (completed, failed, or cancelled) and should not be overwritten.
func IsBenchmarkTerminalState(s State) bool {
	return s == StateCompleted || s == StateFailed || s == StateCancelled
}

type JobPhase string

const (
	JobPhaseInitializing        JobPhase = "initializing"
	JobPhaseLoadingData         JobPhase = "loading_data"
	JobPhaseRunningEvaluation   JobPhase = "running_evaluation"
	JobPhasePostProcessing      JobPhase = "post_processing"
	JobPhasePersistingArtifacts JobPhase = "persisting_artifacts"
	JobPhaseCompleted           JobPhase = "completed"
)

type OverallState string

const (
	OverallStatePending         OverallState = OverallState(StatePending)
	OverallStateRunning         OverallState = OverallState(StateRunning)
	OverallStateCompleted       OverallState = OverallState(StateCompleted)
	OverallStateFailed          OverallState = OverallState(StateFailed)
	OverallStateCancelled       OverallState = OverallState(StateCancelled)
	OverallStatePartiallyFailed OverallState = "partially_failed"
)

func (o OverallState) String() string {
	return string(o)
}

func (o OverallState) IsTerminalState() bool {
	return o == OverallStateCompleted || o == OverallStateFailed || o == OverallStateCancelled || o == OverallStatePartiallyFailed
}

func GetOverallState(s string) (OverallState, error) {
	switch s {
	case string(OverallStatePending):
		return OverallStatePending, nil
	case string(OverallStateRunning):
		return OverallStateRunning, nil
	case string(OverallStateCompleted):
		return OverallStateCompleted, nil
	case string(OverallStateFailed):
		return OverallStateFailed, nil
	case string(OverallStateCancelled):
		return OverallStateCancelled, nil
	case string(OverallStatePartiallyFailed):
		return OverallStatePartiallyFailed, nil
	default:
		return OverallState(s), fmt.Errorf("invalid overall state: %s", s)
	}
}

// ModelRef represents model specification for evaluation requests
type ModelRef struct {
	URL        string         `json:"url" validate:"omitempty,url"` // required if not all benchmarks have pre_recorded_data
	Name       string         `json:"name" validate:"required"`
	Auth       *ModelAuth     `json:"auth,omitempty"`
	Parameters map[string]any `json:"parameters,omitempty"`
	CardURL    string         `json:"card_url,omitempty"`
}

type ModelAuth struct {
	SecretRef string `json:"secret_ref" validate:"required"`
}

// MessageOrigin represents the origin of a status or error message.
type MessageOrigin string

const (
	MessageOriginServer  MessageOrigin = "server"
	MessageOriginRuntime MessageOrigin = "runtime"
	MessageOriginAdapter MessageOrigin = "adapter"
	MessageOriginSDK     MessageOrigin = "sdk"
)

// MessageInfo represents a message from a downstream service
type MessageInfo struct {
	Message       string        `json:"message" validate:"required"`
	MessageCode   string        `json:"message_code" validate:"required"`
	MessageOrigin MessageOrigin `json:"message_origin,omitempty"`
}

// WithMessageOrigin sets origin on message and returns it (nil-safe).
func WithMessageOrigin(m *MessageInfo, origin MessageOrigin) *MessageInfo {
	if m != nil {
		m.MessageOrigin = origin
	}
	return m
}

// DefaultMessageOrigin sets origin on message when unset (nil-safe).
func DefaultMessageOrigin(m *MessageInfo, origin MessageOrigin) *MessageInfo {
	if m != nil && m.MessageOrigin == "" {
		m.MessageOrigin = origin
	}
	return m
}

// StampRuntimeMessageOrigins defaults missing origins on benchmark error and
// warning messages to runtime, preserving any origin already set on the event.
func (e *BenchmarkStatusEvent) StampRuntimeMessageOrigins() {
	if e == nil {
		return
	}
	DefaultMessageOrigin(e.ErrorMessage, MessageOriginRuntime)
	DefaultMessageOrigin(e.WarningMessage, MessageOriginRuntime)
}

type PrimaryScore struct {
	Metric        string `mapstructure:"metric" json:"metric" validate:"required"`
	LowerIsBetter bool   `mapstructure:"lower_is_better" json:"lower_is_better,omitempty" validate:"omitempty,boolean"`
}

type PassCriteria struct {
	// The *float32 is a hack to avoid validation failure when threshold=0
	Threshold *float32 `mapstructure:"threshold" json:"threshold" validate:"required"`
}

// S3TestDataRef represents S3 source for test data.
type S3TestDataRef struct {
	Bucket    string `json:"bucket" validate:"required"`
	Key       string `json:"key" validate:"required"`
	SecretRef string `json:"secret_ref" validate:"required,rfc1123_dns_subdomain"`
}

// PVCTestDataRef represents a PersistentVolumeClaim source for test data.
// The PVC must exist in the same namespace as the evaluation job and is mounted
// read-only at /test_data in the adapter container. No init container is used.
type PVCTestDataRef struct {
	ClaimName string `json:"claim_name" mapstructure:"claim_name" validate:"required,rfc1123_dns_label"`
	SubPath   string `json:"sub_path,omitempty" mapstructure:"sub_path,omitempty" validate:"omitempty,pvc_sub_path"`
}

// GitTestDataRef represents a git repository source for test data.
// The repository is cloned and checked out at Ref into /test_data before the adapter runs.
// Only HTTP(S) URLs are supported; SSH URLs (git@host:...) are rejected by validation.
// When SecretRef is set the URL must use https so credentials are not sent in the clear.
// Private, loopback, link-local, and cluster-local hosts are rejected (SSRF protection).
type GitTestDataRef struct {
	URL       string `json:"url" mapstructure:"url" validate:"required,http_url,git_clone_url"`
	Ref       string `json:"ref" mapstructure:"ref" validate:"required"`
	SubPath   string `json:"sub_path,omitempty" mapstructure:"sub_path,omitempty"`
	SecretRef string `json:"secret_ref,omitempty" mapstructure:"secret_ref,omitempty" validate:"omitempty,rfc1123_dns_label"`
}

// HFTestDataRef represents a Hugging Face Hub repository source for test data.
// The repository (or sub_path within it) is downloaded into /test_data before the adapter runs.
// SecretRef is optional for public repositories; gated resources require a Kubernetes Secret.
type HFTestDataRef struct {
	RepoID    string `json:"repo_id" mapstructure:"repo_id" validate:"notblank"`
	Revision  string `json:"revision,omitempty" mapstructure:"revision,omitempty"`
	SubPath   string `json:"sub_path,omitempty" mapstructure:"sub_path,omitempty"`
	SecretRef string `json:"secret_ref,omitempty" mapstructure:"secret_ref,omitempty" validate:"omitempty,rfc1123_dns_label"`
}

// TestDataRef represents external test data sources.
// Exactly one of s3, pvc, git, or hf must be set.
type TestDataRef struct {
	S3  *S3TestDataRef  `mapstructure:"s3" json:"s3,omitempty" validate:"required_without_all=PVC Git HF,excluded_with=PVC Git HF"`
	PVC *PVCTestDataRef `mapstructure:"pvc" json:"pvc,omitempty" validate:"required_without_all=S3 Git HF,excluded_with=S3 Git HF"`
	Git *GitTestDataRef `mapstructure:"git" json:"git,omitempty" validate:"required_without_all=S3 PVC HF,excluded_with=S3 PVC HF"`
	HF  *HFTestDataRef  `mapstructure:"hf" json:"hf,omitempty" validate:"required_without_all=S3 PVC Git,excluded_with=S3 PVC Git"`
	// Type is the type of test data source.
	// - data_set: a data set from a data set provider or user-provided data set
	// - pre_recorded_data: pre-recorded data from a model
	// If Type is not set, it defaults to data_set.
	Type string `mapstructure:"type" json:"type,omitempty" validate:"omitempty,oneof=data_set pre_recorded_data"`
	// ResolvedSHA is the resolved content identity for the test data source (e.g. git commit
	// SHA). Populated by eval-hub after the init container resolves the ref; not accepted on input.
	ResolvedSHA string `json:"resolved_sha,omitempty" mapstructure:"resolved_sha,omitempty"`
}

// HardwareResourceQuantity holds optional Kubernetes CPU or memory request/limit quantities.
type HardwareResourceQuantity struct {
	Request string `mapstructure:"request" json:"request,omitempty"`
	Limit   string `mapstructure:"limit" json:"limit,omitempty"`
}

// HardwareGPUConfig holds optional GPU resource overrides for a benchmark.
// Name is the Kubernetes extended resource (e.g. "nvidia.com/gpu").
// Count is the number of GPUs requested on the Job (requests == limits).
// Mutually exclusive with DRA: a request must not set both.
type HardwareGPUConfig struct {
	Name  string `mapstructure:"name" json:"name,omitempty"`
	Count int    `mapstructure:"count" json:"count,omitempty"`
}

// HardwareDRAConfig holds an optional Dynamic Resource Allocation (DRA) override
// for a benchmark's hardware_config. Devices are requested by referencing a
// ResourceClaimTemplate that already exists in the job's namespace; the template
// (not this config) defines the device class, attribute selectors, and topology
// constraints. Mutually exclusive with GPU. Template references (rather than
// pre-created ResourceClaims) keep evaluation Jobs admissible to Kueue, which
// only accepts workload objects that create their own claims.
type HardwareDRAConfig struct {
	// ResourceClaimTemplate is the name of a ResourceClaimTemplate in the job's
	// namespace. Must conform to RFC 1123 DNS label naming.
	ResourceClaimTemplate string `mapstructure:"resource_claim_template" json:"resource_claim_template" validate:"required,rfc1123_dns_label"`
	// ClaimName is the pod-local claim name the adapter container references via
	// resources.claims. Defaults to "gpu" when omitted.
	ClaimName string `mapstructure:"claim_name" json:"claim_name,omitempty" validate:"omitempty,rfc1123_dns_label"`
}

// BenchmarkHardwareConfig is an optional per-benchmark hardware override for Kubernetes runtimes.
//
// Two mutually exclusive modes:
//   - Profile mode: set HardwareProfileName to fetch an OpenDataHub HardwareProfile CR.
//     Queue, CPU, Memory, GPU, and DRA must not be set.
//   - Direct mode: omit HardwareProfileName and set Queue, CPU, Memory, GPU, and/or DRA
//     directly. Values missing from direct fields fall back to the provider runtime.k8s
//     configuration. GPU (legacy extended resource) and DRA (ResourceClaimTemplate
//     reference) are mutually exclusive with each other; an explicit request-level
//     choice of either overrides the provider default for the other mechanism.
type BenchmarkHardwareConfig struct {
	HardwareProfileName string                    `mapstructure:"hardware_profile_name" json:"hardware_profile_name,omitempty" validate:"omitempty,rfc1123_dns_label"`
	Queue               *QueueConfig              `mapstructure:"queue" json:"queue,omitempty"`
	CPU                 *HardwareResourceQuantity `mapstructure:"cpu" json:"cpu,omitempty"`
	Memory              *HardwareResourceQuantity `mapstructure:"memory" json:"memory,omitempty"`
	GPU                 *HardwareGPUConfig        `mapstructure:"gpu" json:"gpu,omitempty"`
	// DRA requests accelerators via a namespace-local ResourceClaimTemplate reference
	// instead of the legacy GPU extended resource. Mutually exclusive with GPU.
	DRA *HardwareDRAConfig `mapstructure:"dra" json:"dra,omitempty"`
}

// HasDirectFields reports whether any inline (non-profile) hardware fields are set.
func (h *BenchmarkHardwareConfig) HasDirectFields() bool {
	if h == nil {
		return false
	}
	return h.Queue != nil || h.CPU != nil || h.Memory != nil || h.GPU != nil || h.DRA != nil
}

// EvaluationBenchmarkConfig represents a benchmark reference in an evaluation job request or persisted job config.
type EvaluationBenchmarkConfig struct {
	Ref            `mapstructure:",squash"`
	ProviderID     string                   `mapstructure:"provider_id" json:"provider_id" validate:"required"`
	Weight         float32                  `mapstructure:"weight" json:"weight,omitempty" validate:"omitempty,min=0"`
	PrimaryScore   *PrimaryScore            `mapstructure:"primary_score" json:"primary_score,omitempty"`
	PassCriteria   *PassCriteria            `mapstructure:"pass_criteria" json:"pass_criteria,omitempty"`
	HardwareConfig *BenchmarkHardwareConfig `mapstructure:"hardware_config" json:"hardware_config,omitempty"`
	Parameters     map[string]any           `mapstructure:"parameters" json:"parameters,omitempty"`
	TestDataRef    *TestDataRef             `mapstructure:"test_data_ref" json:"test_data_ref,omitempty"`
}

// ExperimentTag represents a tag on an experiment
type ExperimentTag struct {
	Key   string `json:"key" validate:"required,max=250"`    // Keys can be up to 250 bytes in size (not characters) in mlflow experiments
	Value string `json:"value" validate:"required,max=5000"` // Values can be up to 5000 bytes in size (not characters) in mlflow experiments
}

// ExperimentConfig represents configuration for MLFlow experiment tracking
type ExperimentConfig struct {
	Name             string          `json:"name,omitempty" validate:"notblank"`
	Tags             []ExperimentTag `json:"tags,omitempty" validate:"omitempty,max=20,dive"`
	ArtifactLocation string          `json:"artifact_location,omitempty"`
}

// for marshalling and unmarshalling
type DateTime string

func DateTimeToString(date time.Time) DateTime {
	// RFC3339Nano prints the fraction only when it is non-zero and trims
	// trailing zeros, so whole seconds serialize exactly as the API datetime
	// format requires. DateTimeFromString parses the same inputs back without
	// losing precision (time.Parse carries an optional fraction after the
	// seconds field).
	return DateTime(date.Format("2006-01-02T15:04:05.999999999Z07:00"))
}

func DateTimeFromString(date DateTime) (time.Time, error) {
	return time.Parse("2006-01-02T15:04:05Z07:00", string(date))
}

// BenchmarkStatus represents status of individual benchmark in evaluation
type BenchmarkStatus struct {
	ProviderID     string       `json:"provider_id"`
	ID             string       `json:"id"`
	BenchmarkIndex int          `json:"benchmark_index"`
	Status         State        `json:"status,omitempty"`
	Phase          JobPhase     `json:"phase,omitempty"`
	ErrorMessage   *MessageInfo `json:"error_message,omitempty"`
	WarningMessage *MessageInfo `json:"warning_message,omitempty"`
	StartedAt      DateTime     `json:"started_at,omitempty" validate:"omitempty,datetime=2006-01-02T15:04:05Z07:00"`
	CompletedAt    DateTime     `json:"completed_at,omitempty" validate:"omitempty,datetime=2006-01-02T15:04:05Z07:00"`
}

// JobMeta carries job-level metadata on status events that is not part of benchmark state.
// The sidecar injects ResolvedSHA for git-source jobs; adapters must not set it.
type JobMeta struct {
	// ResolvedSHA is the resolved content identity for the job's test data (e.g. git commit SHA).
	// Retried on each status event until loaded from .git-metadata, then injected on every
	// subsequent event. The server skips the update if already persisted on the job.
	ResolvedSHA string `json:"resolved_sha,omitempty"`
}

// BenchmarkStatusPrecondition restricts which persisted benchmark state can accept an event.
type BenchmarkStatusPrecondition string

const BenchmarkStatusPreconditionNonterminal BenchmarkStatusPrecondition = "nonterminal"

// BenchmarkStatusEventOutcome reports the result of an event with a precondition.
type BenchmarkStatusEventOutcome string

const (
	BenchmarkStatusEventApplied         BenchmarkStatusEventOutcome = "applied"
	BenchmarkStatusEventAlreadyTerminal BenchmarkStatusEventOutcome = "already_terminal"
)

type BenchmarkStatusEventResponse struct {
	Outcome BenchmarkStatusEventOutcome `json:"outcome"`
}

// BenchmarkStatusEvent is used when the job runtime needs to update the status of a benchmark
type BenchmarkStatusEvent struct {
	ProviderID     string         `json:"provider_id" validate:"required"`
	ID             string         `json:"id" validate:"required"`
	BenchmarkIndex int            `json:"benchmark_index"`
	Status         State          `json:"status" validate:"required,oneof=pending running completed failed"`
	Phase          JobPhase       `json:"phase,omitempty" validate:"omitempty,oneof=initializing loading_data running_evaluation post_processing persisting_artifacts completed"`
	Metrics        map[string]any `json:"metrics,omitempty"`
	MetricsSchema  []MetricSchema `json:"metrics_schema,omitempty" validate:"omitempty,dive"`
	// PrimaryScore is the adapter-reported primary metric for this completed run.
	// Used when the job/catalog primary_score.metric is absent from Metrics
	// (e.g. inspect/custom task-dependent scorers). Exact key match only.
	PrimaryScore   *PrimaryScore               `json:"primary_score,omitempty"`
	AdditionalInfo map[string]any              `json:"additional_info,omitempty"`
	Artifacts      map[string]any              `json:"artifacts,omitempty"`
	ErrorMessage   *MessageInfo                `json:"error_message,omitempty"`
	WarningMessage *MessageInfo                `json:"warning_message,omitempty"`
	StartedAt      DateTime                    `json:"started_at,omitempty" validate:"omitempty,datetime=2006-01-02T15:04:05Z07:00"`
	CompletedAt    DateTime                    `json:"completed_at,omitempty" validate:"omitempty,datetime=2006-01-02T15:04:05Z07:00"`
	MLFlowRunID    string                      `json:"mlflow_run_id,omitempty"`
	LogsPath       string                      `json:"logs_path,omitempty"`
	JobMeta        *JobMeta                    `json:"job_meta,omitempty"`
	Precondition   BenchmarkStatusPrecondition `json:"precondition,omitempty" validate:"omitempty,oneof=nonterminal"`
	// CollectionGenerationProgress carries bounded runner progress for the internal generation workload.
	// Storage replaces timestamps with service time and accepts only increasing sequence numbers.
	CollectionGenerationProgress *CollectionGenerationProgressEvent `json:"collection_generation_progress,omitempty"`
}

type EvaluationJobState struct {
	State   OverallState `json:"state" validate:"required,oneof=pending running completed failed cancelled partially_failed"`
	Message *MessageInfo `json:"message" validate:"required"`
}

// StatusEvent is the body of POST /api/v1/evaluations/jobs/{id}/events.
// BenchmarkStatusEvent must be set. For git-source jobs the sidecar injects
// JobMeta.ResolvedSHA; adapters must not set it.
type StatusEvent struct {
	BenchmarkStatusEvent *BenchmarkStatusEvent `json:"benchmark_status_event" validate:"required"`
}

type BenchmarkResult struct {
	ID             string         `json:"id"`
	ProviderID     string         `json:"provider_id"`
	Contacts       []string       `json:"contacts,omitempty"`
	BenchmarkIndex int            `json:"benchmark_index"`
	Metrics        map[string]any `json:"metrics,omitempty"`
	MetricsSchema  []MetricSchema `json:"metrics_schema,omitempty"`
	AdditionalInfo map[string]any `json:"additional_info,omitempty"`
	Artifacts      map[string]any `json:"artifacts,omitempty"`
	MLFlowRunID    string         `json:"mlflow_run_id,omitempty"`
	LogsPath       string         `json:"logs_path,omitempty"`
	Test           *BenchmarkTest `json:"test,omitempty"`
}

// EvaluationJobResults represents results section for EvaluationJobResource
type EvaluationJobResults struct {
	OCI                 *EvaluationOCIResults `json:"oci,omitempty"`
	Test                *EvaluationTest       `json:"test,omitempty"`
	Benchmarks          []BenchmarkResult     `json:"benchmarks,omitempty" validate:"omitempty,dive"`
	MLFlowExperimentURL string                `json:"mlflow_experiment_url,omitempty"`
}

// OCICoordinates represents OCI artifact coordinates for persistence
type OCICoordinates struct {
	// OCIHost accepts an explicit http:// origin for plain HTTP; otherwise HTTPS is used.
	OCIHost       string            `json:"oci_host" validate:"required"`
	OCIRepository string            `json:"oci_repository" validate:"required"`
	OCITag        string            `json:"oci_tag,omitempty"`
	Annotations   map[string]string `json:"annotations,omitempty"`
}

// OCIConnectionConfig represents K8s connection configuration for OCI operations.
// Connection must reference a Kubernetes Secret containing a ".dockerconfigjson" entry,
// which provides standard Docker registry credentials for authenticating to the OCI registry.
type OCIConnectionConfig struct {
	// Connection is the name of a Kubernetes Secret (type kubernetes.io/dockerconfigjson)
	// with a ".dockerconfigjson" entry used for OCI registry authentication.
	Connection string `json:"connection" validate:"required"`
}

// EvaluationExportsOCI represents OCI export configuration. Coordinates.OCITag is
// the optional evaluation-bundle tag prefix; the final tag is <prefix>-<job-id>,
// or evaluation-bundle-<job-id> when empty. Nonempty prefixes must match
// ^[a-zA-Z0-9_][a-zA-Z0-9._-]*$. Long prefixes are truncated when publishing
// to fit the 128-character final tag limit while preserving the full job ID.
type EvaluationExportsOCI struct {
	Coordinates OCICoordinates       `json:"coordinates" validate:"required"`
	K8s         *OCIConnectionConfig `json:"k8s,omitempty"`
	Signing     *OCISigningConfig    `json:"signing,omitempty"`
}

// EvaluationExports represents optional exports configuration for an evaluation job
type EvaluationExports struct {
	OCI *EvaluationExportsOCI `json:"oci,omitempty"`
}

type CollectionRef struct {
	ID string `mapstructure:"id" json:"id" validate:"required"`
	// Benchmarks override collection entries by provider_id and id. For a repeated
	// pair, one override applies to every occurrence. New requests with multiple
	// overrides must match the number of occurrences and use collection occurrence order.
	// Other pairs may be omitted or reordered independently.
	Benchmarks []EvaluationBenchmarkConfig `json:"benchmarks,omitempty" validate:"omitempty,dive"`

	// CollectionUpdatedAt captures the collection's updated_at timestamp at job-creation time.
	// Set by the server; never accepted from the client.
	// Compare against the current collection's updated_at to detect post-creation changes.
	// Nil for jobs created before this field was introduced.
	CollectionUpdatedAt *time.Time `json:"collection_updated_at,omitempty"`
}

// QueueConfig represents an optional scheduling queue under hardware_config
// (or the deprecated evaluation.queue field).
// When Kind is empty, the evaluation job API handler normalizes it to "kueue" before persist/runtime.
// Precedence at job scheduling time (highest first):
//  1. Queue-backed HardwareProfile referenced by benchmark.hardware_config.hardware_profile_name
//  2. benchmark.hardware_config.queue (direct mode)
//  3. evaluation.hardware_config (fallback when a benchmark has no hardware_config)
//  4. evaluation.queue (deprecated)
type QueueConfig struct {
	Kind string `json:"kind,omitempty" validate:"omitempty,oneof=kueue"`
	Name string `json:"name" validate:"required,rfc1123_dns_label"`
}

// EvaluationJobConfig represents evaluation job request schema
type EvaluationJobConfig struct {
	Name           string                      `json:"name" validate:"required"`
	Description    *string                     `json:"description,omitempty"`
	Tags           []string                    `json:"tags,omitempty" validate:"omitempty,dive,tagname"`
	Model          *ModelRef                   `json:"model" validate:"required"`
	PassCriteria   *PassCriteria               `json:"pass_criteria,omitempty"`
	Benchmarks     []EvaluationBenchmarkConfig `json:"benchmarks,omitempty" validate:"omitempty,required_without=Collection,dive"`
	Collection     *CollectionRef              `json:"collection,omitempty" validate:"omitempty,required_without=Benchmarks"`
	Experiment     *ExperimentConfig           `json:"experiment,omitempty"`
	Custom         *map[string]any             `json:"custom,omitempty"`
	Exports        *EvaluationExports          `json:"exports,omitempty"`
	HardwareConfig *BenchmarkHardwareConfig    `json:"hardware_config,omitempty"`
	// Queue is deprecated. Prefer benchmark.hardware_config or evaluation.hardware_config.
	// Used only when neither hardware_config is set. Will be removed in a future release.
	Queue *QueueConfig `json:"queue,omitempty"`
}

// EffectiveHardwareConfig returns the per-benchmark hardware_config when set,
// otherwise the evaluation-level hardware_config fallback.
func EffectiveHardwareConfig(benchmark *EvaluationBenchmarkConfig, evaluation *EvaluationJobConfig) *BenchmarkHardwareConfig {
	if benchmark != nil && benchmark.HardwareConfig != nil {
		return benchmark.HardwareConfig
	}
	if evaluation != nil {
		return evaluation.HardwareConfig
	}
	return nil
}

type EvaluationResource struct {
	Resource
	MLFlowExperimentID string `json:"mlflow_experiment_id,omitempty"`
}

type EvaluationJobStatus struct {
	EvaluationJobState
	Benchmarks                   []BenchmarkStatus             `json:"benchmarks,omitempty"`
	CollectionGenerationProgress *CollectionGenerationProgress `json:"collection_generation_progress,omitempty"`
}

// EvaluationJobResource represents evaluation job resource response
type EvaluationJobResource struct {
	Resource EvaluationResource    `json:"resource"`
	Status   *EvaluationJobStatus  `json:"status,omitempty"`
	Results  *EvaluationJobResults `json:"results,omitempty"`
	EvaluationJobConfig
}

// EvaluationJobResourceList represents list of evaluation job resources with pagination
type EvaluationJobResourceList struct {
	Page
	Items  []EvaluationJobResource `json:"items"`
	Errors []string                `json:"errors,omitempty"`
}

type EvaluationTest struct {
	Score     float32 `json:"score"`
	Threshold float32 `json:"threshold"`
	Pass      bool    `json:"pass"`
}

type BenchmarkTest struct {
	PrimaryScore       float32 `json:"primary_score"`
	PrimaryScoreMetric string  `json:"primary_score_metric"`
	// LowerIsBetter is the direction of the selected primary (job, event, or
	// catalog). Serialized so it survives the storage round-trip before
	// computeJobTestResult aggregates multi-benchmark jobs; omitted when unset
	// (legacy results fall back to job/catalog PrimaryScore).
	LowerIsBetter *bool   `json:"lower_is_better,omitempty"`
	Threshold     float32 `json:"threshold"`
	Pass          bool    `json:"pass"`
}
