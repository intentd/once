package cli

import (
	"github.com/intentd/once"
	"time"

	"github.com/spf13/cobra"

	"github.com/intentd/once/pkg/claim"
	"github.com/intentd/once/pkg/service"
)

func serveCmd() *cobra.Command {
	var (
		port       string
		ttl        time.Duration
		maxWait    time.Duration
		audiences  []string
		namespaces []string
		noEvents   bool
		kubeconfig string
	)
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the service, in the cluster",
		Long: `Run the service: the API pods call on startup. It keeps each claim as a
Lease in the caller's namespace, and asks Kubernetes whose token a caller
sends.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			addr, err := service.Address(port)
			if err != nil {
				return &usageError{err.Error()}
			}
			cs, err := claim.Clientset(kubeconfig)
			if err != nil {
				return err
			}
			s := &service.Server{
				Addr:    addr,
				Store:   store(claim.New(cs, ttl), noEvents),
				Auth:    service.TokenReview{CS: cs, Audiences: audiences},
				TTL:     ttl,
				MaxWait: maxWait,
				Poll:    time.Second,
				// Only these namespaces, when set; RBAC grants the same.
				Namespaces: namespaces,
				// No --version: the caller's pod's images are its version.
				Versions: &claim.PodVersions{CS: cs},
			}
			return s.Serve(cmd.Context())
		},
	}
	f := cmd.Flags()
	f.StringVarP(&port, "port", "p", once.Env(once.EnvServePort, service.DefaultPort), "the port to serve on: 1111, :1111 or host:1111 ($ONCE_SERVE_PORT)")
	f.DurationVar(&ttl, "ttl", 30*time.Second, "how long a running claim lasts without a renewal")
	f.DurationVar(&maxWait, "max-wait", 2*time.Minute, "the longest a GET with wait= blocks")
	f.StringSliceVarP(&audiences, "audiences", "a", nil, "audiences a caller's token must be issued for (default: the API server's)")
	f.BoolVar(&noEvents, "no-events", false, "write no events on the Leases, for a ClusterRole without events: create")
	f.StringSliceVarP(&namespaces, "namespaces", "n", nil, "the only namespaces once serves (default: every one)")
	f.StringVar(&kubeconfig, "kubeconfig", once.Env(once.EnvKubeconfig, ""), "kubeconfig, when not running in a cluster")
	return cmd
}

// store is s, without events when noEvents.
func store(s *claim.Store, noEvents bool) *claim.Store {
	if noEvents {
		return s.WithoutEvents()
	}
	return s
}
