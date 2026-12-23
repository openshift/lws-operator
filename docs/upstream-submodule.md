# Managing the LWS operand with a git submodule

The LeaderWorkerSet operand (the `lws-controller-manager` controller) is built and
tested from a git submodule of [kubernetes-sigs/lws](https://github.com/kubernetes-sigs/lws)
at `upstream/lws/src`, which tracks upstream `main`. This is the same model the
[Kueue operator](https://github.com/openshift/kueue-operator) uses for its operand
(`upstream/kueue/src`).

It replaces the old model, where the operand lived in a separate fork
([openshift/kubernetes-sigs-lws](https://github.com/openshift/kubernetes-sigs-lws)),
and this repo referred to the fork through a branch name in `operand-git-ref`.

## Why this is better

**One commit pins everything.** Before, `operand-git-ref` held a *branch name* (`main`),
not a commit. The manifests in `bindata/`, the operand image built in the fork, and
the upstream e2e tests cloned at test time could each come from a different fork
commit. Now the submodule SHA fixes all three: manifests are generated from it, the
operand image is built from it, and the e2e tests run from it. A given lws-operator
commit always means the same operand.

**No fork to keep in sync.** The fork carried no code changes, only build files
(Dockerfiles, Tekton, `vendor/`, OWNERS, renovate). Even so, someone had to
rebase it onto upstream by hand (`upstream<carry>` / `upstream<drop>` commits),
re-vendor it, and fix the conflicts before anything reached the operator. With a
submodule, picking up upstream takes one command (`make submodule-workflow`), and
the result is a reviewable PR in this repo.

**Operand and operator change together.** When upstream adds a CRD field, RBAC rule,
or webhook, the submodule bump, the regenerated manifests, and any reconciler change
go into **one PR**, and CI tests them together. Before, the fork and the operator
changed in separate PRs. In between, the operator could ship manifests that did not
match the operand image.

**Downstream carries are explicit.** If we ever need to change upstream code, the
change goes in `upstream/lws/patch/*.patch`. `upstream/lws/build.sh` applies the
patches at build time, and `upstream/lws/patch/README.md` records why each one
exists. A carry is a reviewed file with a stated reason, not a commit buried in
fork history. Today there are no patches.

**Fewer repos.** The operand image builds from this repo (`Dockerfile.lws`). `make verify`
checks the manifests against a local checkout, so it no longer clones the fork from the network.

## Layout

| Path | Purpose |
|------|---------|
| `upstream/lws/src` | Submodule of `kubernetes-sigs/lws`, `branch = main` in `.gitmodules` |
| `upstream/lws/build.sh` | Applies patches, then builds the operand binary to `upstream/lws/src/bin/manager` (FIPS: `strictfipsruntime`) |
| `upstream/lws/utils.sh` | `apply_patches` helper, which skips patches that are already applied |
| `upstream/lws/patch/` | Downstream carry patches (none today) plus a README that explains each one |
| `Dockerfile.lws` | Konflux operand image (`lws-operand-main` component) |
| `Dockerfile.ci.lws` | OpenShift CI operand image |

## Workflows

```bash
# First checkout (or use: git clone --recurse-submodules)
make submodule-init

# Bump the operand to the latest upstream main and regenerate bindata/ and deploy/
make submodule-workflow
git add upstream/lws/src bindata deploy && git commit -m "Update upstream lws submodule to <short-sha>"

# Build the operand binary locally (upstream Go lacks the strictfipsruntime experiment)
GOEXPERIMENT= make build-operand

# Build the operand image from the submodule (Dockerfile.lws, needs registry.redhat.io login)
make image-operand OPERAND_IMAGE=quay.io/<you>/lws-operand:dev
make push-operand OPERAND_IMAGE=quay.io/<you>/lws-operand:dev

# ...or without Red Hat registry access, using public upstream Go (non-FIPS, dev only)
make image-operand OPERAND_BUILD_ARGS="--build-arg BUILDER_IMAGE=docker.io/library/golang:1.27 --build-arg GOEXPERIMENT="

# OpenShift CI image target (build-machinery-go, uses Dockerfile.ci.lws)
make image-ocp-lws-operand

# Check that bindata/ and deploy/ match the pinned submodule
make verify-controller-manifests

# Run the upstream e2e suite from the submodule against a cluster
make test-e2e-operand
```

To pin a specific upstream commit or release instead of the tip of main:
`git -C upstream/lws/src checkout <sha-or-tag>`, then run `make generate-controller-manifests`.

## Migration notes / follow-ups outside this repo

- **Konflux:** the `lws-operand-main` component in `jobset-lws-pipeline-tenant`
  must have its source repository changed from `openshift/kubernetes-sigs-lws` to
  `openshift/lws-operator`, with Dockerfile `Dockerfile.lws`. Its Tekton pipelines
  (`.tekton/lws-operand-main-*.yaml`) are not in this repo yet; add them when the
  component is moved (triggering on `upstream/lws/**` and `Dockerfile.lws`), keeping the
  same component name and output image so the `RELATED_IMAGE_OPERAND_IMAGE` nudges keep working.
- **OpenShift CI (`openshift/release`):** the operand image should build from this
  repo with `Dockerfile.ci.lws` instead of from the fork. ci-operator clones
  submodules by default.
- **Fork:** once both of the above are switched, archive `openshift/kubernetes-sigs-lws`
  or stop syncing it.
