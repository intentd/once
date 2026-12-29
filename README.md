<div align="center">
  <img src="./assets/logo.svg" alt="once: run it once, however many replicas start" height="64" />

  <p><strong>Run it once, however many replicas start.</strong></p>

  <p>
    <a href="https://github.com/intentd/once/actions/workflows/ci.yml"><img src="https://github.com/intentd/once/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
    <a href="https://pkg.go.dev/github.com/intentd/once"><img src="https://pkg.go.dev/badge/github.com/intentd/once.svg" alt="Go Reference" /></a>
    <img src="https://img.shields.io/badge/license-Apache%202.0-blue.svg" alt="License" />
  </p>
</div>

Some work belongs to a release, not to each replica: a database migration, seeding data, creating a bucket or a topic, registering a schema. Start 3 replicas and it runs 3 times, all at once.

`once` gives your Deployment a step that runs once per release. Every replica runs it on startup; one does the work, the others wait for it, then they all start.

Kubernetes already has both halves of this:

- an **init container** runs before the app's containers;
- a **Lease** lets only one holder in at a time.

Put them together, and **only one replica runs the task, before the app starts**. That's all `once` is: it runs no Job and creates no pod. The task runs in your app's own pod, as its init container. Nothing to install, nothing new to learn, and no change to your app's code or its image.

