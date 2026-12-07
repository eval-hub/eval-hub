local test = import 'jsonnet/test.libsonnet';
local baseModel = test.model();
local modelUrlOverride = test.env('INSPECT_VISION_MODEL_URL', '');
local modelUrl = if modelUrlOverride != '' then modelUrlOverride else baseModel.url;
local authSecretRef = test.env('INSPECT_VISION_MODEL_AUTH_SECRET_REF', '');
// Reuse the default model credential only when using its endpoint; custom URLs need their own auth ref.
local modelAuth =
  if authSecretRef != '' then {
    auth: { secret_ref: authSecretRef },
  } else if modelUrlOverride == '' && std.objectHas(baseModel, 'auth') then {
    auth: baseModel.auth,
  } else {};
local model = {
  name: test.env('INSPECT_VISION_MODEL_NAME', test.env('MODEL_NAME', 'test')),
  url: modelUrl,
} + modelAuth;

{
  model: model,
  name: 'test-evaluation-job-for-inspect-docvqa-group',
  tags: ['benchmark-providers', 'inspect', 'multimodal', 'docvqa'],
  benchmarks: [
    test.benchmark('inspect/docvqa', 'inspect', { num_examples: 1, max_tasks: 1 }),
  ],
}
