package cli

import (
	"fmt"
	"github.com/intentd/once"
	"github.com/intentd/once/pkg/claim"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/intentd/once/pkg/service"
)

func runCmd() *cobra.Command {
	var (
		name, version, url, tokenFile, holder string
		owner                                 string
		versionFrom                           []string
		backoffLimit                          int
		noEvents                              bool
		wait, ttl                             time.Duration
	)
	cmd := &cobra.Command{
		Use:   "run --name NAME [--version VERSION | --version-from PATH] -- COMMAND [ARGS...]",
		Short: "Claim a startup task: run it, or wait for whoever does",
		Long: `Claim the work NAME for VERSION. The first caller runs COMMAND, checking
in while it runs, then reports done or failed, and exits with COMMAND's own
exit code. Every other caller waits until it is done, then exits 0. A failed
or abandoned run is claimed again.

By default the pod keeps its own claim, as a Lease in its namespace: it
needs a small Role (Leases get, create, update; Pods get), and nothing else
runs. With --owner, Kubernetes deletes the Lease when that object is
deleted; the Role then needs get on it too. With --url (or ONCE_URL), the once service keeps it instead, and the
pod needs no permissions.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if name == "" {
				return &usageError{"--name is required"}
			}
			if cmd.Flags().Changed("backoff-limit") && backoffLimit < 0 {
				return &usageError{"--backoff-limit is a number of retries, 0 or more (leave it out for no limit)"}
			}
			if version != "" && len(versionFrom) > 0 {
				return &usageError{"--version and --version-from both say what the version is: give one"}
			}
			if cmd.Flags().Changed("owner") {
				if url != "" {
					return &usageError{"--owner doesn't work with the once service (--url or ONCE_URL): leave one of them out"}
				}
				if err := claim.ParseOwner(owner); err != nil {
					return &usageError{"--" + err.Error()}
				}
			}
			if len(versionFrom) > 0 {
				v, err := once.VersionFrom(versionFrom...)
				if err != nil {
					return err
				}
				version = v
			}
			var c once.Claims
			if url != "" {
				// The once service keeps the claim.
				c = &service.Client{
					URL: strings.TrimRight(url, "/"),
					Token: func() (string, error) {
						b, err := os.ReadFile(tokenFile)
						return strings.TrimSpace(string(b)), err
					},
					HTTP: &http.Client{Timeout: wait + 30*time.Second},
				}
			} else {
				// The pod keeps its own claim.
				namespace, pod, err := once.Pod()
				if err != nil {
					return err
				}
				cs, err := claim.Clientset("")
				if err != nil {
					return err
				}
				local := claim.NewLocal(cs, ttl, namespace, pod)
				if owner != "" {
					md, err := claim.Metadata("")
					if err != nil {
						return err
					}
					local.Owner, local.Metadata = owner, md
				}
				if noEvents {
					local.Store.WithoutEvents()
				}
				c = local
			}
			code, err := once.Run(cmd.Context(), once.Options{
				Client: c, Name: name,
				Version: version, Holder: holder,
				BackoffLimit: limitOf(cmd, backoffLimit),
				Command:      args,
				Stdout:       cmd.OutOrStdout(),
				Stderr:       cmd.ErrOrStderr(),
				Wait:         wait, Log: cmd.ErrOrStderr(),
			})
			if err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "%s: %s\n", binary, err)
				return &ExitError{Code: exitOnce}
			}
			if code != 0 {
				return &ExitError{Code: code}
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVarP(&name, "name", "n", "", "the work's name, like migrate (required)")
	f.StringVar(&version, "version", "", "the version it runs for, like v42 (default: worked out from this pod's images)")
	f.BoolVar(&noEvents, "no-events", false, "write no events on the Lease, for a Role without events: create (without --url)")
	f.StringVar(&owner, "owner", "", "an object in this namespace that owns the Lease, as TYPE[.GROUP]/NAME, like configmap/shop-env: deleting it deletes the Lease (without --url)")
	f.IntVar(&backoffLimit, "backoff-limit", 0, "retries after a failed attempt, as a Job's backoffLimit; then every pod gives up (default: no limit)")
	f.StringSliceVar(&versionFrom, "version-from", nil, "files or directories whose contents are the version: it runs again when they change (repeatable)")
	f.StringVar(&url, "url", once.Env(once.EnvURL, ""), "the once service's address (default: none, the pod keeps its own claim)")
	f.StringVar(&tokenFile, "token-file", once.Env(once.EnvTokenFile, once.TokenFile), "with --url: the service account token to send")
	f.DurationVar(&ttl, "ttl", 30*time.Second, "without --url: how long the claim lasts without a check-in")
	f.StringVarP(&holder, "holder", "H", once.Env(once.EnvPodName, ""), "this caller's name (default: the pod the token names)")
	f.DurationVarP(&wait, "wait", "w", 60*time.Second, "how long each wait asks once to hold its answer")
	return cmd
}

// usageError is a mistake in how once was called: exit code 2.
type usageError struct{ msg string }

func (e *usageError) Error() string { return e.msg }

// limitOf is --backoff-limit when it was given, and nil (no limit) when not.
func limitOf(cmd *cobra.Command, n int) *int {
	if !cmd.Flags().Changed("backoff-limit") {
		return nil
	}
	return &n
}
