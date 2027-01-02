package operator

import (
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
)

// IsOpenShift reports whether the cluster is OpenShift, based on whether the
// config.openshift.io/v1 ClusterVersion resource is registered.
func IsOpenShift(discoveryClient discovery.DiscoveryInterface) (bool, error) {
	return isResourceRegistered(discoveryClient, schema.GroupVersionKind{
		Group:   "config.openshift.io",
		Version: "v1",
		Kind:    "ClusterVersion",
	})
}
