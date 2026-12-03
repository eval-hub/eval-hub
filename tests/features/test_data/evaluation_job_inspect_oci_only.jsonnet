local test = import 'test.libsonnet';

{
  model: test.model(),
  name: 'test-evaluation-job-for-inspect-report-oci-only',
  tags: ['benchmark-providers', 'inspect', 'oci-only'],
  benchmarks: [
    test.benchmark('inspect/arc', 'inspect', {
      task: 'inspect_evals/arc_easy',
      num_examples: 1,
      epochs: 1,
      max_tasks: 1,
    }),
  ],
  exports: {
    oci: {
      coordinates: {
        oci_host: test.env('OCI_REGISTRY'),
        oci_repository: test.env('OCI_REPOSITORY'),
        oci_tag: test.env('OCI_TAG_INSPECT_OCI_ONLY', 'inspect-oci-only-fvt'),
      },
      k8s: {
        connection: test.env('OCI_SECRET_NAME'),
      },
    },
  },
}
