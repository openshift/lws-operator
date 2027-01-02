package operator

import (
	"context"
	"fmt"
	"strings"
	"time"

	"sigs.k8s.io/yaml"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apiextensionv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apiextclientv1 "k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	appsv1lister "k8s.io/client-go/listers/apps/v1"
	v1 "k8s.io/client-go/listers/core/v1"
	"k8s.io/klog/v2"
	"k8s.io/utils/ptr"

	operatorv1 "github.com/openshift/api/operator/v1"
	"github.com/openshift/library-go/pkg/controller/factory"
	"github.com/openshift/library-go/pkg/operator/events"
	"github.com/openshift/library-go/pkg/operator/resource/resourceapply"
	"github.com/openshift/library-go/pkg/operator/resource/resourcemerge"
	"github.com/openshift/library-go/pkg/operator/resource/resourceread"
	"github.com/openshift/library-go/pkg/operator/v1helpers"

	"github.com/openshift/lws-operator/bindata"
	leaderworkersetapiv1 "github.com/openshift/lws-operator/pkg/apis/leaderworkersetoperator/v1"
	leaderworkersetoperatorv1clientset "github.com/openshift/lws-operator/pkg/generated/clientset/versioned/typed/leaderworkersetoperator/v1"
	operatorclientinformers "github.com/openshift/lws-operator/pkg/generated/informers/externalversions/leaderworkersetoperator/v1"
	"github.com/openshift/lws-operator/pkg/operator/operatorclient"
)

const (
	MetricsCertificateSecretName  = "metrics-server-cert"
	WebhookCertificateSecretName  = "webhook-server-cert"
	WebhookCertificateName        = "lws-serving-cert"
	CertManagerInjectCaAnnotation = "cert-manager.io/inject-ca-from"
	// PrometheusClientCertsPath is a mounted secret in the openshift-monitoring prometheus
	PrometheusClientCertsPath = "/etc/prometheus/secrets/metrics-client-certs/"

	// WorkloadAwareSchedulingFeatureGate is the LWS feature gate that enables spec.scheduling support.
	WorkloadAwareSchedulingFeatureGate = "WorkloadAwareScheduling"
	// KubernetesSchedulerProvider is the gang scheduling provider that uses the native scheduling.k8s.io PodGroup/Workload APIs.
	KubernetesSchedulerProvider = "kubernetes"
)

type TargetConfigReconciler struct {
	targetImage                   string
	operatorClient                leaderworkersetoperatorv1clientset.LeaderWorkerSetOperatorInterface
	dynamicClient                 dynamic.Interface
	discoveryClient               discovery.DiscoveryInterface
	leaderWorkerSetOperatorClient *operatorclient.LeaderWorkerSetClient
	kubeClient                    kubernetes.Interface
	apiextensionClient            *apiextclientv1.Clientset
	eventRecorder                 events.Recorder
	kubeInformersForNamespaces    v1helpers.KubeInformersForNamespaces
	secretLister                  v1.SecretLister
	deploymentsLister             appsv1lister.DeploymentLister
	namespace                     string
	resourceCache                 resourceapply.ResourceCache
}

func NewTargetConfigReconciler(
	targetImage string,
	namespace string,
	operatorConfigClient leaderworkersetoperatorv1clientset.LeaderWorkerSetOperatorInterface,
	operatorClientInformer operatorclientinformers.LeaderWorkerSetOperatorInformer,
	kubeInformersForNamespaces v1helpers.KubeInformersForNamespaces,
	leaderWorkerSetOperatorClient *operatorclient.LeaderWorkerSetClient,
	dynamicClient dynamic.Interface,
	discoveryClient discovery.DiscoveryInterface,
	kubeClient kubernetes.Interface,
	apiExtensionClient *apiextclientv1.Clientset,
	eventRecorder events.Recorder,
) factory.Controller {
	c := &TargetConfigReconciler{
		operatorClient:                operatorConfigClient,
		dynamicClient:                 dynamicClient,
		leaderWorkerSetOperatorClient: leaderWorkerSetOperatorClient,
		kubeClient:                    kubeClient,
		discoveryClient:               discoveryClient,
		apiextensionClient:            apiExtensionClient,
		eventRecorder:                 eventRecorder,
		kubeInformersForNamespaces:    kubeInformersForNamespaces,
		secretLister:                  kubeInformersForNamespaces.SecretLister(),
		deploymentsLister:             kubeInformersForNamespaces.InformersFor(namespace).Apps().V1().Deployments().Lister(),
		targetImage:                   targetImage,
		namespace:                     namespace,
		resourceCache:                 resourceapply.NewResourceCache(),
	}

	return factory.New().WithInformers(
		// for the operator changes
		operatorClientInformer.Informer(),
		// for the deployment and its configmap and secret
		kubeInformersForNamespaces.InformersFor(namespace).Apps().V1().Deployments().Informer(),
		kubeInformersForNamespaces.InformersFor(namespace).Core().V1().ConfigMaps().Informer(),
		kubeInformersForNamespaces.InformersFor(namespace).Core().V1().Secrets().Informer(),
		// for operand network policies - watch for deletion/modification
		kubeInformersForNamespaces.InformersFor(namespace).Networking().V1().NetworkPolicies().Informer(),
	).ResyncEvery(time.Minute*5).
		WithSync(c.sync).
		WithSyncDegradedOnError(leaderWorkerSetOperatorClient).
		ToController("TargetConfigController", eventRecorder)
}

