local test = import 'test.libsonnet';

test.mergeOptional(
  {
    model: test.model(),
    name: 'test-evaluation-job-for-lighteval-samples-enabled',
    tags: ['benchmark-providers', 'lighteval', 'samples-enabled'],
    benchmarks: [
      test.benchmark('hellaswag', 'lighteval', {
        num_examples: 1,
        save_sample_results: true,
      }),
    ],
    exports: {
      oci: {
        coordinates: {
          oci_host: test.env('OCI_REGISTRY'),
          oci_repository: test.env('OCI_REPOSITORY'),
          oci_tag: test.env('OCI_TAG_LIGHTEVAL_SAMPLES', 'lighteval-samples-fvt'),
        },
        k8s: {
          connection: test.env('OCI_SECRET_NAME'),
        },
      },
    },
  },
  test.experiment('my-test-experiment-lighteval-samples-enabled'),
)
