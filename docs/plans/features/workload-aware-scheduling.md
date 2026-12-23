# Test Plan for Workload-Aware Scheduling for LeaderWorkerSet

**Plan Status:** Draft
**Feature:** [OCPSTRAT-3928](https://redhat.atlassian.net/browse/OCPSTRAT-3928) — Workload-Aware Scheduling for LeaderWorkerSet (OCP 5.1 Tech Preview)
**Testing Epic:** *to be assigned — link the LWS testing epic for OCPSTRAT-3928 here*

## Overview

- [References](#references) — KEPs, JIRA tickets, docs, and known bugs
- [Introduction](#introduction) — What the feature is and what changed
- [Test Strategy](#test-strategy) — Upstream vs downstream approach
- [Test Scope](#test-scope) — Upstream and downstream scenarios
- [Out of Scope](#out-of-scope) — What we're not testing and why
- [Target Environments](#target-environments) — OCP versions, architectures, FIPS, disconnected, Hypershift
- [Test Deliverables](#test-deliverables) — PRs and test reports we produce
- [Test Tasks](#test-tasks) — Work breakdown
- [Pass/Fail Criteria](#passfail-criteria) — Exit criteria
- [Risks](#risks) — Blockers and unknowns

## References

| Type | Link |
|------|------|
| Feature | [OCPSTRAT-3928](https://redhat.atlassian.net/browse/OCPSTRAT-3928) — Workload-Aware Scheduling for LeaderWorkerSet (OCP 5.1 Tech Preview): `scheduling.k8s.io/v1beta1` `Workload`/`PodGroup` APIs, served when the cluster Tech Preview feature set (`TechPreviewNoUpgrade`) enables `GenericWorkload` |
| Testing Epic | *to be assigned* |
| Native APIs | `scheduling.k8s.io/v1beta1` `Workload` and `PodGroup`, enabled by the `GenericWorkload` feature gate in kube-apiserver and kube-scheduler |
| Upstream operand | [kubernetes-sigs/lws](https://github.com/kubernetes-sigs/lws), submodule at `upstream/lws/src` tracking `main` |
| Upstream tests | `test/e2e/e2e_gang_scheduling_test.go` in openshift/kubernetes-sigs-lws, label `WorkloadAwareScheduling`, selected by `SCHEDULER_PROVIDER=kubernetes` |
| Operator change | Branch `workload-aware-scheduling-lws` — `pkg/operator/target_config_reconciler.go`, `pkg/operator/target_config_reconciler_test.go`, `hack/e2e-test.sh`, `Makefile` (`test-e2e-operand-was`), `README.md`, `ARCHITECTURE.md` |
| First WAS e2e run | `artifacts/junit_report.xml` (2026-12-10): 4 of 5 `WorkloadAwareScheduling` specs passed, 1 skipped (see U3 and [Risks](#risks)) |
| Upstream docs | Upstream LWS docs for `spec.scheduling` (Workload-Aware Scheduling) in kubernetes-sigs/lws — *link to be pinned when the operand version is pinned* |
| Downstream docs | `README.md` — "Workload-Aware Scheduling e2e (OCP 5.1 Tech Preview)" |
| Bugs | None known. Known limitations: the "Should keep the gang pending until enough capacity is available" spec is skipped (see U3); `TechPreviewNoUpgrade` is irreversible on a cluster; the `DisaggregatedSet E2E Suite` contains no `WorkloadAwareScheduling` specs today |

## Introduction

LeaderWorkerSet has a Workload-Aware Scheduling (WAS) feature that gang-schedules LWS groups: each replica (leader + workers), or the whole LeaderWorkerSet, is scheduled as a unit through native Kubernetes `PodGroup`/`Workload` objects instead of individual pods. The LeaderWorkerSet CR gains an immutable `spec.scheduling` field with `disruptionMode` (`all`/`single`) at the replica, leader and worker level. The operand only serves this behavior when it runs with the `WorkloadAwareScheduling` feature gate enabled and `gangSchedulingManagement.schedulerProvider: kubernetes` set in its `controller_manager_config.yaml`; without the provider, the operand's webhook rejects `spec.scheduling`. Both settings are required, and both point at the native `scheduling.k8s.io/v1beta1` APIs.

Before this change, the operator deployed the operand with the stock configuration and had no awareness of the WAS APIs, so the feature could not be used on any cluster regardless of its capabilities. The operator now detects, on every reconcile, whether the API server serves `scheduling.k8s.io/v1beta1` `Workload` and `PodGroup` (via `ServerResourcesForGroupVersion`; `IsNotFound` means "feature unavailable", any other discovery error fails the sync and is retried). Both kinds must be served — a partial answer is treated as "absent", so the feature is never half-enabled. When both are served, the operator renders the embedded `assets/lws-controller-config/config.yaml` extended with `featureGates.WorkloadAwareScheduling: true` and `gangSchedulingManagement.schedulerProvider: kubernetes`, preserving the rest of the base configuration, and applies it as the `lws-manager-config` ConfigMap. The ConfigMap's resourceVersion is tracked as a `configmaps/lws-manager-config` annotation on the operand Deployment pod template, so the config change rolls the operand automatically.

These APIs are only served on clusters with the `GenericWorkload` feature gate — in practice OpenShift 5.1 with the Tech Preview feature set (`TechPreviewNoUpgrade`). The feature is therefore Tech Preview, opt-in at the cluster level, and off everywhere else: on clusters without the APIs the rendered config is byte-for-byte the base config and nothing about the operand changes.

## Test Strategy

Two-tiered, following the pattern used for other LWS/Kueue-adjacent features:

- **Upstream:** The operand (kubernetes-sigs-lws) owns the controller logic, the webhook and the PodGroup/Workload lifecycle. Its `WorkloadAwareScheduling`-labeled e2e specs are the authoritative runtime coverage and are reused through the operator deployment, not re-implemented downstream: `make test-e2e-operand-was` runs the upstream suite from the `upstream/lws/src` submodule, deploys this operator + operand on the cluster, and runs ginkgo with `--label-filter=WorkloadAwareScheduling --fail-on-empty` (fail-on-empty applies per suite). Upstream controller/webhook unit and integration tests are not runnable downstream and are treated as reference (U7). Upstream volcano-provider gang scheduling specs exist but are **not** selected: the operator only enables `schedulerProvider: kubernetes` (U6). A reused upstream case counts as downstream coverage only when it makes an equivalent observable assertion, runs against the operator-managed deployment, and its JUnit report shows it selected and run — not filtered.
- **Downstream:** Tests in this repo cover what upstream cannot, split by layer:
  - Unit tests check the CR → ConfigMap rendering and the discovery gate (T1–T3 implemented; T4–T5 planned). They use a fake discovery client and a fake kube client — no cluster needed, run by `make test`.
  - E2E tests in `test/e2e/` do not yet cover WAS. The planned cases (E1–E12) check what is only observable through the operator-managed deployment on a real Tech Preview cluster: the enablement chain, the rollout, the negative path on non-WAS clusters, the disable path, and the CI lane behavior itself. Until they run, WAS runtime behavior on OpenShift is covered only by the manual run recorded in `artifacts/junit_report.xml`.
  - The e2e harness (`hack/e2e-test.sh`) was extended to support targeted lanes: `SCHEDULER_PROVIDER=kubernetes` adds a fail-fast preflight (`oc get --raw=/apis/scheduling.k8s.io/v1beta1`), `E2E_LABEL_FILTER` selects the WAS specs with `--fail-on-empty`, `E2E_SKIP` excludes specs, `--skip-cert-manager-install`/`--skip-lws-install` allow running against a cluster with the operator already installed, and `--skip-package` excludes `disaggregatedset` when a label filter is set (it contains no WAS specs and would fail `--fail-on-empty` otherwise).
  - Manual tests check the Tech Preview enablement workflow and the README (M1–M2).

## Test Scope

### Upstream Tests

All upstream WAS specs live in `test/e2e/e2e_gang_scheduling_test.go` ("leaderWorkerSet e2e gang scheduling tests with Kubernetes WAS enabled") and require `SCHEDULER_PROVIDER=kubernetes`. They are selected by `make test-e2e-operand-was` (run from the `upstream/lws/src` submodule). "Selected by the WAS lane" refers to that target.

| ID | Upstream tests | What It Validates | Selected by the WAS lane | Status / downstream use |
|----|----------------|-------------------|--------------------------|------------------------|
| U1 | `Should schedule each replica as a gang` | Each replica's pods gang-schedule via a per-replica PodGroup; a replica does not start until its PodGroup admits | Yes | Ran 2026-12-10, passed |
| U2 | `Should schedule the whole LWS as a gang` | The whole LeaderWorkerSet is admitted/scheduled as one PodGroup | Yes | Ran 2026-12-10, passed |
| U3 | `Should keep the gang pending until enough capacity is available` | A gang with insufficient capacity pends instead of partially scheduling | Yes | **Skipped** — its capacity-blocker pod violates restricted PodSecurity admission on OCP. Re-enable planned (see Test Tasks, Risks) |
| U4 | `Should recreate the group with a distinct per-incarnation PodGroup when a worker pod restarts` | A restarted group gets a fresh PodGroup; group identity and disruption behavior are preserved | Yes | Ran 2026-12-10, passed |
| U5 | `Should complete a rolling update when LWS size is increased` | Rolling update with increased size completes under WAS admission | Yes | Ran 2026-12-10, passed |
| U6 | Volcano-labeled gang scheduling specs (`LeaderCreated`/`LeaderReady` startup policies, cleanup, resize, rolling update) | Volcano scheduler provider behavior | No (label filter selects `WorkloadAwareScheduling` only) | Out of scope — the operator does not enable the volcano provider |
| U7 | Upstream controller/webhook unit and integration tests for `spec.scheduling` (feature gate on/off, disruption modes, immutability) | Webhook admission of `spec.scheduling`, gate enforcement, PodGroup lifecycle logic | No (not e2e; not rerun downstream) | Reference; the downstream negative path is E7 |

### Downstream Tests

Unit tests are implemented on branch `workload-aware-scheduling-lws` in `pkg/operator/target_config_reconciler_test.go` and run via `make test`. E2E and Manual cases are planned.

#### Unit Tests

| ID | Scenario | What It Validates | Location / Status |
|----|----------|-------------------|-------------------|
| T1 | WAS APIs absent | ConfigMap renders with no `featureGates` and no `gangSchedulingManagement` | `TestManageConfigmapWithoutWorkloadAwareSchedulingAPIs` — Implemented |
| T2 | Partial WAS APIs (`Workload` served, `PodGroup` not) | Feature is not half-enabled; no WAS settings rendered | `TestManageConfigmapWithPartialWorkloadAwareSchedulingAPIs` — Implemented |
| T3 | WAS APIs present | `featureGates.WorkloadAwareScheduling: true`, `gangSchedulingManagement.schedulerProvider: kubernetes`, and the base config is preserved (`kind: Configuration`, `internalCertManagement.enable: false`) | `TestManageConfigmapWithWorkloadAwareSchedulingAPIs` — Implemented |
| T4 | Discovery error | A non-404 discovery error from `ServerResourcesForGroupVersion` fails `manageConfigmap` without applying a ConfigMap and without touching the currently applied config; the sync retries | `pkg/operator/target_config_reconciler_test.go` — Planned |
| T5 | Disable path | WAS was enabled, then an API disappears (feature set reverted): the rendered config drops the WAS settings and the operand gets rolled through the ConfigMap resourceVersion annotation; sync is idempotent across reconciles | `pkg/operator/target_config_reconciler_test.go` — Planned |

#### E2E Tests

Planned. The WAS lane (`make test-e2e-operand-was`) on an OCP 5.1 Tech Preview cluster is the vehicle for E1–E6. E2 operates through the operator-managed deployment; there is no operator code path that enables WAS other than discovery + ConfigMap, so these are not coverable upstream.

| ID | Scenario | What It Validates | Status |
|----|----------|-------------------|--------|
| E1 | Enablement chain | On a TP cluster with the operator installed, the rendered `lws-manager-config` contains `featureGates.WorkloadAwareScheduling: true` and `gangSchedulingManagement.schedulerProvider: kubernetes`; the operand Deployment rolls (config resourceVersion annotation appears on the new pod template); the `LeaderWorkerSetOperator` CR is `Available` and not `Degraded` | Planned |
| E2 | Per-replica gang run | U1 passes against the operator-managed operand; the created PodGroups/Workloads match the LWS `spec.scheduling` disruption mode | Planned (via U1) |
| E3 | Whole-LWS gang run | U2 passes against the operator-managed operand | Planned (via U2) |
| E4 | Capacity pending | U3 passes once re-enabled (PodSecurity-compliant capacity blocker or a namespace exempt from restricted PSA); gangs stay pending until quota is freed, then admit | Planned — blocked by the U3 skip |
| E5 | Per-incarnation PodGroup | U4 passes; a new PodGroup is created for the restarted incarnation | Planned (via U4) |
| E6 | Rolling update with size increase | U5 passes; rollout completes under WAS admission | Planned (via U5) |
| E7 | Negative path (non-WAS cluster) | On a cluster without the WAS APIs (OCP 4.x, or 5.1 without the Tech Preview feature set): the config has no WAS settings, an LWS with `spec.scheduling` is rejected by the operand webhook, the operator reports `Available` and is not `Degraded`, and existing (non-`spec.scheduling`) workloads are unaffected | Planned |
| E8 | Disable path (characterization) | Not reproducible as a supported in-cluster flow: `TechPreviewNoUpgrade` is irreversible, and on a TP cluster the operator re-renders the WAS config on every reconcile (discovery always succeeds), reverting any hand-edit of `lws-manager-config`. Characterize only out-of-band: (a) T5 covers the rendering; (b) confirm the operator reverts a hand-edited ConfigMap back to the WAS-enabled state; (c) roll the operand with WAS settings removed out-of-sync and record the behavior of existing PodGroups/Workloads, replacement groups and the LWS `Available` condition. Non-gating: record observed behavior, not an expected outcome | Planned (characterization, non-gating) |
| E9 | Upgrade path | Upgrade from the previous operator release (no WAS support) on a TP cluster: the new operand image starts with WAS enabled, the operand rolls via config annotation, pre-existing LWSs without `spec.scheduling` are unaffected and do not get PodGroups | Planned |
| E10 | Disconnected | The WAS lane passes on a disconnected cluster with mirrored images, including `docker.io/nginxinc/nginx-unprivileged:1.27` used by the upstream test pods | Planned |
| E11 | Regression of existing lanes | `make test`, `make test-e2e` and `make test-e2e-operand` pass unchanged; `--skip-cert-manager-install` / `--skip-lws-install` are honored; the `disaggregatedset` package is not selected by the WAS lane | Planned |
| E12 | Harness fail-on-empty guard | Pointing `E2E_LABEL_FILTER` at a label matching nothing fails the lane loudly (JUnit shows the suite-level reason "Detected no specs ran and --fail-on-empty is set"); this is the intended behavior, not a bug | Planned |
| E13 | FIPS | The WAS lane passes on a FIPS-enabled cluster (operator is built with `strictfipsruntime`) | Planned |

#### Manual Tests

| ID | Scenario | What It Validates | Status |
|----|----------|-------------------|--------|
| M1 | Tech Preview enablement workflow | The README steps work: `oc patch featuregate cluster --type=merge -p '{"spec":{"featureSet":"TechPreviewNoUpgrade"}}'`, `scheduling.k8s.io/v1beta1` becomes served, operator enables WAS without manual config changes | Proposed |
| M2 | README WAS section accuracy | The documented prerequisites (5.1, feature set, cluster-admin, docker.io pull access) match what the lane actually needs; the warning against shared clusters is justified by the irreversible feature-set change | Proposed |

## Out of Scope

- Volcano as a gang scheduling provider — the operator never sets `schedulerProvider: volcano`; upstream volcano specs (U6) are not selected by the WAS lane
- Kueue's role in gang scheduling (admission, quotas, preemption of PodGroups) — covered by the kueue-operator test plans; LWS creates the PodGroups, Kueue admits them, the scheduler binds the pods
- DisaggregatedSet gang scheduling — no upstream `WorkloadAwareScheduling` specs exist for DisaggregatedSet today; its suite is excluded from the WAS lane rather than failing it
- LWS controller internals and PodGroup/Workload lifecycle logic — covered by upstream U1–U7
- The `GenericWorkload` feature gate's effect on the scheduler, kube-apiserver and other workloads — owned by the cluster operators/kubernetes, not by this operator
- Performance and scalability at large gang sizes
- NodePlacement × WAS interaction (`nodePlacement` + `spec.scheduling` on the same operand/LWS) — no known interaction; add only if a defect appears

### Scenarios considered and excluded

| Scenario | Reason |
|----------|--------|
| Half-enabled state (gate on, provider missing) via an operator code path | Not reachable: the operator always renders both together, and the config is not user-editable through a supported path |
| Editing `lws-manager-config` by hand to drop `schedulerProvider` and observe webhook rejection | Unsupported configuration path; E7 covers rejection on non-WAS clusters through supported means |
| Removing `--fail-on-empty` instead of excluding the `disaggregatedset` package | Would make the lane silently green when the upstream label is renamed/removed; the guard is intentional (E12) |
| Re-running the full upstream suite (unfiltered) in the WAS lane | Runs hundreds of unrelated specs against a TP cluster and would require privileged capacity-blocker pods; out of budget for this lane |
| Asserting simultaneous Pod readiness for gangs | Atomic admission ≠ simultaneous Ready; upstream tests assert admission/scheduling, not readiness |
| Testing `.spec.scheduling` on the `Hash` groupIdentity with mid-rollout PodGroup replacement | Upstream scope (the operand implements it); downstream adds no assertion until a defect appears |

## Target Environments

- Disconnected — E10 (mirror `docker.io/nginxinc/nginx-unprivileged:1.27` for the upstream test pods)
- FIPS — E13
- ARCH (x86_64, ARM64) — operator and operand images must be available for both; evidence recorded per run
- OCP versions: 5.1 Tech Preview (positive path, E1–E6, E13); OCP 4.x and/or 5.1 without the Tech Preview feature set (negative path, E7). Both recorded with the exact `ocp-release` build
- Hypershift — HCP: the control-plane feature gates are constrained by the hosting platform; WAS enablement on HCP is unverified and likely unsupported today. Verify explicitly or record as not supported — see [Risks](#risks)
- Cluster requirements for the WAS lane: cluster-admin (tests create namespaces and patch node status to advertise a fake extended resource), pull access to docker.io, and an OCP 5.1 TP cluster (`TechPreviewNoUpgrade` enables `GenericWorkload`; verify with `oc get --raw=/apis/scheduling.k8s.io/v1beta1`)
- A dedicated, disposable TP cluster is required — `TechPreviewNoUpgrade` is irreversible

## Test Deliverables

- The operator change on branch `workload-aware-scheduling-lws` (code, unit tests, harness, docs) — **with the `deploy/05_deployment.yaml` dev-image pins reverted to `${OPERATOR_IMAGE}`/`${OPERAND_IMAGE}` placeholders before merge** (see [Risks](#risks)); currently it points at `quay.io/kevin-oss/lws-operator:dec10` and a hardcoded operand digest, which defeats the `sed` substitution in `hack/e2e-test.sh`
- CI lane(s) running the WAS lane (`make test-e2e-operand-was`) on OCP 5.1 TP clusters, in addition to the existing `test-e2e`/`test-e2e-operand` lanes
- Unit tests T1–T3 run in existing CI `test` jobs; T4–T5 added with the change
- Downstream e2e E1–E13, once automated, run by the TP lane
- JUnit evidence (`artifacts/junit_report.xml`) with run links for every reported pass
- Test report with information for the Docs team (feature maturity: Tech Preview)

## Test Tasks

- Test plan creation and review (this document)
- Revert `deploy/05_deployment.yaml` dev-image pins to placeholders
- Unit test automation: T4 (discovery error), T5 (disable path)
- Harness fixes: exclude `disaggregatedset` from the label-filtered run (`E2E_SKIP_PACKAGE`, default `upgrade,disaggregatedset` when `E2E_LABEL_FILTER` is set), skip flags, fail-fast preflight — landed in `hack/e2e-test.sh` with this change
- Downstream e2e automation E1–E13 on a TP lane
- Re-enable U3 ("Should keep the gang pending until enough capacity is available"): fix the capacity-blocker PodSecurity violation (or run the lane where restricted PSA permits it) and drop `E2E_SKIP` from the `test-e2e-operand-was` target
- CI configuration for an OCP 5.1 TP lane (cluster provisioning, Tech Preview feature set, image mirroring for disconnected runs)
- Post-merge: verify existing lanes (`test-e2e`, `test-e2e-operand`) are unaffected
- Execution with repeated runs of the WAS lane to detect timing and cleanup flakes; evidence collection (operator/operand digests, OCP version, feature set, JUnit with selected specs)
- Manual checks M1 and M2

## Pass/Fail Criteria

- No critical or major defects remain open
- T1–T3 pass in CI `make test`; T4–T5, once automated, pass in CI `make test`
- The WAS lane fails loudly when its label filter matches nothing (E12), and skips no spec silently other than the documented U3 skip until U3 is re-enabled
- E1–E7, once automated, pass on a recorded OCP 5.1 TP build combination, with JUnit showing each spec selected and run; reused upstream cases count only under the [test strategy](#test-strategy) rule
- E8 (disable path) is non-gating: its observed behavior is recorded, not judged against an expected outcome
- U3 remains a documented skip until re-enabled; the lane is not reported green for the capacity scenario until U3 runs
- Existing lanes (`make test-e2e`, `make test-e2e-operand`) pass without modification
- `deploy/05_deployment.yaml` contains placeholders, not dev images, in the merged change
- No test is reported as passing without a run link; until E1–E13 run, WAS runtime behavior on OpenShift is recorded as covered only by the manual run in `artifacts/junit_report.xml`

## Risks

| Risk | Impact |
|------|--------|
| `TechPreviewNoUpgrade` is irreversible on a cluster | Any cluster used for WAS testing is permanently a TP cluster; the lane needs dedicated, disposable clusters. Never run against shared or production clusters (README warns) |
| OCP 5.1 TP lane availability in CI | Without a provisioned TP lane, E1–E6 and the WAS lane cannot run in CI at all; the work is manual and evidence is point-in-time |
| `deploy/05_deployment.yaml` currently pins dev images (`quay.io/kevin-oss/lws-operator:dec10`, hardcoded operand digest) | If merged as-is, `oc apply -f deploy/` installs untested images and the `sed` placeholder substitution in `hack/e2e-test.sh` silently no-ops; CI would test the wrong artifacts |
| Hypershift/HCP enablement constraints | `GenericWorkload` on hosted control planes is controlled by the hosting platform; WAS may be unenableable there. Until verified, treat Hypershift as unsupported for this feature and do not report it as tested |
| U3 capacity spec is skipped | The most demanding WAS behavior (pending gangs under insufficient capacity) has no automated coverage; a regression in admission/preemption would not be caught until U3 is re-enabled |
| Upstream label drift | If the upstream `WorkloadAwareScheduling` label is renamed or the specs move packages, `--fail-on-empty` fails the lane loudly (by design) and the `disaggregatedset` exclusion hides future WAS specs added to that package; revisit `E2E_SKIP_PACKAGE` when upstream changes layout |
| Discovery is on the critical path of the reconcile | A transient discovery error blocks `manageConfigmap` and therefore the whole sync (the CRD, Deployment and remaining resources are not applied until the ConfigMap step succeeds). No cached fallback exists; a persistent discovery failure degrades the operator. Acceptable for Tech Preview; consider a follow-up to fail open with the last-applied config |
| Disable path is untested and partially untestable | Reverting the feature set is impossible, so E8 characterizes rather than verifies; behavior of running gangs when the operand loses WAS is undefined — operators must not disable the feature set on clusters with live WAS workloads |
| Operand built from the `upstream/lws/src` submodule tracking `main` | The operand is a moving target; e2e evidence is valid only for the digest used in the run. The submodule SHA pins the operand; record it and the image digest in release evidence |
| Cluster-admin requirement and node-status patching in one spec | The lane cannot run on restricted/shared clusters; namespace-scoped alternatives do not exist for the fake extended resource patch |
