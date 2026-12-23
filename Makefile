all: build
.PHONY: all

SOURCE_GIT_TAG ?=$(shell git describe --long --tags --abbrev=7 --match 'v[0-9]*' || echo 'v1.3.0-$(SOURCE_GIT_COMMIT)')
SOURCE_GIT_COMMIT ?=$(shell git rev-parse --short "HEAD^{commit}" 2>/dev/null)

# Use go.mod go version as a single source of truth of Ginkgo version.
GINKGO_VERSION ?= $(shell go list -m -f '{{.Version}}' github.com/onsi/ginkgo/v2)

GOLANGCI_LINT = $(shell pwd)/_output/tools/bin/golangci-lint
GOLANGCI_LINT_VERSION ?= v2.14.0

# OS_GIT_VERSION is populated by ART
# If building out of the ART pipeline, fallback to SOURCE_GIT_TAG
ifndef OS_GIT_VERSION
	OS_GIT_VERSION = $(SOURCE_GIT_TAG)
endif

# Include the library makefile
include $(addprefix ./vendor/github.com/openshift/build-machinery-go/make/, \
	golang.mk \
	targets/openshift/images.mk \
	targets/openshift/deps.mk \
)

# Exclude e2e tests from unit testing
GO_TEST_PACKAGES :=./pkg/... ./cmd/...
GO_BUILD_FLAGS :=-trimpath -tags strictfipsruntime,no_openssl

# Settings every FIPS image must carry. check-payload inspects built binaries
# but cannot detect that these were never set. GO_BUILD_FLAGS is checked
# expanded, not grepped: a later assignment could silently drop the tags.
FIPS_DOCKERFILES     := Dockerfile Dockerfile.ci
FIPS_DOCKER_REQUIRED := GOEXPERIMENT=strictfipsruntime GOFIPS140=v1.26.0 CGO_ENABLED=0
FIPS_BUILD_TAGS      := strictfipsruntime no_openssl
FIPS_FORBIDDEN       := boringcrypto crypto/tls/fipsonly

.PHONY: verify-fips
verify-fips:
	@rc=0; \
	for t in $(FIPS_BUILD_TAGS); do \
		echo '$(GO_BUILD_FLAGS)' | grep -qF -- "$$t" || { echo "FIPS: GO_BUILD_FLAGS is missing build tag '$$t' (expanded to: $(GO_BUILD_FLAGS))"; rc=1; }; \
	done; \
	for f in $(FIPS_DOCKERFILES); do \
		for s in $(FIPS_DOCKER_REQUIRED); do \
			grep -qF -- "$$s" "$$f" || { echo "FIPS: $$f is missing required setting: $$s"; rc=1; }; \
		done; \
		for s in $(FIPS_FORBIDDEN); do \
			if grep -qF -- "$$s" "$$f"; then echo "FIPS: $$f must not use: $$s"; rc=1; fi; \
		done; \
	done; \
	if [ $$rc -ne 0 ]; then echo "FIPS build settings check failed"; exit 1; fi; \
	echo "FIPS build settings OK"

IMAGE_REGISTRY := registry.ci.openshift.org

# This will call a macro called "build-image" which will generate image specific targets based on the parameters:
# $0 - macro name
# $1 - target name
# $2 - image ref
# $3 - Dockerfile path
# $4 - context directory for image build
$(call build-image,ocp-lws-operator,$(IMAGE_REGISTRY)/ocp/4.20:lws-operator, ./Dockerfile,.)
# LWS operand image, built from the kubernetes-sigs/lws submodule at upstream/lws/src.
$(call build-image,ocp-lws-operand,$(IMAGE_REGISTRY)/ocp/4.20:lws-operand, ./Dockerfile.ci.lws,.)

$(call verify-golang-versions,Dockerfile.ci)

regen-crd:
	go build -o _output/tools/bin/controller-gen ./vendor/sigs.k8s.io/controller-tools/cmd/controller-gen
	./_output/tools/bin/controller-gen crd paths=./pkg/apis/leaderworkersetoperator/v1/... output:crd:dir=./manifests
	cp manifests/operator.openshift.io_leaderworkersetoperators.yaml deploy/00_lws-operator.crd.yaml

golangci-lint:
		@[ -f $(GOLANGCI_LINT) ] || { \
    	set -e ;\
    	curl -sSfL https://golangci-lint.run/install.sh | sh -s -- -b $(shell dirname $(GOLANGCI_LINT)) $(GOLANGCI_LINT_VERSION) ;\
    	}
.PHONY: golangci-lint

lint: golangci-lint
	$(GOLANGCI_LINT) run --verbose --print-resources-usage
