# Installing the Leader Worker Set Operator with OLMv1

This note covers installing, upgrading, uninstalling and migrating the Leader
Worker Set (LWS) Operator with an OLMv1 `ClusterExtension` on OpenShift 5.x.
It is based on a validation run of `leader-worker-set` 1.0.1, 1.1.0 and 1.1.1
from the `openshift-redhat-operators` catalog on OCP 5.1 (December 2026). To
repeat the run, use the [`validate-olmv1` skill](../.claude/skills/validate-olmv1/SKILL.md).

## Summary

| Area | Status |
|---|---|
| Install, operand, `LeaderWorkerSet` workloads | Works. Needs `watchNamespace`, and the namespace must already exist |
| Upgrade 1.1.0 → 1.1.1 | Works with default settings; running pods are kept |
| Upgrade 1.0.1 → 1.1.0 | **Blocked** by the default CRD upgrade safety check |
| Uninstall | **Deletes every `LeaderWorkerSet` in the cluster** unless you prepare first |
| Migration from OLMv0 | **Blocked** by an object collision; the fix needs the same preparation |

## Install

The bundle supports only the `OwnNamespace` install mode, so the
`ClusterExtension` must set `watchNamespace` to its own namespace. OLMv1 only
creates the install namespace when `spec.namespace` is left out, so create it
first:

```yaml
apiVersion: v1
kind: Namespace
metadata:
  name: openshift-lws-operator
---
apiVersion: olm.operatorframework.io/v1
kind: ClusterExtension
metadata:
  name: leader-worker-set
spec:
  namespace: openshift-lws-operator
  config:
    configType: Inline
    inline:
      watchNamespace: openshift-lws-operator
  source:
    sourceType: Catalog
    catalog:
      packageName: leader-worker-set
      channels:
        - stable-v1.1
```

Then create the operand as usual (`LeaderWorkerSetOperator` named `cluster`).
cert-manager must be installed for the operand to become Available.

What happens if you get this wrong:

- **No `watchNamespace`:** the install fails with
  `required field "watchNamespace" is missing` (`Progressing=False`, reason
  `InvalidConfiguration`).
- **A different `watchNamespace`:** it is rejected with
  `must be "openshift-lws-operator" ... because this operator only supports OwnNamespace install mode`.
- **Namespace missing:** `Progressing` reports
  `namespace "openshift-lws-operator" not found; when set, spec.namespace must reference an existing namespace`.
  The controller retries after you create it, but its error backoff can delay
  the install by several minutes. Any change to the `ClusterExtension` (for
  example adding an annotation) makes it retry at once.

## Uninstall: deleting the ClusterExtension deletes all workloads

The operator creates the workload CRDs (`leaderworkersets.leaderworkerset.x-k8s.io`,
`disaggregatedsets.disaggregatedset.x-k8s.io`,
`disaggregatedsetrolescalers.disaggregatedset.x-k8s.io`) with an
ownerReference to the `LeaderWorkerSetOperator` `cluster` CR
(`manageCustomResourceDefinition` in `pkg/operator/target_config_reconciler.go`).
When the `ClusterExtension` is deleted:

1. OLMv1 deletes the CRDs that the bundle ships, including
   `leaderworkersetoperators.operator.openshift.io`.
2. That deletes the `cluster` CR.
3. The garbage collector deletes every CRD the CR owns, and with them every
   `LeaderWorkerSet` and `DisaggregatedSet` in the cluster. Their pods are
   gone within about 45 seconds.

OLMv0 never deleted CRDs on uninstall, so this only happens with OLMv1.

**To uninstall without losing workloads,** remove the ownerReferences from the
operator-created CRDs first:

```bash
for crd in $(oc get crd -o json | jq -r '.items[]|select(any(.metadata.ownerReferences[]?; .kind=="LeaderWorkerSetOperator"))|.metadata.name'); do
  oc patch crd "$crd" --type=json -p '[{"op":"remove","path":"/metadata/ownerReferences"}]'
done
oc delete clusterextension leader-worker-set
```

The workloads keep running, without a controller, until the operator is
installed again. On reinstall, create the `cluster` CR again; the operator
takes ownership of the CRDs again.

To remove the operator *and* its workloads on purpose, delete the workloads,
then the `cluster` CR, then the `ClusterExtension`.

## Upgrade

- **1.1.0 → 1.1.1** works with the default settings, and running pods are kept.
- **1.0.1 → 1.1.1 cannot be done in one step.** 1.1.1 only skips 1.1.0, so the
  catalog has no edge from 1.0.1. Upgrade to 1.1.0 first. You also need
  `channels: [stable-v1.1]`, because 1.1.0 is not in `stable-v1.0`.
- **1.0.1 → 1.1.0 is blocked by the default CRD upgrade safety check.** 1.1.0
  adds a CEL rule (`self.metadata.name == 'cluster'`) to
  `leaderworkersetoperators.operator.openshift.io`. The default `Strict`
  enforcement treats it as unsafe, and `Progressing` reports
  `validating upgrade for CRD "leaderworkersetoperators.operator.openshift.io": ... unhandled changes found`.
  For that one hop, set:

  ```yaml
  spec:
    install:
      preflight:
        crdUpgradeSafety:
          enforcement: None
  ```

  The rule only enforces the singleton name `cluster`, which the operator
  already requires, so a working CR is not affected.
- Downgrades are refused under the default `upgradeConstraintPolicy:
  CatalogProvided` and allowed with `SelfCertified`.

## Migrating from OLMv0

Deleting the Subscription, CSV and OperatorGroup and then creating a
`ClusterExtension` is not enough. OLMv0 leaves
`leaderworkersetoperators.operator.openshift.io` behind, and OLMv1 refuses to
adopt it (`ObjectCollision`, phase `crds`; it is the only colliding object).
Deleting that CRD unblocks the install, but it starts the cascade above. The
procedure that keeps running workloads:

1. Delete the Subscription, the CSV and the OperatorGroup. The operand and
   the workloads keep running.
2. Remove the ownerReferences from the operator-created CRDs (the loop above).
3. Back up the `cluster` CR, then delete it.
4. Delete `leaderworkersetoperators.operator.openshift.io`.
5. Create the `ClusterExtension` (keep the existing namespace; pin the same
   version and channel the Subscription used) and wait for `Installed`.
6. Restore the `cluster` CR.

## Suggested operator changes

- Stop setting an ownerReference from the `cluster` CR on the workload CRDs.
  Deleting the operand would then leave user workloads and their CRDs in
  place, which also removes the hazard on OLMv1 uninstall and migration.
- Supporting the `AllNamespaces` install mode would remove the need for
  `watchNamespace`, which OLMv1 treats as the default.
