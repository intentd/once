# Contributing

once is small on purpose: an init container and a Kubernetes Lease. A change fits when it keeps to what Kubernetes already has, with no custom resources, no database and nothing new to run.

- **Start with an issue** for a new flag or API call, or a new permission, so we can agree it belongs.
- **A fix comes with a test** that shows the case. `make test` and `make vet` must pass; `make example` when what a pod does changes.
- **Docs move with behavior:** update the `README.md`, and add a line to `CHANGELOG.md`, marking a breaking change.

Report vulnerabilities privately: see [SECURITY.md](SECURITY.md).