.PHONY: lint

generate: generate-clients regen-crd generate-controller-manifests update-cluster-service-version
.PHONY: generate

generate-clients:
	GO=GO111MODULE=on GOFLAGS=-mod=readonly hack/update-codegen.sh
.PHONY: generate-clients

generate-controller-manifests: submodule-init
	hack/update-lws-controller-manifests.sh
.PHONY: generate-controller-manifests

# The LWS operand source is the kubernetes-sigs/lws submodule at upstream/lws/src,
# tracking upstream main. See docs/upstream-submodule.md.
submodule-init:
	git submodule update --init upstream/lws/src
.PHONY: submodule-init

# Move the submodule to the latest commit on upstream main.
submodule-update:
	git submodule update --init --remote upstream/lws/src
.PHONY: submodule-update

# Bump the submodule and regenerate the operand manifests in one step.
submodule-workflow: submodule-update generate-controller-manifests
.PHONY: submodule-workflow

# Build the operand binary from the submodule (output: upstream/lws/src/bin/manager).
build-operand: submodule-init
	upstream/lws/build.sh
.PHONY: build-operand

# Build the operand container image from the submodule.
# Override OPERAND_DOCKERFILE=Dockerfile.ci.lws to use the OpenShift CI base images.
CONTAINER_TOOL ?= podman
OPERAND_IMAGE ?= localhost/lws-operand:latest
OPERAND_DOCKERFILE ?= Dockerfile.lws
# Extra build flags, e.g. to build without Red Hat registry access:
# OPERAND_BUILD_ARGS="--build-arg BUILDER_IMAGE=docker.io/library/golang:1.27 --build-arg GOEXPERIMENT="
OPERAND_BUILD_ARGS ?=
image-operand: submodule-init
	$(CONTAINER_TOOL) build $(OPERAND_BUILD_ARGS) -f $(OPERAND_DOCKERFILE) -t $(OPERAND_IMAGE) .
.PHONY: image-operand

push-operand: image-operand
	$(CONTAINER_TOOL) push $(OPERAND_IMAGE)
.PHONY: push-operand

update-cluster-service-version:
	hack/update-cluster-service-version.sh
.PHONY: update-cluster-service-version

verify-codegen:
	GO=GO111MODULE=on GOFLAGS=-mod=readonly hack/verify-codegen.sh
.PHONY: verify-codegen

verify-controller-manifests:
	hack/verify-lws-controller-manifests.sh
.PHONY: verify-controller-manifests

clean:
	$(RM) ./lws-operator
	$(RM) -r ./_tmp
	$(RM) -r ./_output
.PHONY: clean

GINKGO = $(shell pwd)/_output/tools/bin/ginkgo
.PHONY: ginkgo
ginkgo: ## Download ginkgo locally if necessary.
	test -s $(shell pwd)/_output/tools/bin/ginkgo || GOFLAGS=-mod=readonly GOBIN=$(shell pwd)/_output/tools/bin go install github.com/onsi/ginkgo/v2/ginkgo@$(GINKGO_VERSION)

test-e2e: GO_TEST_PACKAGES :=./test/e2e
test-e2e: GO_TEST_FLAGS :=-v -timeout=3h -count=1
test-e2e: test-unit
.PHONY: test-e2e

test-e2e-operand: ginkgo
	RUN_OPERAND_TEST=true GINKGO=$(GINKGO) hack/e2e-test.sh
.PHONY: test-e2e-operand

# Run the upstream WorkloadAwareScheduling-labeled gang scheduling e2e tests against an
# OpenShift 5.1 Tech Preview cluster (TechPreviewNoUpgrade feature set, which enables
# GenericWorkload). Requires scheduling.k8s.io/v1beta1 to be served, a cluster-admin
# kubeconfig, and pull access to docker.io for the test pod image.
# The "Should keep the gang pending until enough capacity is available" spec is skipped
# because its capacity-blocker pod violates the restricted PodSecurity admission on OCP.
test-e2e-operand-was: ginkgo
	RUN_OPERAND_TEST=true RUN_UPGRADE_TEST=false SCHEDULER_PROVIDER=kubernetes E2E_LABEL_FILTER=WorkloadAwareScheduling E2E_SKIP='Should keep the gang pending until enough capacity is available' GINKGO=$(GINKGO) hack/e2e-test.sh
.PHONY: test-e2e-operand-was

generate-bundle:
	operator-sdk generate bundle --input-dir deploy --version 1.3.0 --channels=stable --default-channel=stable --package leader-worker-set --output-dir=.
.PHONY: generate-bundle
