# Security policy

## Reporting a vulnerability

Please report it privately, not in a public issue: use **Report a vulnerability** under this repository's Security tab (<https://github.com/intentd/once/security/advisories/new>). Say what you found, how to reproduce it, and which version. We aim to acknowledge a report within a week, and to tell you when it's fixed.

## Supported versions

once is before 1.0: fixes go to the latest release.

## Scope

In scope: the `once` CLI, the once service and its API, the container image, the Helm chart, `deploy/once.yaml` and the permissions they ask for. For example: a caller reaching another namespace's claims, or a task running when its claim is held by another pod.

Out of scope: rights you granted beyond the ones the README lists, and vulnerabilities in Kubernetes itself: report those upstream.

## Verifying a release

A release's `checksums.txt` and its container image are signed with cosign, keyless, by this repository's release workflow.
