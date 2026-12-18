package abstractions

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"time"

	"github.com/eval-hub/eval-hub/internal/eval_hub/workloads"
	"github.com/eval-hub/eval-hub/pkg/api"
)

const (
	ScopeSystem = "system"
	ScopeTenant = "tenant"

	OwnerSystem = "system"
)

type QueryResults[T any] struct {
	Items      []T
	TotalCount int
	Errors     []string
}

type QueryFilter struct {
	Limit  int
	Offset int
	Params map[string]any
	// SortBy is the optional server-supported sort order. It is kept separate
	// from Params because it changes query ordering rather than filtering rows.
	SortBy string
}

// ExtractQueryParams returns the limit, offset, and filtered params
func (filter *QueryFilter) ExtractQueryParams() *QueryFilter {
	params := maps.Clone(filter.Params)
	// delete empty values
	maps.DeleteFunc(params, func(k string, v any) bool {
		return v == ""
	})
	return &QueryFilter{
		Limit:  filter.Limit,
		Offset: filter.Offset,
		Params: params,
		SortBy: filter.SortBy,
	}
}

// HasParams returns true if all the given params are present in the filter and have non-empty values
func (filter *QueryFilter) HasParams(params ...string) bool {
	queryParams := filter.ExtractQueryParams().Params
	for _, param := range params {
		if _, exists := queryParams[param]; !exists {
			return false
		}
	}
	return true
}

func (filter *QueryFilter) String() string {
	return fmt.Sprintf(`{"limit":%d,"offset":%d,"params":%v,"sort_by":%q}`, filter.Limit, filter.Offset, filter.Params, filter.SortBy)
}

// ErrBenchmarkAlreadyTerminal signals that a conditional event did not change storage.
var ErrBenchmarkAlreadyTerminal = errors.New("evaluation or benchmark already terminal")

// Storage provides persistence operations independently of the service HTTP layer.
// Keep ExecutionContext and HTTP request and response wrappers out of this interface.
type Storage interface {
	WithLogger(logger *slog.Logger) Storage
	WithContext(ctx context.Context) Storage
	WithWorkloadType(workloadType workloads.Type) Storage
	WithTenant(tenant api.Tenant) Storage
	WithOwner(owner api.User) Storage

	Ping(timeout time.Duration) error

	// Evaluation job operations
	CreateEvaluationJob(evaluation *api.EvaluationJobResource) error
	// CreateEvaluationJobAndUpdateCollection atomically persists an evaluation job and
	// applies server-managed updates to the collection referenced by the job.
	CreateEvaluationJobAndUpdateCollection(evaluation *api.EvaluationJobResource) error
	GetEvaluationJob(id string) (*api.EvaluationJobResource, error)
	GetEvaluationJobs(filter *QueryFilter) (*QueryResults[api.EvaluationJobResource], error)
	DeleteEvaluationJob(id string) error
	UpdateEvaluationJob(id string, runStatus *api.StatusEvent) error
	// UpdateEvaluationJobWithOutcome applies the status event in a transaction and
	// returns the overall job states before and after the update from that same
	// transaction. It returns the outcome after a successful commit and a zero
	// outcome on error.
	UpdateEvaluationJobWithOutcome(id string, event *api.StatusEvent) (EvaluationJobUpdateOutcome, error)
	// UpdateEvaluationJobStatus sets the overall status of an evaluation job.
	UpdateEvaluationJobStatus(id string, state api.OverallState, message *api.MessageInfo) error
	// UpdateEvaluationJobStatusWithOutcome also returns the overall states before
	// and after the committed update. It returns a zero outcome on error.
	UpdateEvaluationJobStatusWithOutcome(id string, state api.OverallState, message *api.MessageInfo) (EvaluationJobUpdateOutcome, error)
	// UpdateEvaluationJobOCI merges service-owned OCI progress and optional published card/bundle references
	// without replacing benchmark results or the evaluation completion status.
	// Callers must provide a non-nil, validated status and validate any supplied card and bundle.
	// Unlike api.UpdateOCIResults, this operation does not permit card-only updates
	// with a nil status. A nil card preserves the existing reference; a supplied card
	// replaces it (last-write-wins) when the update is accepted.
	UpdateEvaluationJobOCI(id string, status *api.OCIProcessingStatus, card, bundle *api.OCIArtifactReference) error
	// UpdateEvaluationJobResolvedSHA records the resolved test-data identity (e.g. git commit SHA)
	// on the benchmark at benchmarkIndex as TestDataRef.ResolvedSHA. Idempotent: if already set, no-op.
	UpdateEvaluationJobResolvedSHA(id string, benchmarkIndex int, sha string) error

	// Collection operations
	CreateCollection(collection *api.CollectionResource) error
	GetCollection(id string) (*api.CollectionResource, error)
	GetCollections(filter *QueryFilter) (*QueryResults[api.CollectionResource], error)
	UpdateCollection(id string, collection *api.CollectionConfig) (*api.CollectionResource, error)
	PatchCollection(id string, patches *api.Patch) (*api.CollectionResource, error)
	DeleteCollection(id string) error
	// UpdateCollectionStatus overwrites the Status field on an existing collection.
	// Used by the clone handler (to set DerivedFrom) and by job creation (to increment RunCount).
	UpdateCollectionStatus(id string, state *api.CollectionStatus) (*api.CollectionResource, error)

	// Provider operations
	CreateProvider(provider *api.ProviderResource) error
	GetProvider(id string) (*api.ProviderResource, error)
	GetProviders(filter *QueryFilter) (*QueryResults[api.ProviderResource], error)
	UpdateProvider(id string, providerConfig *api.ProviderConfig) (*api.ProviderResource, error)
	PatchProvider(id string, patches *api.Patch) (*api.ProviderResource, error)
	DeleteProvider(id string) error

	// LoadSystemResources reloads system-owned providers and collections into
	// the database. Existing system resources are deleted and replaced.
	// CreatedAt is preserved for existing IDs; UpdatedAt is preserved only when
	// the serialized config is unchanged.
	LoadSystemResources(systemCollections map[string]api.CollectionResource, systemProviders map[string]api.ProviderResource) error

	// Close the storage connection
	Close() error
}

// EvaluationJobUpdateOutcome identifies the job's tenant and overall states for a committed update.
type EvaluationJobUpdateOutcome struct {
	Tenant        api.Tenant
	PreviousState api.OverallState
	NewState      api.OverallState
	// TerminalJob is an optional snapshot from the transaction that made the job
	// terminal, used for best-effort recovery of exports and other terminal work
	// when the post-update read fails. It does not guarantee downstream success.
	// Callers must treat it and its nested data as read-only.
	// It may be nil even when BecameTerminal returns true and does not reflect
	// subsequent database writes, such as resolved SHA persistence.
	TerminalJob *api.EvaluationJobResource
}

// BecameTerminal reports whether the update moved the job from a non-terminal state to a terminal state.
func (o EvaluationJobUpdateOutcome) BecameTerminal() bool {
	return !o.PreviousState.IsTerminalState() && o.NewState.IsTerminalState()
}