func (c *TargetConfigReconciler) sync(ctx context.Context, syncCtx factory.SyncContext) error {
	spec, _, _, err := c.leaderWorkerSetOperatorClient.GetOperatorState()
	if err != nil {
		return err
	}
	if spec.ManagementState != "" && spec.ManagementState != operatorv1.Managed {
		return nil
	}
	{
		deployment, getDeploymentErr := c.deploymentsLister.Deployments(c.namespace).Get(operandName)
		_, _, err := v1helpers.UpdateStatus(ctx, c.leaderWorkerSetOperatorClient, v1helpers.UpdateConditionFn(constructAvailableCondition(getDeploymentErr, deployment)))
		if err != nil {
			return fmt.Errorf("failed to update status condition: %w", err)
		}
	}
	found, err := isResourceRegistered(c.discoveryClient, schema.GroupVersionKind{
		Group:   "cert-manager.io",
		Version: "v1",
		Kind:    "Issuer",
	})
	if err != nil {
		return fmt.Errorf("unable to check cert-manager is installed: %w", err)
	}
	if !found {
		_, _, err = v1helpers.UpdateStatus(ctx, c.leaderWorkerSetOperatorClient, v1helpers.UpdateConditionFn(operatorv1.OperatorCondition{
			Type:    operatorv1.OperatorStatusTypeDegraded,
			Status:  operatorv1.ConditionTrue,
			Reason:  "MissingDependency",
			Message: "please make sure that cert-manager is installed on your cluster",
		}))
		if err != nil {
			return fmt.Errorf("failed to update status for cert-manager operator: %w", err)
		}
		return fmt.Errorf("please make sure that cert-manager is installed on your cluster")
	}

	leaderWorkerSetOperator, err := c.operatorClient.Get(ctx, operatorclient.OperatorConfigName, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("unable to get operator configuration %s/%s: %w", c.namespace, operatorclient.OperatorConfigName, err)
	}

	ownerReference := metav1.OwnerReference{
		APIVersion: "operator.openshift.io/v1",
		Kind:       "LeaderWorkerSetOperator",
		Name:       leaderWorkerSetOperator.Name,
		UID:        leaderWorkerSetOperator.UID,
	}

	serviceMonitorRegistered, err := isResourceRegistered(c.discoveryClient, schema.GroupVersionKind{
		Group:   "monitoring.coreos.com",
		Version: "v1",
		Kind:    "ServiceMonitor",
	})
	if err != nil {
		return fmt.Errorf("unable to check if ServiceMonitor is registered: %w", err)
	}

	specAnnotations := make(map[string]string)

	_, _, err = c.manageClusterRoleManager(ctx, ownerReference)
	if err != nil {
		return err
	}

	_, _, err = c.manageClusterRoleMetrics(ctx, ownerReference)
	if err != nil {
		return err
	}

	_, _, err = c.manageClusterRoleProxy(ctx, ownerReference)
	if err != nil {
		return err
	}

	_, _, err = c.manageClusterRoleBindingManager(ctx, ownerReference)
	if err != nil {
		return err
	}

	_, _, err = c.manageClusterRoleBindingMetrics(ctx, ownerReference)
	if err != nil {
		return err
	}

	_, _, err = c.manageClusterRoleBindingProxy(ctx, ownerReference)
	if err != nil {
		return err
	}

	_, _, err = c.manageClusterRoleMetadataWriter(ctx, ownerReference)
	if err != nil {
		return err
	}

	_, _, err = c.manageClusterRoleBindingMetadataWriter(ctx, ownerReference)
	if err != nil {
		return err
	}

	_, _, err = c.manageRole(ctx, ownerReference)
	if err != nil {
		return err
	}

	if serviceMonitorRegistered {
		_, _, err = c.manageRoleMonitoring(ctx, ownerReference)
		if err != nil {
			return err
		}
	} else {
		klog.V(4).Infof("ServiceMonitor CRD (monitoring.coreos.com/v1) is not registered on the cluster, skipping Prometheus monitoring Role")
	}

	_, _, err = c.manageRoleBinding(ctx, ownerReference)
	if err != nil {
		return err
	}

	if serviceMonitorRegistered {
		_, _, err = c.manageRoleBindingMonitoring(ctx, ownerReference)
		if err != nil {
			return err
		}
	}

	_, _, err = c.manageServiceWebhook(ctx, ownerReference)
	if err != nil {
		return err
	}

	_, _, err = c.manageIssuerCR(ctx, ownerReference)
	if err != nil {
		return err
	}

	_, _, err = c.manageCertificateWebhookCR(ctx, ownerReference)
	if err != nil {
		return err
	}

	webhookSecret, _, err := c.checkSecretReady(WebhookCertificateSecretName)
	if err != nil {
		return err
	}
	specAnnotations["secrets/"+webhookSecret.Name] = webhookSecret.ResourceVersion

	_, _, err = c.manageCertificateMetricsCR(ctx, ownerReference)
	if err != nil {
		return err
	}

	metricsSecret, _, err := c.checkSecretReady(MetricsCertificateSecretName)
	if err != nil {
		return err
	}
	specAnnotations["secrets/"+metricsSecret.Name] = metricsSecret.ResourceVersion

	configMap, _, err := c.manageConfigmap(ctx, ownerReference)
	if err != nil {
		return err
	}
	specAnnotations["configmaps/"+configMap.Name] = configMap.ResourceVersion

	_, _, err = c.manageCustomResourceDefinition(ctx, ownerReference)
	if err != nil {
		return err
	}

	_, _, err = c.manageServiceAccount(ctx, ownerReference)
	if err != nil {
		return err
	}

	_, _, err = c.manageServiceController(ctx, ownerReference)
	if err != nil {
		return err
	}

	_, _, err = c.manageMutatingWebhook(ctx, ownerReference)
	if err != nil {
		return err
	}

	_, _, err = c.manageValidatingWebhook(ctx, ownerReference)
	if err != nil {
		return err
	}

	_, _, err = c.manageValidatingAdmissionPolicy(ctx, ownerReference)
	if err != nil {
		return err
	}

	_, _, err = c.manageValidatingAdmissionPolicyBinding(ctx, ownerReference)
	if err != nil {
		return err
	}

	if serviceMonitorRegistered {
		_, _, err = c.manageServiceMonitor(ctx, ownerReference)
		if err != nil {
			return err
		}
	}

	// Apply operand NetworkPolicy
	_, _, err = c.manageNetworkPolicyOperandAllow(ctx, ownerReference)
	if err != nil {
		return err
	}

	deployment, _, err := c.manageDeployments(ctx, leaderWorkerSetOperator, ownerReference, specAnnotations)
	if err != nil {
		return err
	}

	_, _, err = v1helpers.UpdateStatus(ctx, c.leaderWorkerSetOperatorClient, func(status *operatorv1.OperatorStatus) error {
		resourcemerge.SetDeploymentGeneration(&status.Generations, deployment)
		status.ReadyReplicas = deployment.Status.AvailableReplicas
		return nil
	}, v1helpers.UpdateConditionFn(constructAvailableCondition(nil, deployment)),
		v1helpers.UpdateConditionFn(operatorv1.OperatorCondition{
			Type:   operatorv1.OperatorStatusTypeDegraded,
			Status: operatorv1.ConditionFalse,
			Reason: "AsExpected",
		}))

	return err
}

