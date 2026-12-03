// Package claim keeps once's claims: who runs a piece of work, for which
// version, and whether it is running, done or failed. Each claim is a
// Kubernetes Lease in the caller's namespace, so the cluster itself makes
// sure only one caller is ever told to run it.
//
// Store keeps the claims; Local is a pod keeping its own, with a small Role;
// PodVersions works out a version from a pod's images; Clientset connects
// to the cluster.
package claim
