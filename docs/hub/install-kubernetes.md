# Install the hub on Kubernetes

One hub pod with its database on a PersistentVolumeClaim, a Service, and an Ingress that
ends TLS. The files are in [`hub/deploy/k8s`](../../hub/deploy/k8s); they are also in the
release's offline bundle, under `deploy/k8s`. CI runs this example in a kind cluster on every
change to the hub (`kubernetes example` in [hub.yml](../../.github/workflows/hub.yml)).

You need a cluster with a default StorageClass and an Ingress controller, plus what
[the compose guide](install.md#what-you-need) lists: a DNS name with a certificate, a client
in your IdP and a way out to the IdP.

**One replica, always.** The hub keeps its data in SQLite, which allows one writer. The
manifest sets `replicas: 1` and the `Recreate` strategy, so a new pod starts only after the
old one stopped. Do not add a HorizontalPodAutoscaler.

## 1. Settings and secrets

```
kubectl create namespace flagman
cp hub.env.example hub.env        # fill in: base URL, issuer, client id, admin group
kubectl -n flagman create secret generic flagman-hub-env --from-env-file=hub.env
printf '%s' 'the-client-secret' > oidc-client-secret
kubectl -n flagman create secret generic flagman-hub-oidc --from-file=client-secret=oidc-client-secret
kubectl -n flagman create secret tls flagman-hub-tls --cert=hub.crt --key=hub.key
rm oidc-client-secret hub.key
```

`hub.env` takes the settings of [the compose guide](install.md#4-settings-and-the-secret).
The client secret goes into its own secret and reaches the hub as a file.

## 2. Edit the manifest

In [`flagman-hub.yaml`](../../hub/deploy/k8s/flagman-hub.yaml):

- **Image.** `ghcr.io/makspost5/flagman-hub:2.0` is the newest 2.0.x. Pin `2.0.0`, or the
  digest, to change versions only on purpose. From a registry of your own: push the image
  from the offline bundle there ([Hub releases](releases.md)) and name it here.
- **Host.** `flagman.example.com` in the Ingress, twice.
- **`FLAGMAN_HUB_REVERSE_PROXIES`.** The addresses the Ingress controller's pods connect from:
  the hub takes the client's address from the `X-Forwarded-For` they append, and uses it in
  the log, in the limits on sign-in attempts and on the page where a person confirms `fm`'s
  sign-in. The hub does not start until you replace the placeholder. Narrowest is best;
  usually it is your pod network (for example `10.244.0.0/16`), and then any pod that reaches
  port 8080 directly could claim another address: apply the network policy below.
- **Ingress controller.** The example is for ingress-nginx. Any controller works if it passes
  event streams at once (no buffering), keeps them open for an hour and accepts bodies up to
  2 MiB; set those with its own options.
- **Storage.** 1 GiB is plenty for a team; set `storageClassName` if the default is not what
  you want. The volume is ReadWriteOnce.

## 3. Apply

```
kubectl -n flagman apply -f flagman-hub.yaml
kubectl -n flagman rollout status deploy/flagman-hub
curl https://flagman.example.com/readyz     # ok
```

The pod runs as user 65532 with a read-only root filesystem, no capabilities, the runtime's
seccomp profile and no service account token. Probes: `/readyz` for readiness and start,
`/healthz` for liveness.

## Metrics

The manifest sets `FLAGMAN_HUB_METRICS_ADDR=:9090`: `/metrics` is served on port 9090 only,
which the Service exposes as `metrics` and the Ingress does not route. For the Prometheus
Operator:

```yaml
apiVersion: monitoring.coreos.com/v1
kind: ServiceMonitor
metadata:
  name: flagman-hub
  namespace: flagman
spec:
  selector:
    matchLabels: {app.kubernetes.io/name: flagman-hub}
  endpoints:
    - port: metrics
```

## Network policy

[`network-policy.yaml`](../../hub/deploy/k8s/network-policy.yaml) lets in only the Ingress
controller (port 8080, namespace `ingress-nginx`) and Prometheus (port 9090, namespace
`monitoring`). Set the namespaces to yours and apply it:

```
kubectl -n flagman apply -f network-policy.yaml
```

It works only if your network plugin enforces NetworkPolicy. Out of the pod the hub needs DNS
and the IdP, nothing else; restrict egress too if your rules ask for it.

## Next

Sign in, connect `fm`, and from then on: [Operating the hub](operations.md), for backups
through `kubectl exec`, restore through a Job, upgrade and taking access away.