func (c *TargetConfigReconciler) manageConfigmap(ctx context.Context, ownerReference metav1.OwnerReference) (*corev1.ConfigMap, bool, error) {
	configData := bindata.MustAsset("assets/lws-controller-config/config.yaml")

	// Enable native Workload-Aware Scheduling (gang scheduling) only when the cluster serves the
	// scheduling.k8s.io/v1beta1 PodGroup and Workload APIs. Those APIs are only available on clusters
	// with the WorkloadAwareScheduling feature enabled (e.g. OpenShift 5.1 Tech Preview), so this also
	// gates the feature to supported clusters. Both settings are required; without schedulerProvider
	// the operand's webhook rejects spec.scheduling.
	wasEnabled, err := c.workloadAwareSchedulingAPIsRegistered()
	if err != nil {
		return nil, false, fmt.Errorf("unable to determine whether the workload aware scheduling APIs are registered: %w", err)
	}
	if wasEnabled {
		configData, err = withWorkloadAwareSchedulingConfig(configData)
		if err != nil {
			return nil, false, fmt.Errorf("unable to render the workload aware scheduling configuration: %w", err)
		}
	}

	required := resourceread.ReadConfigMapV1OrDie(bindata.MustAsset("assets/lws-controller/configmap.yaml"))
	required.Namespace = c.namespace
	required.OwnerReferences = []metav1.OwnerReference{
		ownerReference,
	}
	required.Data = map[string]string{
		"controller_manager_config.yaml": string(configData),
	}

	return resourceapply.ApplyConfigMap(ctx, c.kubeClient.CoreV1(), c.eventRecorder, required)
}

// workloadAwareSchedulingAPIsRegistered reports whether the scheduling.k8s.io/v1beta1 Workload and PodGroup
// APIs, which back native Workload-Aware Scheduling, are served by the API server.
func (c *TargetConfigReconciler) workloadAwareSchedulingAPIsRegistered() (bool, error) {
	for _, kind := range []string{"Workload", "PodGroup"} {
		found, err := isResourceRegistered(c.discoveryClient, schema.GroupVersionKind{
			Group:   "scheduling.k8s.io",
			Version: "v1beta1",
			Kind:    kind,
		})
		if err != nil {
			return false, err
		}
		if !found {
			return false, nil
		}
	}
	return true, nil
}

// withWorkloadAwareSchedulingConfig returns the controller_manager_config.yaml contents with native
// Workload-Aware Scheduling enabled. Other settings from the base configuration are preserved.
func withWorkloadAwareSchedulingConfig(configData []byte) ([]byte, error) {
	config := map[string]interface{}{}
	if err := yaml.Unmarshal(configData, &config); err != nil {
		return nil, err
	}
	config["featureGates"] = map[string]interface{}{
		WorkloadAwareSchedulingFeatureGate: true,
	}
	config["gangSchedulingManagement"] = map[string]interface{}{
		"schedulerProvider": KubernetesSchedulerProvider,
	}
	return yaml.Marshal(config)
}

func (c *TargetConfigReconciler) checkSecretReady(secretName string) (*corev1.Secret, bool, error) {
	secret, err := c.secretLister.Secrets(c.namespace).Get(secretName)
	// secret should be generated by the cert manager
	if err != nil {
		return nil, false, err
	}
	if len(secret.Data["tls.crt"]) == 0 || len(secret.Data["tls.key"]) == 0 {
		return nil, false, fmt.Errorf("%s secret is not initialized", secret.Name)
	}
	return secret, false, nil
}

func (c *TargetConfigReconciler) manageRole(ctx context.Context, ownerReference metav1.OwnerReference) (*rbacv1.Role, bool, error) {
	required := resourceread.ReadRoleV1OrDie(bindata.MustAsset("assets/lws-controller-generated/rbac.authorization.k8s.io_v1_role_lws-leader-election-role.yaml"))
	required.Namespace = c.namespace
	required.OwnerReferences = []metav1.OwnerReference{
		ownerReference,
	}

	return resourceapply.ApplyRole(ctx, c.kubeClient.RbacV1(), c.eventRecorder, required)
}

