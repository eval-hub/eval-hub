local test = import 'test.libsonnet';
local baseModel = test.model();
local modelUrlOverride = test.env('GUIDELLM_MODEL_URL', '');
local guidellmModelUrl = if modelUrlOverride != '' then modelUrlOverride else baseModel.url;
local authSecretRef = test.env('GUIDELLM_MODEL_AUTH_SECRET_REF', '');
// Reuse the default model credential only with its endpoint; custom URLs need their own auth ref.
local guidellmAuth =
  if authSecretRef != '' then {
    auth: {
      secret_ref: authSecretRef,
    },
  } else if modelUrlOverride == '' && std.objectHas(baseModel, 'auth') then {
    auth: baseModel.auth,
  } else {};
local guidellmModel = {
  url: guidellmModelUrl,
  name: baseModel.name,
} + guidellmAuth;

test.mergeOptional(
  {
    model: guidellmModel,
    name: 'test-evaluation-job-for-guidellm-larger-output',
    tags: ['benchmark-providers', 'guidellm', 'larger-output'],
    benchmarks: [
      test.benchmark('throughput', 'guidellm', {
        num_examples: 50,
        max_requests: 50,
        max_seconds: 60,
        rate: 5,
      }),
    ],
  },
  test.experiment('my-test-experiment-guidellm-larger-output'),
)
