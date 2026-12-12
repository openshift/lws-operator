# LeaderWorkerSet Operator

The LeaderWorkerSet Operator provides the ability to deploy a
[LWS](https://github.com/openshift/kubernetes-sigs-lws) in OpenShift.

## Releases

| lws version      | lws upstream | ocp version | k8s version | golang |
|------------------|--------------|-------------|-------------|--------|
| 1.0.0            | 0.7.0        | 4.18-5.0    | 1.33        | 1.24   |
| 1.1.0            | 0.10.0       | 4.19-5.0    | 1.36        | 1.26   |
| 1.2.0            | 1.0.0        | 4.19-5.1    | 1.37        | 1.26   |
| 1.3.0 (upcoming) | 1.1.0        | 4.19-5.2    | 1.37        | 1.26   |

## Deploy the Operator

### Prerequisites

cert-manager is installed:

```sh
VERSION=v1.17.0
oc apply -f https://github.com/cert-manager/cert-manager/releases/download/$VERSION/cert-manager.yaml
oc -n cert-manager wait --for condition=ready pod -l app.kubernetes.io/instance=cert-manager --timeout=2m
```

### Quick Development

1. Build and push the operator image to a registry:
   ```sh
   export QUAY_USER=${your_quay_user_id}
   export IMAGE_TAG=${your_image_tag}
   podman build -t quay.io/${QUAY_USER}/lws-operator:${IMAGE_TAG} .
   podman login quay.io -u ${QUAY_USER}
   podman push quay.io/${QUAY_USER}/lws-operator:${IMAGE_TAG}
   ```

2. Update the image spec under `.spec.template.spec.containers[0].image` field in the `deploy/05_deployment.yaml` Deployment to point to the newly built image

3. Apply the manifests from `deploy` directory:
   ```sh
   oc apply -f deploy/
   ```

### OperatorHub install with custom index image

This process refers to building the operator in a way that it can be installed locally via the OperatorHub with a custom index image

1. Build and push the operator image to a registry:
   ```sh
   export QUAY_USER=${your_quay_user_id}
   export IMAGE_TAG=${your_image_tag}
   podman build -t quay.io/${QUAY_USER}/lws-operator:${IMAGE_TAG} .
   podman login quay.io -u ${QUAY_USER}
   podman push quay.io/${QUAY_USER}/lws-operator:${IMAGE_TAG}
   ```

2. Update the `.spec.install.spec.deployments[0].spec.template.spec.containers[0].image` field in the LWS CSV under `manifests/lws-operator.clusterserviceversion.yaml` to point to the newly built image.

3. Build and push the metadata image to a registry (e.g. https://quay.io):
   ```sh
   podman build -t quay.io/${QUAY_USER}/lws-operator-bundle:${IMAGE_TAG} -f bundle.Dockerfile .
   podman push quay.io/${QUAY_USER}/lws-operator-bundle:${IMAGE_TAG}
   ```

4. Build and push image index for operator-registry (pull and build https://github.com/operator-framework/operator-registry/ to get the `opm` binary)
   ```sh
   opm index add --bundles quay.io/${QUAY_USER}/lws-operator-bundle:${IMAGE_TAG} --tag quay.io/${QUAY_USER}/lws-operator-index:${IMAGE_TAG}
   podman push quay.io/${QUAY_USER}/lws-operator-index:${IMAGE_TAG}
   ```

   Don't forget to increase the number of open files, .e.g. `ulimit -n 100000` in case the current limit is insufficient.

5. Create and apply catalogsource manifest (notice to change <<QUAY_USER>> and <<IMAGE_TAG>> to your own values)::
   ```yaml
   apiVersion: operators.coreos.com/v1alpha1
   kind: CatalogSource
   metadata:
     name: lws-operator
     namespace: openshift-marketplace
   spec:
     sourceType: grpc
     image: quay.io/<<QUAY_USER>>/lws-operator-index:<<IMAGE_TAG>>
   ```

6. Create `openshift-lws-operator` namespace:
   ```
   $ oc create ns openshift-lws-operator
   ```

7. Open the console Operators -> OperatorHub, search for  `Leader Worker Set` and install the operator

8. Create CR for the LeaderWorkerSet Operator in the console:
```yaml
apiVersion: operator.openshift.io/v1
kind: LeaderWorkerSetOperator
metadata:
  name: cluster
  namespace: openshift-lws-operator
spec:
  managementState: Managed
  logLevel: Normal
  operatorLogLevel: Normal
```

## Sample CR

A sample CR definition looks like below (the operator expects `cluster` CR under `openshift-lws-operator` namespace):

```yaml
apiVersion: operator.openshift.io/v1
kind: LeaderWorkerSetOperator
metadata:
  name: cluster
  namespace: openshift-lws-operator
spec:
  managementState: Managed
  logLevel: Normal
  operatorLogLevel: Normal
```

### Infrastructure node placement

To schedule `lws-controller-manager` pods on infrastructure nodes, set `spec.nodePlacement` on the `LeaderWorkerSetOperator` CR. This applies only to the operand deployment, not the OLM operator pod (configure that via Subscription `spec.config`).

Verify your cluster topology before applying this example. The sample below targets `node-role.kubernetes.io/infra`, which requires nodes with that role. On Single Node OpenShift (SNO), compact three-node, or other topologies without dedicated infrastructure nodes, that label may be absent and the operand can remain unschedulable until `nodePlacement` is removed or updated with labels and tolerations that match your cluster. See the [OpenShift documentation on node roles](https://docs.openshift.com/container-platform/latest/nodes/nodes-nodes-managing.html) for details.

Inspect the field with:

```sh
oc explain leaderworkersetoperators.operator.openshift.io.spec.nodePlacement
```

Sample CR with infra node placement:

```yaml
apiVersion: operator.openshift.io/v1
kind: LeaderWorkerSetOperator
metadata:
  name: cluster
spec:
  managementState: Managed
  logLevel: Normal
  operatorLogLevel: Normal
  nodePlacement:
    nodeSelector:
      node-role.kubernetes.io/infra: ""
    tolerations:
      - key: node-role.kubernetes.io/infra
        operator: Exists
        effect: NoSchedule
```

## E2E Test
Set kubeconfig to point to a OCP cluster

Set OPERATOR_IMAGE to point to your operator image

Set RELATED_IMAGE_OPERAND_IMAGE to point to your lws image you want to test

[Optional] Set ARTIFACT_DIR to /path/to/dir for junit_report.xml

Run operator e2e test
```sh
make test-e2e
```
Run operand e2e test
```sh
make test-e2e-operand
```

### Workload-Aware Scheduling e2e (OCP 5.1 Tech Preview)

Runs the upstream `WorkloadAwareScheduling`-labeled gang scheduling tests (cloned from `operand-git-ref`) against an OpenShift 5.1 Tech Preview cluster:
```sh
export KUBECONFIG=/path/to/tp-5.1.kubeconfig
export OPERATOR_IMAGE=<operator-image>
export RELATED_IMAGE_OPERAND_IMAGE=<operand-image>
make test-e2e-operand-was
```

Prerequisites on the cluster:
- OCP 5.1 with the Tech Preview feature set enabled (`oc patch featuregate cluster --type=merge -p '{"spec":{"featureSet":"TechPreviewNoUpgrade"}}'`); this enables `GenericWorkload`, and the kube-apiserver operator then serves `scheduling.k8s.io/v1beta1` (verified via `oc get --raw=/apis/scheduling.k8s.io/v1beta1`)
- `kube-scheduler` and control plane static pods with the `GenericWorkload` feature gate (handled automatically by the Tech Preview feature set)
- cluster-admin credentials (the tests create namespaces and patch node status to advertise a fake extended resource in one test)
- Pull access to `docker.io/nginxinc/nginx-unprivileged:1.27` for the test pods (mirror it for disconnected clusters)

The operator detects the WAS APIs via discovery and enables `featureGates.WorkloadAwareScheduling` and `gangSchedulingManagement.schedulerProvider: kubernetes` in the operand config automatically; the e2e run validates the full chain. The upstream suite requires `SCHEDULER_PROVIDER=kubernetes` and fails fast in `BeforeSuite` if the APIs are not served. Do not run this against production or shared clusters.