func (c *TargetConfigReconciler) manageRoleMonitoring(ctx context.Context, ownerReference metav1.OwnerReference) (*rbacv1.Role, bool, error) {
	required := resourceread.ReadRoleV1OrDie(bindata.MustAsset("assets/lws-controller-generated/rbac.authorization.k8s.io_v1_role_lws-prometheus-k8s.yaml"))
	required.Namespace = c.namespace
	required.OwnerReferences = []metav1.OwnerReference{
		ownerReference,
	}

	return resourceapply.ApplyRole(ctx, c.kubeClient.RbacV1(), c.eventRecorder, required)
}

func (c *TargetConfigReconciler) manageRoleBinding(ctx context.Context, ownerReference metav1.OwnerReference) (*rbacv1.RoleBinding, bool, error) {
	required := resourceread.ReadRoleBindingV1OrDie(bindata.MustAsset("assets/lws-controller-generated/rbac.authorization.k8s.io_v1_rolebinding_lws-leader-election-rolebinding.yaml"))
	required.Namespace = c.namespace
	required.OwnerReferences = []metav1.OwnerReference{
		ownerReference,
	}

	for i := range required.Subjects {
		required.Subjects[i].Namespace = c.namespace
	}

	return resourceapply.ApplyRoleBinding(ctx, c.kubeClient.RbacV1(), c.eventRecorder, required)
}

func (c *TargetConfigReconciler) manageRoleBindingMonitoring(ctx context.Context, ownerReference metav1.OwnerReference) (*rbacv1.RoleBinding, bool, error) {
	required := resourceread.ReadRoleBindingV1OrDie(bindata.MustAsset("assets/lws-controller-generated/rbac.authorization.k8s.io_v1_rolebinding_lws-prometheus-k8s.yaml"))
	required.Namespace = c.namespace
	required.OwnerReferences = []metav1.OwnerReference{
		ownerReference,
	}

	return resourceapply.ApplyRoleBinding(ctx, c.kubeClient.RbacV1(), c.eventRecorder, required)
}

func (c *TargetConfigReconciler) manageClusterRoleManager(ctx context.Context, ownerReference metav1.OwnerReference) (*rbacv1.ClusterRole, bool, error) {
	required := resourceread.ReadClusterRoleV1OrDie(bindata.MustAsset("assets/lws-controller-generated/rbac.authorization.k8s.io_v1_clusterrole_lws-manager-role.yaml"))
	required.OwnerReferences = []metav1.OwnerReference{
		ownerReference,
	}

	return resourceapply.ApplyClusterRole(ctx, c.kubeClient.RbacV1(), c.eventRecorder, required)
}

func (c *TargetConfigReconciler) manageClusterRoleMetrics(ctx context.Context, ownerReference metav1.OwnerReference) (*rbacv1.ClusterRole, bool, error) {
	required := resourceread.ReadClusterRoleV1OrDie(bindata.MustAsset("assets/lws-controller-generated/rbac.authorization.k8s.io_v1_clusterrole_lws-metrics-reader.yaml"))
	required.OwnerReferences = []metav1.OwnerReference{
		ownerReference,
	}

	return resourceapply.ApplyClusterRole(ctx, c.kubeClient.RbacV1(), c.eventRecorder, required)
}

func (c *TargetConfigReconciler) manageClusterRoleProxy(ctx context.Context, ownerReference metav1.OwnerReference) (*rbacv1.ClusterRole, bool, error) {
	required := resourceread.ReadClusterRoleV1OrDie(bindata.MustAsset("assets/lws-controller-generated/rbac.authorization.k8s.io_v1_clusterrole_lws-proxy-role.yaml"))
	required.OwnerReferences = []metav1.OwnerReference{
		ownerReference,
	}

	return resourceapply.ApplyClusterRole(ctx, c.kubeClient.RbacV1(), c.eventRecorder, required)
}

func (c *TargetConfigReconciler) manageClusterRoleBindingManager(ctx context.Context, ownerReference metav1.OwnerReference) (*rbacv1.ClusterRoleBinding, bool, error) {
	required := resourceread.ReadClusterRoleBindingV1OrDie(bindata.MustAsset("assets/lws-controller-generated/rbac.authorization.k8s.io_v1_clusterrolebinding_lws-manager-rolebinding.yaml"))
	required.OwnerReferences = []metav1.OwnerReference{
		ownerReference,
	}

	for i := range required.Subjects {
		required.Subjects[i].Namespace = c.namespace
	}

	return resourceapply.ApplyClusterRoleBinding(ctx, c.kubeClient.RbacV1(), c.eventRecorder, required)
}

func (c *TargetConfigReconciler) manageClusterRoleBindingMetrics(ctx context.Context, ownerReference metav1.OwnerReference) (*rbacv1.ClusterRoleBinding, bool, error) {
	required := resourceread.ReadClusterRoleBindingV1OrDie(bindata.MustAsset("assets/lws-controller-generated/rbac.authorization.k8s.io_v1_clusterrolebinding_lws-metrics-reader-rolebinding.yaml"))
	required.OwnerReferences = []metav1.OwnerReference{
		ownerReference,
	}

	for i := range required.Subjects {
		required.Subjects[i].Namespace = c.namespace
	}

	return resourceapply.ApplyClusterRoleBinding(ctx, c.kubeClient.RbacV1(), c.eventRecorder, required)
}

