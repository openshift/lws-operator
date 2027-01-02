package operator

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	fakediscovery "k8s.io/client-go/discovery/fake"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
	"k8s.io/utils/clock"

	"sigs.k8s.io/yaml"

	"github.com/openshift/library-go/pkg/operator/events"
	"github.com/openshift/library-go/pkg/operator/resource/resourceapply"
	"github.com/openshift/lws-operator/pkg/operator/operatorclient"
)

func TestManageNetworkPolicyOperandAllow(t *testing.T) {
	ctx := context.Background()
	kubeClient := fake.NewSimpleClientset()
	recorder := events.NewInMemoryRecorder("test", clock.RealClock{})

	reconciler := &TargetConfigReconciler{
		kubeClient:    kubeClient,
		eventRecorder: recorder,
		namespace:     "openshift-lws-operator",
		resourceCache: resourceapply.NewResourceCache(),
	}

	ownerReference := metav1.OwnerReference{
		APIVersion: "operator.openshift.io/v1",
		Kind:       "LeaderWorkerSetOperator",
		Name:       operatorclient.OperatorConfigName,
		UID:        "test-uid",
	}

	_, _, err := reconciler.manageNetworkPolicyOperandAllow(ctx, ownerReference)
	if err != nil {
		t.Fatalf("failed to apply network policy: %v", err)
	}
}

func TestManageClusterRoleMetadataWriter(t *testing.T) {
	ctx := context.Background()
	kubeClient := fake.NewSimpleClientset()
	recorder := events.NewInMemoryRecorder("test", clock.RealClock{})

	reconciler := &TargetConfigReconciler{
		kubeClient:    kubeClient,
		eventRecorder: recorder,
		namespace:     "openshift-lws-operator",
		resourceCache: resourceapply.NewResourceCache(),
	}

	ownerReference := metav1.OwnerReference{
		APIVersion: "operator.openshift.io/v1",
		Kind:       "LeaderWorkerSetOperator",
		Name:       operatorclient.OperatorConfigName,
		UID:        "test-uid",
	}

	_, _, err := reconciler.manageClusterRoleMetadataWriter(ctx, ownerReference)
	if err != nil {
		t.Fatalf("failed to apply lws-metadata-writer cluster role: %v", err)
	}
}

func TestManageClusterRoleBindingMetadataWriter(t *testing.T) {
	ctx := context.Background()
	kubeClient := fake.NewSimpleClientset()
	recorder := events.NewInMemoryRecorder("test", clock.RealClock{})

	reconciler := &TargetConfigReconciler{
		kubeClient:    kubeClient,
		eventRecorder: recorder,
		namespace:     "openshift-lws-operator",
		resourceCache: resourceapply.NewResourceCache(),
	}

	ownerReference := metav1.OwnerReference{
		APIVersion: "operator.openshift.io/v1",
		Kind:       "LeaderWorkerSetOperator",
		Name:       operatorclient.OperatorConfigName,
		UID:        "test-uid",
	}

	_, _, err := reconciler.manageClusterRoleBindingMetadataWriter(ctx, ownerReference)
	if err != nil {
		t.Fatalf("failed to apply lws-metadata-writer cluster role binding: %v", err)
	}
}

func TestManageValidatingAdmissionPolicy(t *testing.T) {
	ctx := context.Background()
	kubeClient := fake.NewSimpleClientset()
	recorder := events.NewInMemoryRecorder("test", clock.RealClock{})

	reconciler := &TargetConfigReconciler{
		kubeClient:    kubeClient,
		eventRecorder: recorder,
		namespace:     "openshift-lws-operator",
		resourceCache: resourceapply.NewResourceCache(),
	}

	ownerReference := metav1.OwnerReference{
		APIVersion: "operator.openshift.io/v1",
		Kind:       "LeaderWorkerSetOperator",
		Name:       operatorclient.OperatorConfigName,
		UID:        "test-uid",
	}

	_, _, err := reconciler.manageValidatingAdmissionPolicy(ctx, ownerReference)
	if err != nil {
		t.Fatalf("failed to apply lws-metadata-protection validating admission policy: %v", err)
	}
}

