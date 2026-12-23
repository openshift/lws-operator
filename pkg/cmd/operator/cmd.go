package operator

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"
	"k8s.io/klog/v2"
	"k8s.io/utils/clock"

	"github.com/openshift/library-go/pkg/config/client"
	"github.com/openshift/library-go/pkg/controller/controllercmd"
	"github.com/openshift/lws-operator/pkg/operator"
	"github.com/openshift/lws-operator/pkg/version"
)

const platformDetectionTimeout = 10 * time.Second

func NewOperator(ctx context.Context) *cobra.Command {
	config := controllercmd.NewControllerCommandConfig("openshift-lws-operator", version.Get(), operator.RunOperator, clock.RealClock{})
	cmd := config.NewCommandWithContext(ctx)
	cmd.Use = "operator"
	cmd.Short = "Start the Cluster LeaderWorkerSet Operator"
	// Runs after flags are parsed and before library-go sets up serving.
	cmd.PreRunE = func(cmd *cobra.Command, _ []string) error {
		kubeConfigFile, err := cmd.Flags().GetString("kubeconfig")
		if err != nil {
			return err
		}
		clientConfig, err := client.GetKubeConfigOrInClusterConfig(kubeConfigFile, nil)
		if err != nil {
			return fmt.Errorf("unable to load client config: %w", err)
		}
		config.SkipInClusterAuthenticationLookup = shouldSkipAuthenticationLookup(clientConfig)
		return nil
	}

	return cmd
}

// shouldSkipAuthenticationLookup reports whether to skip reading the
// extension-apiserver-authentication configmap in kube-system. OpenShift lets
// the operator read it; other clusters do not by default, and the failed read
// is fatal. Skipping it disables client certificate authentication on the
// operator's serving endpoint, while bearer tokens keep working.
//
// If the platform cannot be determined, the lookup is kept so that a transient
// error never changes authentication on OpenShift.
func shouldSkipAuthenticationLookup(clientConfig *rest.Config) bool {
	discoveryConfig := rest.CopyConfig(clientConfig)
	discoveryConfig.Timeout = platformDetectionTimeout
	discoveryClient, err := discovery.NewDiscoveryClientForConfig(discoveryConfig)
	if err != nil {
		klog.Warningf("Unable to create discovery client, assuming OpenShift: %v", err)
		return false
	}
	isOpenShift, err := operator.IsOpenShift(discoveryClient)
	if err != nil {
		klog.Warningf("Unable to detect whether the cluster is OpenShift, assuming it is: %v", err)
		return false
	}
	if !isOpenShift {
		klog.Info("Cluster is not OpenShift, skipping the extension-apiserver-authentication configmap lookup")
	}
	return !isOpenShift
}