func (c *TargetConfigReconciler) manageClusterRoleBindingProxy(ctx context.Context, ownerReference metav1.OwnerReference) (*rbacv1.ClusterRoleBinding, bool, error) {
	required := resourceread.ReadClusterRoleBindingV1OrDie(bindata.MustAsset("assets/lws-controller-generated/rbac.authorization.k8s.io_v1_clusterrolebinding_lws-proxy-rolebinding.yaml"))
	required.OwnerReferences = []metav1.OwnerReference{
		ownerReference,
	}

	for i := range required.Subjects {
		required.Subjects[i].Namespace = c.namespace
	}

	return resourceapply.ApplyClusterRoleBinding(ctx, c.kubeClient.RbacV1(), c.eventRecorder, required)
}

func (c *TargetConfigReconciler) manageClusterRoleMetadataWriter(ctx context.Context, ownerReference metav1.OwnerReference) (*rbacv1.ClusterRole, bool, error) {
	required := resourceread.ReadClusterRoleV1OrDie(bindata.MustAsset("assets/lws-controller-generated/rbac.authorization.k8s.io_v1_clusterrole_lws-metadata-writer.yaml"))
	required.OwnerReferences = []metav1.OwnerReference{
		ownerReference,
	}

	return resourceapply.ApplyClusterRole(ctx, c.kubeClient.RbacV1(), c.eventRecorder, required)
}

func (c *TargetConfigReconciler) manageClusterRoleBindingMetadataWriter(ctx context.Context, ownerReference metav1.OwnerReference) (*rbacv1.ClusterRoleBinding, bool, error) {
	required := resourceread.ReadClusterRoleBindingV1OrDie(bindata.MustAsset("assets/lws-controller-generated/rbac.authorization.k8s.io_v1_clusterrolebinding_lws-metadata-writer.yaml"))
	required.OwnerReferences = []metav1.OwnerReference{
		ownerReference,
	}

	for i := range required.Subjects {
		required.Subjects[i].Namespace = c.namespace
	}

	return resourceapply.ApplyClusterRoleBinding(ctx, c.kubeClient.RbacV1(), c.eventRecorder, required)
}

func (c *TargetConfigReconciler) manageValidatingAdmissionPolicy(ctx context.Context, ownerReference metav1.OwnerReference) (*admissionv1.ValidatingAdmissionPolicy, bool, error) {
	required := resourceread.ReadValidatingAdmissionPolicyV1OrDie(bindata.MustAsset("assets/lws-controller-generated/admissionregistration.k8s.io_v1_validatingadmissionpolicy_lws-metadata-protection.yaml"))
	// ValidatingAdmissionPolicies are cluster-scoped: clear the namespace
	// injected into the asset by the kustomize build.
	required.Namespace = ""
	required.OwnerReferences = []metav1.OwnerReference{
		ownerReference,
	}

	return resourceapply.ApplyValidatingAdmissionPolicyV1(ctx, c.kubeClient.AdmissionregistrationV1(), c.eventRecorder, required, c.resourceCache)
}

func (c *TargetConfigReconciler) manageValidatingAdmissionPolicyBinding(ctx context.Context, ownerReference metav1.OwnerReference) (*admissionv1.ValidatingAdmissionPolicyBinding, bool, error) {
	required := resourceread.ReadValidatingAdmissionPolicyBindingV1OrDie(bindata.MustAsset("assets/lws-controller-generated/admissionregistration.k8s.io_v1_validatingadmissionpolicybinding_lws-metadata-protection.yaml"))
	// ValidatingAdmissionPolicyBindings are cluster-scoped: clear the
	// namespace injected into the asset by the kustomize build.
	required.Namespace = ""
	required.OwnerReferences = []metav1.OwnerReference{
		ownerReference,
	}

	return resourceapply.ApplyValidatingAdmissionPolicyBindingV1(ctx, c.kubeClient.AdmissionregistrationV1(), c.eventRecorder, required, c.resourceCache)
}

func (c *TargetConfigReconciler) manageIssuerCR(ctx context.Context, ownerReference metav1.OwnerReference) (*unstructured.Unstructured, bool, error) {
	gvr := schema.GroupVersionResource{
		Group:    "cert-manager.io",
		Version:  "v1",
		Resource: "issuers",
	}

	issuer, err := resourceread.ReadGenericWithUnstructured(bindata.MustAsset("assets/lws-controller-generated/cert-manager.io_v1_issuer_lws-selfsigned-issuer.yaml"))
	if err != nil {
		return nil, false, err
	}
	issuerAsUnstructured, ok := issuer.(*unstructured.Unstructured)
	if !ok {
		return nil, false, fmt.Errorf("issuer is not an Unstructured")
	}
	issuerAsUnstructured.SetNamespace(c.namespace)
	ownerReferences := issuerAsUnstructured.GetOwnerReferences()
	ownerReferences = append(ownerReferences, ownerReference)
	issuerAsUnstructured.SetOwnerReferences(ownerReferences)

	return resourceapply.ApplyUnstructuredResourceImproved(ctx, c.dynamicClient, c.eventRecorder, issuerAsUnstructured, c.resourceCache, gvr, nil, nil)
}