func TestManageValidatingAdmissionPolicyBinding(t *testing.T) {
	ctx := context.Background()
	kubeClient := fake.NewSimpleClientset()
	recorder := events.NewInMemoryRecorder("test", clock.RealClock{})

	reconciler := &TargetConfigReconciler{
		kubeClient:    kubeClient,
		eventRecorder: recorder,
		namespace:     "openshift-lws-operator",
		resourceCache: resourceapply.NewResourceCache(),
	}

	ownerReference := metav1.OwnerReference{
		APIVersion: "operator.openshift.io/v1",
		Kind:       "LeaderWorkerSetOperator",
		Name:       operatorclient.OperatorConfigName,
		UID:        "test-uid",
	}

	_, _, err := reconciler.manageValidatingAdmissionPolicyBinding(ctx, ownerReference)
	if err != nil {
		t.Fatalf("failed to apply lws-metadata-protection validating admission policy binding: %v", err)
	}
}

func testWASDiscoveryClient(withWorkloads, withPodGroups bool) *fakediscovery.FakeDiscovery {
	resources := []metav1.APIResource{}
	if withWorkloads {
		resources = append(resources, metav1.APIResource{Name: "workloads", Kind: "Workload"})
	}
	if withPodGroups {
		resources = append(resources, metav1.APIResource{Name: "podgroups", Kind: "PodGroup"})
	}
	fakeDiscovery := &fakediscovery.FakeDiscovery{
		Fake: &clienttesting.Fake{},
	}
	if len(resources) > 0 {
		fakeDiscovery.Resources = []*metav1.APIResourceList{
			{GroupVersion: "scheduling.k8s.io/v1beta1", APIResources: resources},
		}
	}
	return fakeDiscovery
}

func readConfigMapConfig(t *testing.T, configMap *corev1.ConfigMap) map[string]interface{} {
	t.Helper()
	config := map[string]interface{}{}
	if err := yaml.Unmarshal([]byte(configMap.Data["controller_manager_config.yaml"]), &config); err != nil {
		t.Fatalf("failed to unmarshal controller_manager_config.yaml: %v", err)
	}
	return config
}

func TestManageConfigmapWithoutWorkloadAwareSchedulingAPIs(t *testing.T) {
	ctx := context.Background()
	kubeClient := fake.NewSimpleClientset()
	recorder := events.NewInMemoryRecorder("test", clock.RealClock{})

	reconciler := &TargetConfigReconciler{
		kubeClient:      kubeClient,
		discoveryClient: testWASDiscoveryClient(false, false),
		eventRecorder:   recorder,
		namespace:       "openshift-lws-operator",
		resourceCache:   resourceapply.NewResourceCache(),
	}

	ownerReference := metav1.OwnerReference{
		APIVersion: "operator.openshift.io/v1",
		Kind:       "LeaderWorkerSetOperator",
		Name:       operatorclient.OperatorConfigName,
		UID:        "test-uid",
	}

	configMap, _, err := reconciler.manageConfigmap(ctx, ownerReference)
	if err != nil {
		t.Fatalf("failed to apply configmap: %v", err)
	}

	config := readConfigMapConfig(t, configMap)
	if _, ok := config["featureGates"]; ok {
		t.Errorf("expected no featureGates in controller_manager_config.yaml when WAS APIs are absent, got: %v", config["featureGates"])
	}
	if _, ok := config["gangSchedulingManagement"]; ok {
		t.Errorf("expected no gangSchedulingManagement in controller_manager_config.yaml when WAS APIs are absent, got: %v", config["gangSchedulingManagement"])
	}
}

func TestManageConfigmapWithPartialWorkloadAwareSchedulingAPIs(t *testing.T) {
	ctx := context.Background()
	kubeClient := fake.NewSimpleClientset()
	recorder := events.NewInMemoryRecorder("test", clock.RealClock{})

	reconciler := &TargetConfigReconciler{
		kubeClient:      kubeClient,
		discoveryClient: testWASDiscoveryClient(true, false),
		eventRecorder:   recorder,
		namespace:       "openshift-lws-operator",
		resourceCache:   resourceapply.NewResourceCache(),
	}

	ownerReference := metav1.OwnerReference{
		APIVersion: "operator.openshift.io/v1",
		Kind:       "LeaderWorkerSetOperator",
		Name:       operatorclient.OperatorConfigName,
		UID:        "test-uid",
	}

	configMap, _, err := reconciler.manageConfigmap(ctx, ownerReference)
	if err != nil {
		t.Fatalf("failed to apply configmap: %v", err)
	}

	config := readConfigMapConfig(t, configMap)
	if _, ok := config["featureGates"]; ok {
		t.Errorf("expected no featureGates in controller_manager_config.yaml when only some WAS APIs are present, got: %v", config["featureGates"])
	}
}

