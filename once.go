// Package once runs a startup task once per release, however many replicas
// start: each replica calls Run, one runs the task while checking in, the
// others wait until it is done. A failed or abandoned run is claimed again.
package once

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"time"

	"github.com/intentd/once/pkg/claim"
)

// Claims is who keeps the claim: the pod itself, talking to Kubernetes
// (claim.Local), or the once service (service.Client).
type Claims interface {
	Claim(ctx context.Context, name, version, holder string, backoffLimit *int) (claim.Result, error)
	Get(ctx context.Context, name, version string, wait time.Duration) (claim.Result, error)
	Renew(ctx context.Context, name, version, token string) error
	Done(ctx context.Context, name, version, token string) error
	Fail(ctx context.Context, name, version, token string) error
}

// claim.Local keeps claims for Run; service.Client checks itself, since
// service imports once and claim can't.
var _ Claims = (*claim.Local)(nil)

// Options configure Run.
type Options struct {
	Client Claims
	Name   string
	// Version is what the work runs for; "" lets once work it out from the
	// caller's pod.
	Version string
	// Holder is the caller's name; "" lets the server take it from the token.
	Holder string
	// BackoffLimit is how many retries a failed attempt gets, as a Job's
	// backoffLimit: 0 is none. Nil, as when it isn't set, never gives up.
	BackoffLimit *int
	Command      []string
	Stdout       io.Writer
	Stderr       io.Writer
	// Wait is how long each wait for the work to finish asks the server to
	// hold the answer.
	Wait time.Duration
	// Log is where Run says what it does.
	Log io.Writer
}

// Run claims the work and runs the command, or waits for whoever runs it.
// It returns the command's exit code when this caller ran it, 0 when someone
// else did, and an error when once couldn't be reached or ctx ended.
func Run(ctx context.Context, o Options) (int, error) {
	for {
		res, err := o.Client.Claim(ctx, o.Name, o.Version, o.Holder, o.BackoffLimit)
		if err != nil {
			return 0, fmt.Errorf("claiming %s %s: %w", o.Name, o.Version, err)
		}
		// From here on, the version the claim is for (once's, when it worked
		// it out).
		o.Version = res.Version
		switch {
		case res.GaveUp:
			return 0, fmt.Errorf("%s %s failed %s (backoff limit %d): giving up. To try again, ship a new version, or delete the Lease %s", o.Name, o.Version, times(res.Attempts), *o.BackoffLimit, claim.LeaseName(o.Name))
		case res.Run:
			fmt.Fprintf(o.Log, "once: running %s %s (%s)\n", o.Name, o.Version, attempt(res.Attempts, o.BackoffLimit))
			return runCommand(ctx, o, res)
		case res.State == claim.Done:
			fmt.Fprintf(o.Log, "once: %s %s is done already\n", o.Name, o.Version)
			return 0, nil
		}
		fmt.Fprintf(o.Log, "once: %s %s is running on %s: waiting\n", o.Name, o.Version, res.Holder)
		state, err := waitFor(ctx, o)
		if err != nil {
			return 0, err
		}
		if state == claim.Done {
			fmt.Fprintf(o.Log, "once: %s %s is done\n", o.Name, o.Version)
			return 0, nil
		}
		// Failed, or its holder stopped renewing: claim it again.
		fmt.Fprintf(o.Log, "once: %s %s didn't finish: claiming it\n", o.Name, o.Version)
	}
}

// waitFor waits until the work is no longer running, and returns its state.
func waitFor(ctx context.Context, o Options) (claim.State, error) {
	for {
		res, err := o.Client.Get(ctx, o.Name, o.Version, o.Wait)
		if err != nil {
			return "", fmt.Errorf("waiting for %s %s: %w", o.Name, o.Version, err)
		}
		if res.State != claim.Running {
			return res.State, nil
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}
}

// runCommand runs the command while renewing the claim, then ends it.
func runCommand(ctx context.Context, o Options, res claim.Result) (int, error) {
	every, err := time.ParseDuration(res.RenewEvery)
	if err != nil || every <= 0 {
		every = 10 * time.Second
	}
	cmd := exec.CommandContext(ctx, o.Command[0], o.Command[1:]...)
	cmd.Stdout, cmd.Stderr = o.Stdout, o.Stderr
	if err := cmd.Start(); err != nil {
		_ = o.Client.Fail(ctx, o.Name, o.Version, res.Token)
		return 0, fmt.Errorf("starting %s: %w", o.Command[0], err)
	}

	stop := make(chan struct{})
	renewed := make(chan struct{})
	go func() {
		defer close(renewed)
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				if err := o.Client.Renew(ctx, o.Name, o.Version, res.Token); err != nil {
					fmt.Fprintf(o.Log, "once: renewing %s %s: %v\n", o.Name, o.Version, err)
				}
			}
		}
	}()
	waitErr := cmd.Wait()
	close(stop)
	<-renewed

	code := 0
	if waitErr != nil {
		var exit *exec.ExitError
		if !errors.As(waitErr, &exit) {
			_ = o.Client.Fail(ctx, o.Name, o.Version, res.Token)
			return 0, fmt.Errorf("running %s: %w", o.Command[0], waitErr)
		}
		code = exit.ExitCode()
	}
	if code != 0 {
		fmt.Fprintf(o.Log, "once: %s %s failed (exit %d): the next one retries\n", o.Name, o.Version, code)
		if err := o.Client.Fail(ctx, o.Name, o.Version, res.Token); err != nil {
			return code, fmt.Errorf("reporting %s %s failed: %w", o.Name, o.Version, err)
		}
		return code, nil
	}
	if err := o.Client.Done(ctx, o.Name, o.Version, res.Token); err != nil {
		return 0, fmt.Errorf("reporting %s %s done: %w", o.Name, o.Version, err)
	}
	fmt.Fprintf(o.Log, "once: %s %s done\n", o.Name, o.Version)
	return 0, nil
}

// attempt is "attempt n", and "of m" when there is a limit.
func attempt(n int, backoffLimit *int) string {
	if backoffLimit == nil {
		return fmt.Sprintf("attempt %d", n)
	}
	return fmt.Sprintf("attempt %d of %d", n, *backoffLimit+1)
}

// times is "once", "twice" or "n times".
func times(n int) string {
	switch n {
	case 1:
		return "once"
	case 2:
		return "twice"
	}
	return fmt.Sprintf("%d times", n)
}
