local test = import 'test.libsonnet';
local collectionId = test.value('collection_id');
local baseModel = test.model();
local inspectSecretRef = test.env('INSPECT_MODEL_AUTH_SECRET_REF', '');
local inspectModel = baseModel + {
  url: test.env('INSPECT_MODEL_URL', baseModel.url),
  name: test.env('INSPECT_MODEL_NAME', baseModel.name),
} + if inspectSecretRef != '' then {
  auth: { secret_ref: inspectSecretRef },
} else {};

test.mergeOptional(
  test.mergeOptional(
    {
      model: inspectModel,
      name: 'test-evaluation-job-for-inspect-report',
    } + if collectionId == '' then {
      benchmarks: [
        test.benchmark('inspect/arc', 'inspect', {
          task: 'inspect_evals/arc_easy',
          num_examples: 1,
          epochs: 1,
          max_tasks: 1,
          // Keep the fail-fast check, but allow for slower DNS/egress startup in cluster runs.
          preflight_timeout_s: 30,
        }),
      ],
      tags: ['benchmark-providers', 'inspect'],
    } else {},
    if collectionId != '' then test.collection() else null,
  ),
  test.experiment('my-test-experiment-inspect-report'),
)
