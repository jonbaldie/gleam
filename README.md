# Gleam development image measurements

The two images in [the final comparison](confirm.tsv) came from separate Git archives of 911772d and 1ab1885. Each build received just one repository and internet access. Docker used Linux arm64 with 8 virtual CPUs and 3.89 GiB of RAM. Host load varied during the search, so compare results within each batch.

[The harness](bench.py) starts each container by image ID, waits for its removal and checks the exit status, package names, linter output, external consumer result and absence of cached test results. Each row is one new container with no mounts. Runs alternate in the order shown. Times exclude image builds. Sizes use Docker's local uncompressed image size in bytes.

To repeat the timing from a checkout with both commits, save the harness in the repository's parent directory and run these commands from the repository root. Change the path to the harness if needed.

```sh
for variant in clean-base final; do
    case "$variant" in
        clean-base) rev=911772d ;;
        final) rev=1ab1885 ;;
    esac
    git archive "$rev" | docker build --no-cache -f dev.Dockerfile -t "gh1219:$variant" -
done
python3 ../bench.py 5 confirm gh1219:clean-base gh1219:final
```

The [build sample](build-checks.log) used pre-pulled base images and disabled the layer cache once per version. Downloads and CPU load affect build times. After a source edit Docker reused the dependency layer and the new test ran.

[Verification output](verification.log) includes two intentional failures. The runner must return an error when either the Go suite or the external consumer fails. The final block is a separate race-detector run.

## Experiments

The [decision log](decision.tsv) records the changes. The [first batch](runs.tsv) compares the original, precompiled dependencies, cached downloads and two base images. Slim builds on warm. Alpine builds on reuse. In [the second batch](refine.tsv), trim, overlap and local each change Alpine independently. In [the third batch](stacked.tsv), combined adds the version list to overlap, and all adds trimpath. The final candidate uses combined and updates the README.

The [initial trace](profile.log) compares two runs in the same container. The [consumer trace](proxy.log) lists requests to the public proxy before and after adding the version list.

## Independent review

A separate Codex reviewer returned PASS+NOTES for 1ab18852 against 911772d. The reviewer compared the files in both images with their commits, checked the 60 exploratory runs and ran both images. The new image passed without a network, including seven Redis integrations and no skipped tests. The reviewer flagged the higher cost of a single uncached build.