Already using a Job or a hook? See [why not something you already have](#why-not-something-you-already-have).

## How it works

<p align="center">
  <img src="./assets/architecture.svg" alt="Replicas start; each claims the same Kubernetes Lease; one wins and runs the task while the others wait; then all replicas start" width="680" />
</p>

- **One winner, always.** Every pod tries to take the same Kubernetes Lease. Kubernetes accepts only one of them, so only one pod is ever told to run the task.
- **Once per version.** A claim is for a name and a version. You don't have to give the version: once works it out from your pod's images, so a new image means a new version. Restarts skip the task; a new release runs it again. Or tie it to files instead: with `--version-from ./migrations`, it runs again only when the migrations change. The Lease remembers the last ten versions that finished, so a pod of the older release that restarts mid-rollout skips the task instead of running it again. Switching between `--version`, `--version-from` and the default changes the version, so the task runs once more.
- **A crash is handled.** The pod running the task checks in every few seconds. If it stops (it crashed), the next pod takes over.
- **A failure is retried,** as a Job's pod would be: the next pod runs it again from the start, so, as with any retried work, it should be safe to run twice. By default there's no limit; `--backoff-limit` stops after that many retries, as a Job's `backoffLimit` does.
- **What happened is on the Lease.** Each claim, failure, takeover and finish is an event: `kubectl describe lease once-migrate` shows the history.
- **Gone with its owner, if you want.** With `--owner`, Kubernetes deletes the Lease when the object you name is deleted ([below](#delete-the-lease-with-its-owner)).

## Quick start

You change one Deployment. Nothing gets installed in the cluster.

**1. Let your pods keep their claim.** A small Role, in your app's namespace only:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: once
  namespace: my-app         # your app's namespace
rules:
  - apiGroups: [coordination.k8s.io]
    resources: [leases]
    verbs: [get, create, update]
  # Optional: the pod's images, for the version. Leave it out when you give
  # once run --version or --version-from.
  - apiGroups: [""]
    resources: [pods]
    verbs: [get]
  # Optional: the claim's history, as events on the Lease. Leave it out
  # with once run --no-events.
  - apiGroups: [""]
    resources: [events]
    verbs: [create]
  # Optional: only with once run --owner. One rule for the object you name,
  # here --owner configmap/my-app-env.
  # - apiGroups: [""]
  #   resources: [configmaps]
  #   resourceNames: [my-app-env]
  #   verbs: [get]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: my-app-once
  namespace: my-app
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: once
subjects:
  - kind: ServiceAccount
    name: my-app            # your app's service account
    namespace: my-app
```

**2. Add two init containers** to your Deployment: the first copies `once` in, the second runs your task through it. Here the task is a migration:

```yaml
spec:
  serviceAccountName: my-app
  initContainers:
    - name: once
      image: ghcr.io/intentd/once:0.1.2
      command: [/once, copy, /once-bin/once]
      volumeMounts:
        - name: once-bin
          mountPath: /once-bin
    - name: migrate
      image: my-app:v42
      command: [/once-bin/once, run, --name, migrate, --, ./migrate, up]
      volumeMounts:
        - name: once-bin
          mountPath: /once-bin
  containers:
    - name: my-app
      image: my-app:v42
  volumes:
    - name: once-bin
      emptyDir: {}
```

That's it. Start as many replicas as you like: the task runs once, and every app container waits for it.

`once run` exits with your command's own exit code. If the task fails, the init container fails, and Kubernetes restarts it as usual; the next try picks the work up again.

### On Kubernetes 1.36 and later: one init container

[Image volumes](https://kubernetes.io/docs/tasks/configure-pod-container/image-volumes/) are stable from Kubernetes 1.36: the `once` image can be mounted as a volume, so the binary is just there. No `once copy`, no `emptyDir`, one init container:

```yaml
spec:
  serviceAccountName: my-app
  initContainers:
    - name: migrate
      image: my-app:v42
      command: [/once-bin/once, run, --name, migrate, --, ./migrate, up]
      volumeMounts:
        - name: once
          mountPath: /once-bin
  containers:
    - name: my-app
      image: my-app:v42
  volumes:
    - name: once
      image:
        reference: ghcr.io/intentd/once:0.1.2
```

Your container runtime must support image volumes too; containerd on kind 1.37 does.

## See it work

On any cluster, with plain `kubectl`: three replicas of a small app, whose "migration" prints a line.

```console
kubectl apply -f https://raw.githubusercontent.com/intentd/once/main/examples/migrate/shop.yaml
kubectl logs -l app=shop -c migrate --prefix -f --max-log-requests 10
```

Until the pods start, kubectl prints `… waiting to start: PodInitializing`; that's expected. Then one pod prints `migrating the shop database`; the other two print `… is running on <that pod>: waiting`, then `… is done`.

See who ran it, from the Lease and its events:

```console
kubectl describe lease once-migrate
```

Clean up:

```console
kubectl delete -f https://raw.githubusercontent.com/intentd/once/main/examples/migrate/shop.yaml
```

The pods made the Lease, not the file, but it goes too: the example runs with `--owner deployment/shop`, so Kubernetes deletes the Lease with the Deployment.

The same, checked automatically: three examples, run with [jig](https://github.com/intentd/jig) as one suite on one local cluster.

```console
jig run examples
```

- [`examples/migrate`](examples/migrate) starts three replicas of a small app, each running its migration through once, and checks that it ran once, not three times, and that the Lease goes when the Deployment does. [`shop.yaml`](examples/migrate/shop.yaml) is the part to copy; its Role has every rule once can use.
- [`examples/version-from`](examples/version-from) ties the task to its files with `--version-from`: a restart with the same files skips it, and new files run it once more, while the image stays the same. With `--no-events` too, its Role is the smallest: Leases only.
- [`examples/service`](examples/service) does the same with the once service: it installs the chart, and the app's pods, which have no permissions of their own, call it with `--url`.

Each also runs on its own: `jig run examples/migrate`.

## `once run`

```console
once run --name NAME [--version VERSION | --version-from PATH] [--owner TYPE/NAME] -- COMMAND [ARGS...]
```

| Flag | Default | What it is |
|---|---|---|
| `--name` | | the task's name, like `migrate` or `seed` |
| `--version` | worked out from the pod's images | the version it runs for; set it when the task shouldn't re-run with every new image |
| `--version-from` | | files or directories whose contents are the version: the task runs again when they change, and not when only the image is rebuilt; repeat it for several |
| `--owner` | none | an object in the same namespace that owns the Lease, like `configmap/my-app-env`: deleting it deletes the Lease ([below](#delete-the-lease-with-its-owner)); not with `--url` |
| `--backoff-limit` | no limit | retries after a failed attempt, as a Job's `backoffLimit` (`0` is none). A failure and a crash both count. When they're used up, every pod of that version stops with a message, until a new version, or the Lease is deleted |
| `--no-events` | | write no events on the Lease, for a Role without `events: create` |
| `--ttl` | `30s` | how long the claim lasts without a check-in from its pod |
| `--url` | `$ONCE_URL`, else none | the once service's address, only when you use the service (below) |

## Delete the Lease with its owner

By default a Lease stays until you delete it. `--owner` names an object the claim belongs to, and Kubernetes' garbage collector deletes the Lease when that object is deleted:

```console
once run --name ml-platform-seed --owner configmap/ml-platform-env -- python -m ml_platform_api.scripts.init
```

The flag is optional. The owner is written as `kubectl` writes it, `TYPE/NAME` or `TYPE.GROUP/NAME`, and can be any namespaced resource, custom ones included:

| Owner | `--owner` | Its Role rule's `apiGroups`, `resources` |
|---|---|---|
| a ConfigMap | `configmap/ml-platform-env` or `cm/…` | `[""]`, `[configmaps]` |
| a Deployment | `deployment/shop` or `deploy/…` | `[apps]`, `[deployments]` |
| an Argo Rollout | `rollout.argoproj.io/shop` | `[argoproj.io]`, `[rollouts]` |

The group can be left out for Kubernetes' own types; a custom resource needs it. The owner must be in the pod's namespace, and the pod's Role needs `get` on it:

```yaml
- apiGroups: [""]
  resources: [configmaps]
  resourceNames: [ml-platform-env]
  verbs: [get]
```

once asks the API server's discovery what the type is, which Kubernetes lets every service account do by default, and reads only the object's metadata. A Secret can't be an owner: once never reads Secrets. Nor can a cluster-scoped object.

- **A missing owner is an error.** If the type is unknown, or the object isn't there or can't be read, `once run` stops with exit code 70 and a message that names it. It doesn't run the task or create an unowned Lease.
- **Existing Leases get the owner too.** Add `--owner` to a task that already ran: the next pod to start sets it, though it skips the task. The pods have to restart for that; changing only the command doesn't change the version, so the task doesn't run again.
- **The latest version's owner wins.** A new version replaces the owner. A pod of an older release that skips its finished version leaves it alone.
- **Leaving the flag out later doesn't remove the owner.** Delete the Lease, or its `ownerReferences`, to do that.
- **The history goes with the Lease.** Once the owner is deleted, the next pod to start runs the task again. So pick an owner that lives as long as the task's result matters. Avoid a ConfigMap whose name changes with each release (Kustomize's `configMapGenerator`): pruning the old one can delete the Lease.
- **Some clusters need one more verb.** With the `OwnerReferencesPermissionEnforcement` admission plugin (OpenShift has it on), changing the owner of an existing Lease also needs `delete` on Leases.
- **Not with the once service.** `--owner` with `--url` or `ONCE_URL` is a usage error (exit code 2).

## Permissions

What each pod needs, in its own namespace only:

| It may | On | Why |
|---|---|---|
| `get`, `create`, `update` | Leases (`coordination.k8s.io`) | the claim is a Lease |
| `get` | Pods | to read its own images for the version; leave it out with `--version` or `--version-from` |
| `create` | Events | to write the claim's history on the Lease; leave it out with `--no-events` |
| `get` | the one object named by `--owner` | to set it as the Lease's owner; only with `--owner` |

That's all:

- **Nothing cluster-wide.**
- **No Secrets.** It can't read or write any.
- **No changes to your workloads.** It can't touch Deployments or anything else of yours.
- **No listing or watching objects.** It reads only the ones it needs, by name.
- **No deleting.** Old claims stay as Leases until you remove them, or, with `--owner`, until Kubernetes does.

## Or: with the once service

If your pods can't be given any permissions, run the once service in the cluster instead. Pods then call it over HTTP, and it keeps the claims for them. Your pods need no permissions at all; the service holds them instead.

```console
helm install once oci://ghcr.io/intentd/charts/once --namespace once-system --create-namespace
```

(Or with one file: `kubectl apply -f https://raw.githubusercontent.com/intentd/once/main/deploy/once.yaml`.)

Then point `once run` at it, with `--url http://once.once-system` or `ONCE_URL`. Everything else stays the same, except `--owner`, which the service doesn't support.

| | Pods keep their claim (default) | The once service |
|---|---|---|
| Runs in the cluster | nothing | a Deployment, always up |
| If it's down | nothing to be down | every startup waits |
| Your pods need | a small Role in their namespace | no permissions |
| Cluster-wide rights | none | yes, held by the service |

**The service's permissions:**

| It may | On | Why |
|---|---|---|
| `get`, `create`, `update` | Leases | it keeps the claims, in each app's namespace |
| `get` | Pods | to read the calling pod's images, when it gives no `--version` |
| `create` | Events | to write each claim's history on its Lease; leave it out with `once serve --no-events` |
| `create` | TokenReviews (`authentication.k8s.io`) | to ask Kubernetes whose token a caller sent |

By default these apply in every namespace. To limit the service to a few, list them when you install it:

```console
helm install once oci://ghcr.io/intentd/charts/once -n once-system --create-namespace \
  --set 'namespaces={shop,blog}'
```

Then the Lease, Pod and Event rights exist only in `shop` and `blog`, and the service refuses callers from anywhere else. Checking tokens stays cluster-wide: Kubernetes only grants that across the whole cluster.

**The service's API.** Every call sends the pod's service account token (`Authorization: Bearer …`), so a claim always lives in the caller's own namespace.

| Call | Does |
|---|---|
| `POST /v1/claims/{name}?version=v42&backoffLimit=6` | claim it: `201` run it, `202` someone else is, `200` it's done (or gave up: `gaveUp` in the answer). Without `version`, the service works it out from the caller's pod; without `backoffLimit`, there's no limit |
| `GET /v1/claims/{name}?version=v42&wait=60s` | where it stands; waits until it's no longer running |
| `POST /v1/claims/{name}/renew` | the runner's check-in, with `{"version", "token"}` |
| `POST /v1/claims/{name}/done` | it worked |
| `POST /v1/claims/{name}/fail` | it failed: the next pod retries |
| `GET /healthz` | is the service up |

## Why not something you already have?

**A Job or a hook.** The usual fix is a one-off Job that runs before the rollout, like Argo CD's PreSync hook or Helm's `pre-upgrade` hook. That works, but:

- the task then belongs to your deploy tool, not your app;
- it doesn't run when you deploy another way (`kubectl apply`, a script, a new tool);
- it repeats the pod's settings, its image, environment, Secrets, volumes and service account, in a second place. The two drift: a Secret added to the Deployment and not to the Job fails the migration in production.

**A Job named after its files,** like `migrate-<hash of migrations/>`, from Helm or Kustomize. Kubernetes allows one object per name, so the same files never run twice. But you build the rest yourself: the hash in your templates, an init container that waits for the Job, a way to prune old Jobs (and no `ttlSecondsAfterFinished`, or a deleted Job runs again on the next sync).

**Your migration tool's lock.** golang-migrate, Flyway and Liquibase take a database lock and record the steps they ran, so every replica can run `migrate up` safely. For database migrations, that's often all you need. It does nothing for other startup work: seeding, creating a bucket, registering a schema.

With `once`, any task runs inside your app's own pod, with its exact settings, when it starts, however it was deployed.

## What once is not

- **Not an operator.** It adds no custom resources, and nothing in it watches or changes your workloads.
- **Not a migration tool.** It doesn't know SQL or schemas. It runs whatever command you give it: Flyway, golang-migrate, Alembic, a script.
- **Not a job runner.** It never runs anything on its own. Your pod runs the command; once only decides which pod.
- **Not a deploy tool.** It doesn't replace Argo CD, Flux or Helm. It works the same under any of them, or none.
- **Not leader election** for a long-running process. It's for one-off work at startup. For "one replica stays in charge", use Kubernetes' own leader election.
- **Not a database.** It stores nothing of its own: each claim is a Kubernetes Lease, in your app's namespace.

## The CLI on your machine

To try `once` locally (`once version`, `once run --help`):

```console
brew install intentd/tap/once
```

Or download it from the [releases](https://github.com/intentd/once/releases).

## Building

```console
make build     # → ~/.once/bin/once
make test
make image     # the container image
make example   # the examples, as one suite, with jig
```

## License

Apache 2.0. See [LICENSE](LICENSE).
