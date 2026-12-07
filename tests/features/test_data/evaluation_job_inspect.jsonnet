local test = import 'test.libsonnet';
local collectionId = test.value('collection_id');
local baseModel = test.model();
local inspectModelUrlOverride = test.env('INSPECT_MODEL_URL', '');
local inspectModelUrl = if inspectModelUrlOverride != '' then inspectModelUrlOverride else baseModel.url;
local inspectSecretRef = test.env('INSPECT_MODEL_AUTH_SECRET_REF', '');
// Reuse the default model credential only when using its endpoint; custom URLs need their own auth ref.
local inspectModelAuth =
  if inspectSecretRef != '' then {
    auth: { secret_ref: inspectSecretRef },
  } else if inspectModelUrlOverride == '' && std.objectHas(baseModel, 'auth') then {
    auth: baseModel.auth,
  } else {};
local inspectModel = {
  url: inspectModelUrl,
  name: test.env('INSPECT_MODEL_NAME', baseModel.name),
} + inspectModelAuth;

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
