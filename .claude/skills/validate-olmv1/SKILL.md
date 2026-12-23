---
name: validate-olmv1
description: Run the OLMv1 lifecycle checks for the Leader Worker Set Operator on a live OpenShift 5.x cluster (ClusterExtension install, watchNamespace rules, upgrades and CRD upgrade safety, uninstall without losing workloads, OLMv0 to OLMv1 migration) and produce a pass/fail report. Use when asked to test, reproduce or re-validate OLMv1 support for leader-worker-set, or before releasing a bundle that changes install modes, CRDs or the upgrade graph.
---

# Validate the Leader Worker Set Operator on OLMv1

`validate-olmv1.sh` installs `leader-worker-set` from a catalog through OLMv1
`ClusterExtension`s, runs the scenarios below against the cluster you are logged
into, and writes `results.tsv`, `report.md` and `run.log` to the evidence
directory. The background and the procedures it checks are in
[docs/olmv1.md](../../../docs/olmv1.md).

## Prerequisites

* OpenShift 5.x with OLMv1 (`clusterextensions.olm.operatorframework.io`) and `kube:admin`.
* cert-manager. Without it the operand never becomes Available.
* `oc`, `jq`, `curl`.
* Nothing else on the cluster that you need from `leader-worker-set`.

**Destructive:** the script deletes `openshift-lws-operator`, every CRD the operator owns and every
`LeaderWorkerSet` in the cluster, more than once. `-y` is required.

## Usage

```bash
SK=.claude/skills/validate-olmv1
$SK/validate-olmv1.sh -y                          # all phases (about 25 min)
$SK/validate-olmv1.sh --phase install -y          # one phase; repeat or comma-separate
$SK/validate-olmv1.sh --include-hazard -y         # also reproduce the uninstall hazard
$SK/validate-olmv1.sh --phase cleanup -y          # return the cluster to a clean state
```

Options: `--evidence-dir DIR` (default `./olmv1-evidence-<timestamp>`), `--catalog NAME`
(default `openshift-redhat-operators`; point it at a ClusterCatalog of a candidate build).
Environment overrides for new releases: `CHANNEL`, `FROM_CHANNEL`, `UP_FROM`, `UP_MID`
(optional intermediate hop), `UP_TO`. Current defaults: `CHANNEL=stable-v1.1 FROM_CHANNEL=stable-v1.0 UP_FROM=1.0.1 UP_MID=1.1.0 UP_TO=1.1.1`.

The `catalog` phase reads the install modes of the `UP_TO` bundle from catalogd. Installs set
`watchNamespace` only when the bundle lacks `AllNamespaces`, and the expected outcome of N01
and N02 follows the advertised modes, so the script keeps working when the install modes change.

## Phases and scenarios

| Phase | IDs | Checks |
|---|---|---|
| `catalog` | CAT-01 | versions, channels and install modes of `leader-worker-set` |
| `install` | I01–I07 | install; operand; a running `LeaderWorkerSet`; status; uninstall with no workloads; reinstall; uninstall while a workload runs after orphaning the operator-created CRDs (workload must survive, CRD must be re-owned) |
| `install --include-hazard` | I08–I09 | delete the ClusterExtension with a workload running and nothing orphaned; reinstall |
| `negative` | N01–N05 | no `watchNamespace`; a different `watchNamespace`; unknown config key; `spec.namespace` missing then created; second ClusterExtension for the package |
| `upgrade` | U01–U07 | install `UP_FROM` with a running workload; direct `UP_FROM` → `UP_TO` refused (no edge); hop to `UP_MID`, recording a CRD upgrade safety block as U03a and retrying with `enforcement: None`; then `UP_TO`; new workload after upgrade; downgrade refused under `CatalogProvided`; downgrade with `SelfCertified` |
| `migration` | M01–M04 | OLMv0 Subscription install with a running workload; ClusterExtension for the same version; if it collides, the documented procedure (orphan CRDs, remove and restore the CR, delete colliding objects) must keep the running pods |

`all` runs `cleanup catalog install negative upgrade cleanup migration cleanup`.

## Expected results (OCP 5.1, December 2026)

* CAT-01: versions 1.0.0–1.1.1 in `stable-v1.0` and `stable-v1.1`; install mode `OwnNamespace` only.
* I01–I07, I09, N01–N05, U01–U04, U06 pass. N02 passes because another watch namespace is
  rejected (no `SingleNamespace`). U07 (informational): the SelfCertified downgrade is accepted.
* I02 lists three operator-created CRDs owned by the `cluster` CR: `leaderworkersets`,
  `disaggregatedsets` and `disaggregatedsetrolescalers`. I07 orphans all of them.
* **I08 fails by design:** deleting the ClusterExtension deletes
  `leaderworkersetoperators.operator.openshift.io`, then the `cluster` CR, then the workload CRDs,
  and every `LeaderWorkerSet` with them. I07 shows that orphaning the CRDs first avoids it.
* **U03a fails:** 1.0.1 → 1.1.0 is blocked by the default `Strict` CRD upgrade safety check
  (1.1.0 adds a CEL rule to `leaderworkersetoperators.operator.openshift.io`); U03 passes with
  `enforcement: None`. U02: there is no direct 1.0.1 → 1.1.1 edge.
* **U05 failed in all three runs, not yet explained:** right after 1.1.0 → 1.1.1, creating a
  `LeaderWorkerSet` failed for two to seven minutes with `no endpoints available for service
  "lws-webhook-service"`, although `lws-controller-manager` reported Available.
* **M02 fails:** the ClusterExtension won't adopt the `leaderworkersetoperators.operator.openshift.io`
  CRD that OLMv0 left behind (`ObjectCollision`). M03 runs the procedure that keeps workloads.

## Reading failures

* Rejections are reported on the ClusterExtension's `Progressing` condition: `Retrying`
  (transient, for example a missing namespace or an upgrade the graph forbids) or
  `InvalidConfiguration` (terminal, for example bad `watchNamespace`). `Installed` stays empty.
* Collisions name only the phase on the ClusterExtension. The objects are in
  `oc get clusterobjectset -o json` under `.status.observedPhases[].objectDetails`; the
  script saves them to `migration-collisions.txt`.
* `ClusterExtension` errors back off. After fixing the cause, a spec change (the script
  adds an annotation) makes OLM retry at once.
* The validating webhook can be unavailable for a few seconds while the operand rolls out;
  the script retries workload creation for two minutes.
