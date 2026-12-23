# GPU Resource Management Testing

This document describes how to test the GPU resource management feature (RHAIRFE-2171).

## Feature Overview

The feature adds support for GPU resource allocation in eval-hub evaluation jobs, with integration for Kueue-based queue management. Key capabilities:

- Automatically sets GPU requests/limits based on provider benchmark configuration
- Supports nodeSelector for specific GPU types
- Integrates with Kueue for GPU quota management
- Handles conflicts between nodeSelector and Kueue ResourceFlavors

## Test Scenarios

### Without Queue (Direct Kubernetes Scheduling)

1. **GPU without nodeSelector**: Job requests GPU without specifying type
2. **GPU with nodeSelector (available)**: Job requests specific GPU type (A100) that exists
3. **GPU with nodeSelector (unavailable)**: Job requests GPU type (H100) that doesn't exist

### With Queue (Kueue-based Scheduling)

1. **GPU with queue, no nodeSelector**: Kueue assigns available GPU from ResourceFlavor
2. **GPU with queue, conflicting nodeSelector**: Provider requests a GPU type that conflicts with the queue's ResourceFlavor; eval-hub omits nodeSelector so Kueue can schedule via ResourceFlavor
3. **GPU with queue, no GPU quota**: Job cannot be scheduled due to missing GPU quota

## Running BDD Tests

The BDD tests assume the required versions of eval-hub and trustyai-operator are already deployed.

### Prerequisites

- OpenShift cluster with access
- Kueue installed (for queue-based scenarios)
- GPU nodes labeled (or test setup will add fake labels)
- `oc` CLI configured and logged in
- Environment variables:
  ```bash
  export X_TENANT=test-tenant  # or your test namespace
  export MODEL_URL=http://your-model-service
  export MODEL_NAME=test-model
  export MODEL_AUTH_SECRET_REF=test-secret
  export GPU_PRODUCT=NVIDIA-A10G  # GPU product label for Kueue ResourceFlavor and nodeSelector checks
  ```

### Run All GPU Tests

```bash
cd "$(git rev-parse --show-toplevel)"   # or: cd <path-to-eval-hub-repo>
GODOG_TAGS="@gpu" go test -v ./tests/features/
```

### Run the local setup regression

This focused test checks that selecting GPU scenarios triggers setup once and
that selecting only non-GPU scenarios leaves GPU setup untouched.

```bash
go test ./tests/features -run '^TestGPUSetupRequiresSelectedGPUScenario$' -count=1
```

### Run Specific Scenarios

```bash
# Scenario 1a: GPU without queue/nodeSelector
GODOG_TAGS="@scenario-1a" go test -v ./tests/features/

# Scenario 2a: GPU with queue
GODOG_TAGS="@scenario-2a" go test -v ./tests/features/

# All Kueue scenarios
GODOG_TAGS="@kueue" go test -v ./tests/features/
```

### Cleanup

The suite cleans up GPU test providers at teardown. It also cleans up Kueue fixtures if GPU setup succeeded. If cleanup is needed, confirm that no active suite is using the shared queues before running:

```bash
oc delete localqueue test-local-queue cpu-local-queue -n ${X_TENANT}
oc delete clusterqueue gpu-cluster-queue cpu-only-cluster-queue
oc delete resourceflavor gpu-detected test-default-flavor
```

## Test Data Files

### Provider Configuration

The suite sets up GPU test providers and Kueue fixtures once, before the first selected `@gpu` scenario. A run that selects no `@gpu` scenarios skips this setup. The setup creates providers via `POST /api/v1/evaluations/providers` using:

- `tests/features/test_data/gpu_provider_test.json` — GPU without `node_selector`
- `tests/features/test_data/gpu_provider_a100.json` — GPU with A100 `node_selector`
- `tests/features/test_data/gpu_provider_unavailable.json` — GPU with H100 `node_selector` (negative tests)
- `tests/features/test_data/gpu_provider_conflicting.json` — GPU with `DOES_NOT_EXIST` `node_selector` (conflicts with Kueue ResourceFlavor in scenario 2b)

Each provider is tagged with `gpu_fvt` for identification. The API returns tenant-scoped provider IDs, stored in suite-local state and referenced from job fixtures via:

- `{{env:GPU_TEST_PROVIDER_ID}}`
- `{{env:GPU_TEST_PROVIDER_A100_ID}}`
- `{{env:GPU_TEST_PROVIDER_UNAVAILABLE_ID}}`
- `{{env:GPU_TEST_PROVIDER_CONFLICTING_ID}}`

These `{{env:...}}` placeholders resolve from suite state (not process environment), so parallel scenarios do not race on `os.Setenv`.

### Test Job Requests

- `gpu_job_no_queue_no_selector.json` - Scenario 1a
- `gpu_job_no_queue_with_selector_a100.json` - Scenario 1b
- `gpu_job_no_queue_with_selector_h100.json` - Scenario 1c
- `gpu_job_with_queue_no_selector.json` - Scenario 2a
- `gpu_job_with_queue_with_selector_conflicting.json` - Scenario 2b (uses conflicting provider)
- `gpu_job_with_queue_no_gpu_in_cq.json` - Scenario 2c

When `GPU_PRODUCT` is set, setup before the first selected `@gpu` scenario creates the Kueue `ResourceFlavor` `gpu-detected` with `nodeLabels.nvidia.com/gpu.product` set to that value. Scenario 2b verifies that flavor and asserts eval-hub strips the provider's conflicting nodeSelector when a queue is used.

## Troubleshooting

### BDD Tests

**Issue**: Tests fail with "Kueue not installed"
- **Solution**: Install Kueue or skip `@kueue` tagged scenarios

**Issue**: Tests fail with "GPU not available"
- **Solution**: The test setup labels nodes with fake GPU types for testing. Real GPU hardware is not required for testing the job spec creation.

**Issue**: Provider not found / GPU test provider ID is not set
- **Solution**: Check the debug log for `Failed to set up GPU test environment` or a GPU provider creation warning. For cluster runs, set `SERVER_URL` and `AUTH_TOKEN` (or ensure `oc create token` works for `evalhub-service` in `X_TENANT`).

## Expected Results

### Successful Test Indicators

1. **Job specs**: GPU requests/limits set to `1` where expected
2. **NodeSelectors**: Set correctly for direct scheduling, omitted for Kueue
3. **Queue labels**: `kueue.x-k8s.io/queue-name` set for queued jobs
4. **Pod scheduling**: Pods scheduled when GPU available, pending when unavailable
5. **Error messages**: Appropriate error messages when GPU unavailable

### Known Limitations

- Tests use fake GPU labels on CPU nodes for validation
- Actual GPU hardware is not required for testing job spec correctness
- Some pods may remain in Pending state for unavailable GPU scenarios (expected behavior)

## Implementation Details

See the feature implementation:
- eval-hub image: `quay.io/rh-ee-nbs/nbs-dev:eval-hub_13may_1`
- trustyai-operator image: `quay.io/rh-ee-nbs/nbs-dev:sagar-trustyai-operator_13may_1`
- Jira ticket: https://redhat.atlassian.net/browse/RHAIRFE-2171