func TestManageConfigmapWithWorkloadAwareSchedulingAPIs(t *testing.T) {
	ctx := context.Background()
	kubeClient := fake.NewSimpleClientset()
	recorder := events.NewInMemoryRecorder("test", clock.RealClock{})

	reconciler := &TargetConfigReconciler{
		kubeClient:      kubeClient,
		discoveryClient: testWASDiscoveryClient(true, true),
		eventRecorder:   recorder,
		namespace:       "openshift-lws-operator",
		resourceCache:   resourceapply.NewResourceCache(),
	}

	ownerReference := metav1.OwnerReference{
		APIVersion: "operator.openshift.io/v1",
		Kind:       "LeaderWorkerSetOperator",
		Name:       operatorclient.OperatorConfigName,
		UID:        "test-uid",
	}

	configMap, _, err := reconciler.manageConfigmap(ctx, ownerReference)
	if err != nil {
		t.Fatalf("failed to apply configmap: %v", err)
	}

	config := readConfigMapConfig(t, configMap)
	featureGates, ok := config["featureGates"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected featureGates to be a map, got: %v", config["featureGates"])
	}
	if enabled, ok := featureGates["WorkloadAwareScheduling"].(bool); !ok || !enabled {
		t.Errorf("expected featureGates.WorkloadAwareScheduling to be true, got: %v", featureGates["WorkloadAwareScheduling"])
	}
	gangSchedulingManagement, ok := config["gangSchedulingManagement"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected gangSchedulingManagement to be a map, got: %v", config["gangSchedulingManagement"])
	}
	if provider, ok := gangSchedulingManagement["schedulerProvider"].(string); !ok || provider != "kubernetes" {
		t.Errorf("expected gangSchedulingManagement.schedulerProvider to be %q, got: %v", "kubernetes", gangSchedulingManagement["schedulerProvider"])
	}
	// settings from the base configuration must be preserved
	if kind, ok := config["kind"].(string); !ok || kind != "Configuration" {
		t.Errorf("expected kind to be preserved as %q, got: %v", "Configuration", config["kind"])
	}
	if internalCertManagement, ok := config["internalCertManagement"].(map[string]interface{}); !ok {
		t.Errorf("expected internalCertManagement to be preserved, got: %v", config["internalCertManagement"])
	} else if enable, ok := internalCertManagement["enable"].(bool); !ok || enable {
		t.Errorf("expected internalCertManagement.enable to be false, got: %v", internalCertManagement["enable"])
	}
}

func TestIsResourceRegisteredServiceMonitor(t *testing.T) {
	serviceMonitorGVK := schema.GroupVersionKind{
		Group:   "monitoring.coreos.com",
		Version: "v1",
		Kind:    "ServiceMonitor",
	}

	t.Run("not registered on cluster without prometheus operator", func(t *testing.T) {
		kubeClient := fake.NewSimpleClientset()
		found, err := isResourceRegistered(kubeClient.Discovery(), serviceMonitorGVK)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if found {
			t.Error("expected ServiceMonitor not to be registered")
		}
	})

	t.Run("registered when monitoring.coreos.com/v1 ServiceMonitor exists", func(t *testing.T) {
		kubeClient := fake.NewSimpleClientset()
		fakeDiscovery := kubeClient.Discovery().(*fakediscovery.FakeDiscovery)
		fakeDiscovery.Resources = []*metav1.APIResourceList{
			{
				GroupVersion: "monitoring.coreos.com/v1",
				APIResources: []metav1.APIResource{
					{Name: "servicemonitors", Kind: "ServiceMonitor"},
				},
			},
		}
		found, err := isResourceRegistered(kubeClient.Discovery(), serviceMonitorGVK)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !found {
			t.Error("expected ServiceMonitor to be registered")
		}
	})
}
