package once

import (
	"errors"
	"os"
	"strings"
)

// The environment variables once reads. Each has a flag of the same name;
// the flag wins.
const (
	// EnvURL is the once service's address, for `once run`. Unset: the pod
	// keeps its own claim.
	EnvURL = "ONCE_URL"
	// EnvTokenFile is the service account token `once run` sends to the
	// service.
	EnvTokenFile = "ONCE_TOKEN_FILE"
	// EnvServePort is where `once serve` listens. Not ONCE_PORT: Kubernetes
	// sets that in every pod beside a Service named once (ONCE_PORT=tcp://…).
	EnvServePort = "ONCE_SERVE_PORT"
	// EnvPodName is this pod's name, set from the downward API. Unset: the
	// hostname, which is a pod's name.
	EnvPodName = "POD_NAME"
	// EnvKubeconfig is the kubeconfig, outside a cluster.
	EnvKubeconfig = "KUBECONFIG"
)

// What Kubernetes mounts in every pod.
const (
	// TokenFile is the pod's service account token.
	TokenFile = "/var/run/secrets/kubernetes.io/serviceaccount/token"
	// NamespaceFile is the pod's namespace.
	NamespaceFile = "/var/run/secrets/kubernetes.io/serviceaccount/namespace"
)

// Env is the environment variable key, or def when it is unset.
func Env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// Pod is the namespace and name of the pod once runs in: the namespace
// Kubernetes mounts, and the name from POD_NAME or the hostname.
func Pod() (namespace, name string, err error) {
	ns, err := os.ReadFile(NamespaceFile)
	if err != nil {
		return "", "", errors.New("not in a pod: no namespace at " + NamespaceFile + " (outside a cluster, use --url and the once service)")
	}
	name = os.Getenv(EnvPodName)
	if name == "" {
		name, _ = os.Hostname()
	}
	return strings.TrimSpace(string(ns)), name, nil
}