func (c *TargetConfigReconciler) manageCertificateWebhookCR(ctx context.Context, ownerReference metav1.OwnerReference) (*unstructured.Unstructured, bool, error) {
	gvr := schema.GroupVersionResource{
		Group:    "cert-manager.io",
		Version:  "v1",
		Resource: "certificates",
	}

	service := resourceread.ReadServiceV1OrDie(bindata.MustAsset("assets/lws-controller-generated/v1_service_lws-webhook-service.yaml"))
	issuer, err := resourceread.ReadGenericWithUnstructured(bindata.MustAsset("assets/lws-controller-generated/cert-manager.io_v1_certificate_lws-serving-cert.yaml"))
	if err != nil {
		return nil, false, err
	}
	issuerAsUnstructured, ok := issuer.(*unstructured.Unstructured)
	if !ok {
		return nil, false, fmt.Errorf("issuer is not an Unstructured")
	}
	issuerAsUnstructured.SetNamespace(c.namespace)
	ownerReferences := issuerAsUnstructured.GetOwnerReferences()
	ownerReferences = append(ownerReferences, ownerReference)
	issuerAsUnstructured.SetOwnerReferences(ownerReferences)
	dnsNames, found, err := unstructured.NestedStringSlice(issuerAsUnstructured.Object, "spec", "dnsNames")
	if !found || err != nil {
		return nil, false, fmt.Errorf("%v: .spec.dnsNames not found: %v", issuerAsUnstructured.GetName(), err)
	}
	for i := range dnsNames {
		dnsNames[i] = strings.Replace(dnsNames[i], "SERVICE_NAME", service.Name, 1)
		dnsNames[i] = strings.Replace(dnsNames[i], "SERVICE_NAMESPACE", c.namespace, 1)
	}
	err = unstructured.SetNestedStringSlice(issuerAsUnstructured.Object, dnsNames, "spec", "dnsNames")
	if err != nil {
		return nil, false, err
	}
	return resourceapply.ApplyUnstructuredResourceImproved(ctx, c.dynamicClient, c.eventRecorder, issuerAsUnstructured, c.resourceCache, gvr, nil, nil)
}

func (c *TargetConfigReconciler) manageCertificateMetricsCR(ctx context.Context, ownerReference metav1.OwnerReference) (*unstructured.Unstructured, bool, error) {
	gvr := schema.GroupVersionResource{
		Group:    "cert-manager.io",
		Version:  "v1",
		Resource: "certificates",
	}

	service := resourceread.ReadServiceV1OrDie(bindata.MustAsset("assets/lws-controller-generated/v1_service_lws-controller-manager-metrics-service.yaml"))
	issuer, err := resourceread.ReadGenericWithUnstructured(bindata.MustAsset("assets/lws-controller-generated/cert-manager.io_v1_certificate_lws-metrics-cert.yaml"))
	if err != nil {
		return nil, false, err
	}
	issuerAsUnstructured, ok := issuer.(*unstructured.Unstructured)
	if !ok {
		return nil, false, fmt.Errorf("issuer is not an Unstructured")
	}
	issuerAsUnstructured.SetNamespace(c.namespace)
	ownerReferences := issuerAsUnstructured.GetOwnerReferences()
	ownerReferences = append(ownerReferences, ownerReference)
	issuerAsUnstructured.SetOwnerReferences(ownerReferences)
	dnsNames, found, err := unstructured.NestedStringSlice(issuerAsUnstructured.Object, "spec", "dnsNames")
	if !found || err != nil {
		return nil, false, fmt.Errorf("%v: .spec.dnsNames not found: %v", issuerAsUnstructured.GetName(), err)
	}
	for i := range dnsNames {
		dnsNames[i] = strings.Replace(dnsNames[i], "SERVICE_NAME", service.Name, 1)
		dnsNames[i] = strings.Replace(dnsNames[i], "SERVICE_NAMESPACE", c.namespace, 1)
	}
	err = unstructured.SetNestedStringSlice(issuerAsUnstructured.Object, dnsNames, "spec", "dnsNames")
	if err != nil {
		return nil, false, err
	}
	return resourceapply.ApplyUnstructuredResourceImproved(ctx, c.dynamicClient, c.eventRecorder, issuerAsUnstructured, c.resourceCache, gvr, nil, nil)
}

func (c *TargetConfigReconciler) manageServiceController(ctx context.Context, ownerReference metav1.OwnerReference) (*corev1.Service, bool, error) {
	required := resourceread.ReadServiceV1OrDie(bindata.MustAsset("assets/lws-controller-generated/v1_service_lws-controller-manager-metrics-service.yaml"))
	required.Namespace = c.namespace
	required.OwnerReferences = []metav1.OwnerReference{
		ownerReference,
	}

	return resourceapply.ApplyService(ctx, c.kubeClient.CoreV1(), c.eventRecorder, required)
}

func (c *TargetConfigReconciler) manageServiceWebhook(ctx context.Context, ownerReference metav1.OwnerReference) (*corev1.Service, bool, error) {
	required := resourceread.ReadServiceV1OrDie(bindata.MustAsset("assets/lws-controller-generated/v1_service_lws-webhook-service.yaml"))
	required.Namespace = c.namespace
	required.OwnerReferences = []metav1.OwnerReference{
		ownerReference,
	}

	return resourceapply.ApplyService(ctx, c.kubeClient.CoreV1(), c.eventRecorder, required)
}

func (c *TargetConfigReconciler) manageServiceAccount(ctx context.Context, ownerReference metav1.OwnerReference) (*corev1.ServiceAccount, bool, error) {
	required := resourceread.ReadServiceAccountV1OrDie(bindata.MustAsset("assets/lws-controller-generated/v1_serviceaccount_lws-controller-manager.yaml"))
	required.Namespace = c.namespace
	required.OwnerReferences = []metav1.OwnerReference{
		ownerReference,
	}

	return resourceapply.ApplyServiceAccount(ctx, c.kubeClient.CoreV1(), c.eventRecorder, required)
}

