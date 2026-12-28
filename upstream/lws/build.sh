#!/usr/bin/env bash
# shellcheck disable=SC1091
# Builds the LeaderWorkerSet operand (manager binary) from the kubernetes-sigs/lws submodule.
# Output: upstream/lws/src/bin/manager

set -eou pipefail

cd "$(dirname "$0")"
. utils.sh

apply_patches

# Mirror upstream's version ldflags without running `make build`, which would also
# regenerate manifests and download controller-gen.
VERSION_PKG=sigs.k8s.io/lws/pkg/version
GIT_TAG="$(git -C src describe --tags --dirty --always 2>/dev/null || echo unknown)"
GIT_COMMIT="$(git -C src rev-parse HEAD 2>/dev/null || echo unknown)"
BUILD_DATE="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
LD_FLAGS="-X '${VERSION_PKG}.GitVersion=${GIT_TAG}' -X '${VERSION_PKG}.GitCommit=${GIT_COMMIT}' -X '${VERSION_PKG}.BuildDate=${BUILD_DATE}'"

# FIPS settings match the openshift/kubernetes-sigs-lws Dockerfile.ocp after
# PR #298 ("Add native Go FIPS module"). The strictfipsruntime GOEXPERIMENT and the
# no_openssl build tag only exist in the Red Hat Go toolchain used by the builder
# images; set GOEXPERIMENT= to build locally with upstream Go.
export CGO_ENABLED="${CGO_ENABLED:-0}"
export GOEXPERIMENT="${GOEXPERIMENT-strictfipsruntime}"
export GOFIPS140="${GOFIPS140-v1.26.0}"
export GOOS="${TARGETOS:-linux}"
if [ -n "${TARGETARCH:-}" ]; then
  export GOARCH="${TARGETARCH}"
fi

cd src
go build -tags=strictfipsruntime,no_openssl -ldflags="${LD_FLAGS}" -o bin/manager cmd/main.go
