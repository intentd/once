package claim

import (
	"fmt"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// Clientset is the in-cluster client, or kubeconfig's outside a cluster.
func Clientset(kubeconfig string) (kubernetes.Interface, error) {
	cfg, err := rest.InClusterConfig()
	if err != nil {
		cfg, err = clientcmd.BuildConfigFromFlags("", kubeconfig)
		if err != nil {
			return nil, fmt.Errorf("no cluster: not in one, and no kubeconfig: %w", err)
		}
	}
	return kubernetes.NewForConfig(cfg)
}
