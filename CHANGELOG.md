# Changelog

## v0.1.2

### Added

- `once run --owner TYPE/NAME` (optional): makes an object in the pod's namespace the owner of the claim's Lease, so Kubernetes deletes the Lease when that object is deleted. Any namespaced resource works, custom ones as `TYPE.GROUP/NAME`, except Secrets. The Role needs `get` on the object.
  - Existing Leases get the owner too, even when the task is skipped.
  - A missing or unreadable owner fails the run; no Lease is created.
  - Not supported with the once service (`--url` or `ONCE_URL`).

### Changed

- Reporting a task done or failed is retried if the Lease changed at the same
  time.
- The `migrate` example uses `--owner`, so deleting it also deletes its Lease.