func (c *TargetConfigReconciler) manageCustomResourceDefinition(ctx context.Context, ownerReference metav1.OwnerReference) (*apiextensionv1.CustomResourceDefinition, bool, error) {
	crdFiles := []string{
		"assets/lws-controller-generated/apiextensions.k8s.io_v1_customresourcedefinition_leaderworkersets.leaderworkerset.x-k8s.io.yaml",
		"assets/lws-controller-generated/apiextensions.k8s.io_v1_customresourcedefinition_disaggregatedsets.disaggregatedset.x-k8s.io.yaml",
		"assets/lws-controller-generated/apiextensions.k8s.io_v1_customresourcedefinition_disaggregatedsetrolescalers.disaggregatedset.x-k8s.io.yaml",
	}

	for _, crdFile := range crdFiles {
		required := resourceread.ReadCustomResourceDefinitionV1OrDie(bindata.MustAsset(crdFile))
		required.OwnerReferences = []metav1.OwnerReference{
			ownerReference,
		}

		if required.Spec.Conversion != nil &&
			required.Spec.Conversion.Webhook != nil &&
			required.Spec.Conversion.Webhook.ClientConfig != nil &&
			required.Spec.Conversion.Webhook.ClientConfig.Service != nil {
			required.Spec.Conversion.Webhook.ClientConfig.Service.Namespace = c.namespace
		}

		if _, ok := required.Annotations[CertManagerInjectCaAnnotation]; ok {
			err := injectCertManagerCA(required, c.namespace)
			if err != nil {
				return nil, false, err
			}
		}

		currentCRD, err := c.apiextensionClient.ApiextensionsV1().CustomResourceDefinitions().Get(ctx, required.Name, metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
			// no action needed
		case err != nil && !apierrors.IsNotFound(err):
			return nil, false, err
		case err == nil:
			if required.Spec.Conversion != nil && required.Spec.Conversion.Webhook != nil && required.Spec.Conversion.Webhook.ClientConfig != nil {
				required.Spec.Conversion.Webhook.ClientConfig.CABundle = currentCRD.Spec.Conversion.Webhook.ClientConfig.CABundle
			}
		}

		_, _, err = resourceapply.ApplyCustomResourceDefinitionV1(ctx, c.apiextensionClient.ApiextensionsV1(), c.eventRecorder, required)
		if err != nil {
			return nil, false, err
		}
	}

	return nil, false, nil
}

func (c *TargetConfigReconciler) manageMutatingWebhook(ctx context.Context, ownerReference metav1.OwnerReference) (*admissionv1.MutatingWebhookConfiguration, bool, error) {
	required := resourceread.ReadMutatingWebhookConfigurationV1OrDie(bindata.MustAsset("assets/lws-controller-generated/admissionregistration.k8s.io_v1_mutatingwebhookconfiguration_lws-mutating-webhook-configuration.yaml"))
	required.OwnerReferences = []metav1.OwnerReference{
		ownerReference,
	}

	for i := range required.Webhooks {
		if required.Webhooks[i].ClientConfig.Service != nil {
			required.Webhooks[i].ClientConfig.Service.Namespace = c.namespace
		}
	}

	err := injectCertManagerCA(required, c.namespace)
	if err != nil {
		return nil, false, err
	}

	return resourceapply.ApplyMutatingWebhookConfigurationImproved(ctx, c.kubeClient.AdmissionregistrationV1(), c.eventRecorder, required, c.resourceCache)
}

func (c *TargetConfigReconciler) manageValidatingWebhook(ctx context.Context, ownerReference metav1.OwnerReference) (*admissionv1.ValidatingWebhookConfiguration, bool, error) {
	required := resourceread.ReadValidatingWebhookConfigurationV1OrDie(bindata.MustAsset("assets/lws-controller-generated/admissionregistration.k8s.io_v1_validatingwebhookconfiguration_lws-validating-webhook-configuration.yaml"))
	required.OwnerReferences = []metav1.OwnerReference{
		ownerReference,
	}

	for i := range required.Webhooks {
		if required.Webhooks[i].ClientConfig.Service != nil {
			required.Webhooks[i].ClientConfig.Service.Namespace = c.namespace
		}
	}

	err := injectCertManagerCA(required, c.namespace)
	if err != nil {
		return nil, false, err
	}

	return resourceapply.ApplyValidatingWebhookConfigurationImproved(ctx, c.kubeClient.AdmissionregistrationV1(), c.eventRecorder, required, c.resourceCache)
}

func (c *TargetConfigReconciler) manageServiceMonitor(ctx context.Context, ownerReference metav1.OwnerReference) (*unstructured.Unstructured, bool, error) {
	service := resourceread.ReadServiceV1OrDie(bindata.MustAsset("assets/lws-controller-generated/v1_service_lws-controller-manager-metrics-service.yaml"))
	serviceMonitor := ReadServiceMonitorV1OrDie(bindata.MustAsset("assets/lws-controller-generated/monitoring.coreos.com_v1_servicemonitor_lws-controller-manager-metrics-monitor.yaml"))
	serviceMonitor.SetNamespace(c.namespace)
	serviceMonitor.SetOwnerReferences([]metav1.OwnerReference{
		ownerReference,
	})

	for i, endpoint := range serviceMonitor.Spec.Endpoints {
		endpoint.TLSConfig.ServerName = ptr.To(strings.Replace(ptr.Deref(endpoint.TLSConfig.ServerName, ""), "SERVICE_NAME", service.Name, 1))
		endpoint.TLSConfig.ServerName = ptr.To(strings.Replace(ptr.Deref(endpoint.TLSConfig.ServerName, ""), "SERVICE_NAMESPACE", service.Namespace, 1))
		// clear out the references
		endpoint.TLSConfig.Cert.Secret = nil
		endpoint.TLSConfig.Cert.ConfigMap = nil
		endpoint.TLSConfig.KeySecret = nil
		// set mounted secret in the openshift-monitoring prometheus
		endpoint.TLSConfig.CertFile = fmt.Sprintf("%s/%s", PrometheusClientCertsPath, "tls.crt")
		endpoint.TLSConfig.KeyFile = fmt.Sprintf("%s/%s", PrometheusClientCertsPath, "tls.key")
		serviceMonitor.Spec.Endpoints[i] = endpoint
	}

	return ApplyServiceMonitor(ctx, c.dynamicClient, c.eventRecorder, serviceMonitor, c.resourceCache)
}

