# EvalHub review references

Start with the [request flow](./ARCHITECTURE.md). Follow the row for the changed
interface. Links to `main` show development sources. For release reviews, use
the version deployed with the target release.

| Change in EvalHub | Where to check the impact |
| --- | --- |
| [REST types](./pkg/api/) or [OpenAPI schemas](./docs/src/components/schemas/) | Compare field names, optional values and formats with the [Python SDK models](https://github.com/eval-hub/eval-hub-sdk/blob/main/src/evalhub/models/api.py) and [model tests](https://github.com/eval-hub/eval-hub-sdk/blob/main/tests/unit/test_models_api.py). |
| [JobSpec construction](./internal/eval_hub/runtimes/shared/jobspec.go) or sidecar events | Compare the [SDK job model](https://github.com/eval-hub/eval-hub-sdk/blob/main/src/evalhub/adapter/models/job.py), [callbacks](https://github.com/eval-hub/eval-hub-sdk/blob/main/src/evalhub/adapter/callbacks.py) and the affected [contrib adapter](https://github.com/eval-hub/eval-hub-contrib/tree/main/adapters). |
| [Providers](./config/providers/) or [collections](./config/collections/) | Check the [operator ConfigMaps](https://github.com/trustyai-explainability/trustyai-service-operator/tree/main/config/configmaps/evalhub), [sync check](./scripts/check_configmap_sync.py) and [documentation catalog scripts](https://github.com/eval-hub/eval-hub.github.io/tree/main/scripts). |
| Kubernetes Jobs, RBAC or tenant isolation | Trace deployment settings through the [TrustyAI operator](https://github.com/trustyai-explainability/trustyai-service-operator) and [EvalHub cluster tests](https://github.com/trustyai-explainability/k8s-tests/tree/main/tests/evalhub). |
| [MCP tools](./MCP.md), job status or logs | Check [skill scripts](https://github.com/eval-hub/eval-hub-skills/tree/main/evalhub/scripts) and [user guides](https://github.com/eval-hub/eval-hub.github.io/tree/main/src/content/docs/guides) for the commands and fields users rely on. |

## Platform architecture

| Target | Component architecture | Integration context |
| --- | --- | --- |
| RHOAI Next | [Architecture](https://github.com/opendatahub-io/architecture-context/blob/main/architecture/rhoai.next/eval-hub/.analyzer/analyzer_architecture.md) | [Synthesis](https://github.com/opendatahub-io/architecture-context/blob/main/architecture/rhoai.next/eval-hub/.analyzer/analyzer_synthesis_context.md) |
| RHOAI 3.7 | [Architecture](https://github.com/opendatahub-io/architecture-context/blob/main/architecture/rhoai-3.7/eval-hub/.analyzer/analyzer_architecture.md) | [Synthesis](https://github.com/opendatahub-io/architecture-context/blob/main/architecture/rhoai-3.7/eval-hub/.analyzer/analyzer_synthesis_context.md) |

Check the status of [platform architecture decisions](https://github.com/opendatahub-io/architecture-decision-records)
before treating a proposal as a requirement. For sandbox changes, compare
the deployed [OpenShell gateway](https://github.com/ai-openshell/openshell)
with the matching [Go SDK](https://github.com/ai-openshell/sdk-go) release.
