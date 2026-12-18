#!/usr/bin/env bash

# Copyright 2025 The Kubernetes Authors.
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

set -o errexit
set -o nounset
set -o pipefail

SCRIPT_ROOT="$(realpath "$(dirname "$(readlink -f "$0")")"/..)"

# Upstream tests use kubectl instead of oc.
# We need to symlink oc to kubectl
KUBECTL_PATH="$(mktemp -d)"
export PATH=${KUBECTL_PATH}:${PATH}
if ! which kubectl >/dev/null; then
  ln -s "$(which oc)" "${KUBECTL_PATH}/kubectl"
fi

if [ -z "$KUBECONFIG" ]; then
  echo "KUBECONFIG is empty"
  exit 1
fi
if [ -z "$RELATED_IMAGE_OPERAND_IMAGE" ]; then
  echo "RELATED_IMAGE_OPERAND_IMAGE is empty"
  exit 1
fi
if [ -z "$OPERATOR_IMAGE" ]; then
  echo "OPERATOR_IMAGE is empty"
  exit 1
fi

GINKGO_JUNIT_OPTS=""
if [ -n "${ARTIFACT_DIR}" ]; then
  GINKGO_JUNIT_OPTS="--junit-report=${ARTIFACT_DIR}/junit_report.xml"
fi

GO_TOOLCHAIN_DIR=""

function cleanup() {
  if [ -n "$GO_TOOLCHAIN_DIR" ]; then
    rm -rf "${GO_TOOLCHAIN_DIR}"
  fi
  rm -rf "${KUBECTL_PATH}"
}
trap cleanup EXIT SIGINT TERM

function cert_manager_deploy {
      oc apply -f https://github.com/cert-manager/cert-manager/releases/download/v1.17.0/cert-manager.yaml
      oc -n cert-manager wait --for condition=ready pod -l app.kubernetes.io/instance=cert-manager --timeout=2m
}

function deploy_lws_operator {
      echo "Define operator and operand images built in CI"
      sed -i -e "s|\${OPERAND_IMAGE}|$RELATED_IMAGE_OPERAND_IMAGE|g" -e "s|\${OPERATOR_IMAGE}|$OPERATOR_IMAGE|g" deploy/05_deployment.yaml

      echo "Apply the resources under deploy directory"
      # Error is totally expected in here. Because we are applying
      # ordered resources in an unordered way (i.e. CRD should be ready when CR is applied).
      # A few simply retry should work.
      RETRY_COUNT=0
      while true; do
          if oc apply -f deploy/ --server-side; then
              break
          else
              RETRY_COUNT=$((RETRY_COUNT + 1))
              if [[ $RETRY_COUNT -ge 3 ]]; then
                  exit 1
              fi
              sleep 1
          fi
      done
      echo "Wait for the deployments to be available"
      oc wait deployment openshift-lws-operator -n openshift-lws-operator --for=create --timeout=2m
      oc wait deployment openshift-lws-operator -n openshift-lws-operator --for=condition=Available --timeout=5m
      oc wait deployment lws-controller-manager -n openshift-lws-operator --for=create --timeout=2m
      oc wait deployment lws-controller-manager -n openshift-lws-operator --for=condition=Available --timeout=5m
}

function run_e2e_operand_tests() {
  echo "Running e2e tests for operand"
  # Upstream e2e tests come from the kubernetes-sigs/lws submodule, so they always
  # match the operand source the manifests were generated from.
  LWS_SRC="${SCRIPT_ROOT}/upstream/lws/src"
  git -C "${SCRIPT_ROOT}" submodule update --init upstream/lws/src
  GO_TOOLCHAIN_DIR="$(mktemp -d)"
  pushd "${LWS_SRC}"
    GO_VERSION=$(grep "^go " go.mod | awk '{print $2}')
    MAJOR_GO_VERSION=$(echo "${GO_VERSION}" | awk -F'.' '{print $1"."$2}')
    echo "GO_VERSION: $GO_VERSION MAJOR_GO_VERSION: $MAJOR_GO_VERSION"
    if ! go version | grep -q "go${MAJOR_GO_VERSION}"; then
      wget -P "${GO_TOOLCHAIN_DIR}" https://go.dev/dl/go"${GO_VERSION}".linux-amd64.tar.gz
      tar -C "${GO_TOOLCHAIN_DIR}" -xzf "${GO_TOOLCHAIN_DIR}/go${GO_VERSION}.linux-amd64.tar.gz"
      export PATH=${GO_TOOLCHAIN_DIR}/go/bin:$PATH
    fi
  popd

  # OpenShift CI build roots export GOFLAGS=-mod=vendor, which is correct for the
  # operator module. The submodule is a separate Go module without a vendor/
  # directory, so building its tests with -mod=vendor fails with
  # "inconsistent vendoring". Drop -mod=vendor and resolve from the module cache.
  local operand_goflags="${GOFLAGS:-}"
  operand_goflags="${operand_goflags//-mod=vendor/}"
  export GOFLAGS="${operand_goflags} -mod=readonly"

  LWS_NAMESPACE=openshift-lws-operator $GINKGO "${GINKGO_JUNIT_OPTS}" -v --skip-package=upgrade "${LWS_SRC}/test/e2e/..."

  echo "Running e2e upgrade tests for operand"
  SNAPSHOT_PATH="$(mktemp)"

  echo "Running upgrade phase: before"
  LWS_NAMESPACE=openshift-lws-operator \
  LWS_UPGRADE_PHASE=before \
  LWS_UPGRADE_SNAPSHOT_PATH="$SNAPSHOT_PATH" \
  IMAGE_TAG="$RELATED_IMAGE_OPERAND_IMAGE" \
    $GINKGO "${GINKGO_JUNIT_OPTS}" -v "${LWS_SRC}/test/e2e/upgrade"

  echo "Upgrading operand image"
  oc set env deployment/openshift-lws-operator \
    -n openshift-lws-operator \
    RELATED_IMAGE_OPERAND_IMAGE="$RELATED_IMAGE_OPERAND_IMAGE"
  oc wait deployment lws-controller-manager \
    -n openshift-lws-operator \
    --for=condition=Available --timeout=5m

  echo "Running upgrade phase: after"
  LWS_NAMESPACE=openshift-lws-operator \
  LWS_UPGRADE_PHASE=after \
  LWS_UPGRADE_SNAPSHOT_PATH="$SNAPSHOT_PATH" \
  IMAGE_TAG="$RELATED_IMAGE_OPERAND_IMAGE" \
    $GINKGO "${GINKGO_JUNIT_OPTS}" -v "${LWS_SRC}/test/e2e/upgrade"

  rm -f "$SNAPSHOT_PATH"
}

cert_manager_deploy
deploy_lws_operator
if [ "${RUN_OPERAND_TEST:-}" == 'true' ]; then
  run_e2e_operand_tests
fi