func (c *TargetConfigReconciler) manageDeployments(ctx context.Context,
	leaderWorkerSetOperator *leaderworkersetapiv1.LeaderWorkerSetOperator,
	ownerReference metav1.OwnerReference,
	specAnnotations map[string]string) (*appsv1.Deployment, bool, error) {
	required := resourceread.ReadDeploymentV1OrDie(bindata.MustAsset("assets/lws-controller-generated/apps_v1_deployment_lws-controller-manager.yaml"))
	required.Namespace = c.namespace
	required.Name = operandName
	required.OwnerReferences = []metav1.OwnerReference{
		ownerReference,
	}

	if c.targetImage != "" {
		images := map[string]string{
			"${CONTROLLER_IMAGE}:latest": c.targetImage,
		}

		for i := range required.Spec.Template.Spec.Containers {
			for env, img := range images {
				if required.Spec.Template.Spec.Containers[i].Image == env {
					required.Spec.Template.Spec.Containers[i].Image = img
					break
				}
			}
		}
	}

	resourcemerge.MergeMap(ptr.To(false), &required.Spec.Template.Annotations, specAnnotations)

	newArgs := []string{
		"--config=/controller_manager_config.yaml",
	}

	switch leaderWorkerSetOperator.Spec.LogLevel {
	case operatorv1.Normal:
		newArgs = append(newArgs, fmt.Sprintf("--zap-log-level=%d", 2))
	case operatorv1.Debug:
		newArgs = append(newArgs, fmt.Sprintf("--zap-log-level=%d", 4))
	case operatorv1.Trace:
		newArgs = append(newArgs, fmt.Sprintf("--zap-log-level=%d", 6))
	case operatorv1.TraceAll:
		newArgs = append(newArgs, fmt.Sprintf("--zap-log-level=%d", 9))
	default:
		newArgs = append(newArgs, fmt.Sprintf("--zap-log-level=%d", 2))
	}

	// replace the default arg values from upstream
	required.Spec.Template.Spec.Containers[0].Args = newArgs

	applyNodePlacement(&required.Spec.Template.Spec, leaderWorkerSetOperator.Spec.NodePlacement)

	return resourceapply.ApplyDeployment(
		ctx,
		c.kubeClient.AppsV1(),
		c.eventRecorder,
		required,
		resourcemerge.ExpectedDeploymentGeneration(required, leaderWorkerSetOperator.Status.Generations))
}

func constructAvailableCondition(getDeploymentErr error, deployment *appsv1.Deployment) operatorv1.OperatorCondition {
	availableCondition := operatorv1.OperatorCondition{
		Type:   operatorv1.OperatorStatusTypeAvailable,
		Status: operatorv1.ConditionTrue,
		Reason: "AsExpected",
	}
	if getDeploymentErr != nil || deployment == nil || ptr.Deref(deployment.Spec.Replicas, -1) != deployment.Status.AvailableReplicas {
		availableCondition.Status = operatorv1.ConditionFalse
		availableCondition.Reason = "DeploymentUnavailable"
		if getDeploymentErr != nil && !apierrors.IsNotFound(getDeploymentErr) {
			availableCondition.Message = getDeploymentErr.Error()
		} else {
			availableCondition.Message = "Operand Deployment is not available"
		}
	}
	return availableCondition
}

func isResourceRegistered(discoveryClient discovery.DiscoveryInterface, gvk schema.GroupVersionKind) (bool, error) {
	apiResourceLists, err := discoveryClient.ServerResourcesForGroupVersion(gvk.GroupVersion().String())
	if err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	for _, apiResource := range apiResourceLists.APIResources {
		if apiResource.Kind == gvk.Kind {
			return true, nil
		}
	}
	return false, nil
}

func injectCertManagerCA(obj metav1.Object, namespace string) error {
	annotations := obj.GetAnnotations()
	if _, ok := annotations[CertManagerInjectCaAnnotation]; !ok {
		return fmt.Errorf("%s is missing %s annotation", obj.GetName(), CertManagerInjectCaAnnotation)
	}
	injectAnnotation := annotations[CertManagerInjectCaAnnotation]
	injectAnnotation = strings.Replace(injectAnnotation, "CERTIFICATE_NAMESPACE", namespace, 1)
	injectAnnotation = strings.Replace(injectAnnotation, "CERTIFICATE_NAME", WebhookCertificateName, 1)
	annotations[CertManagerInjectCaAnnotation] = injectAnnotation
	obj.SetAnnotations(annotations)
	return nil
}

// manageNetworkPolicyOperandAllow manages the allow network policy for the operand pods
func (c *TargetConfigReconciler) manageNetworkPolicyOperandAllow(ctx context.Context, ownerReference metav1.OwnerReference) (*networkingv1.NetworkPolicy, bool, error) {
	required := resourceread.ReadNetworkPolicyV1OrDie(bindata.MustAsset("assets/lws-controller/lws-operand.yaml"))
	required.Namespace = c.namespace
	required.OwnerReferences = []metav1.OwnerReference{
		ownerReference,
	}

	return resourceapply.ApplyNetworkPolicy(ctx, c.kubeClient.NetworkingV1(), c.eventRecorder, required, c.resourceCache)
}
