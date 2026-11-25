# Deploy Arka on Kubernetes

Arka replicas share a PostgreSQL database and an S3-compatible blob pool. Each Pod uses its name as its worker and scheduler identity. Deploy with Helm or Kustomize in a given namespace.

## Prepare production dependencies

1. Provision external PostgreSQL and RustFS or another S3-compatible service. Pre-create the bucket and grant the Arka service credential access to list it and read, write, and delete its objects. Use TLS for both dependencies. Give the PostgreSQL role the privileges needed to apply schema migrations and run Arka. Verify DNS and network access from the workload namespace.
2. Back up PostgreSQL and the blob pool before an upgrade. During a rolling upgrade, old and new replicas briefly share the database. Check the target version's migration compatibility before upgrading. A Helm rollback restores Kubernetes manifests. Plan database recovery separately.
3. Create the target namespace and the runtime Secret before installing. Put these non-empty keys in a private environment file or inject them through your Secret manager.

| Secret key | Value |
| --- | --- |
| `ARKA_DATABASE_URL` | PostgreSQL DSN, for example `postgres://arka:<encoded-password>@postgres.example.com:5432/arka?sslmode=verify-full`. Supply the appropriate CA trust when using a private CA. |
| `ARKA_AUTH_SIGNING_KEY` | High-entropy signing key shared by all replicas. |
| `ARKA_BOOTSTRAP_ADMIN_PASSWORD` | Strong password used at initial admin bootstrap. Change credentials for existing accounts through Arka. |
| `ARKA_S3_ACCESS_KEY`, `ARKA_S3_SECRET_KEY` | Credentials scoped to the blob bucket. |
| `ARKA_METRICS_AUTH_TOKEN` | Optional bearer token for the main HTTP listener's `/metrics` endpoint. |

```sh
kubectl create namespace arka
kubectl -n arka create secret generic arka-runtime --from-env-file=/secure/path/arka-runtime.env
```

Use an image your cluster can pull. The manifests default to `ghcr.io/ccsert/arka:0.3.0`. Helm can select another artifact via `image.repository` and `image.tag` or `image.digest`, and takes registry credentials via `imagePullSecrets`. Kustomize can set `images` in the overlay and add `imagePullSecrets` to the Pod template. Use the same image for the server and migration.

## Deploy with Helm

Save environment-specific settings in a values file. Set real hostnames, the bucket, region and addressing style. Use the Ingress class installed in your cluster and provision the TLS Secret in the release namespace.

```yaml
existingSecret: arka-runtime
storage:
  s3:
    endpoint: https://s3.internal.example.com
    bucket: arka-blobs
    pathStyle: true
ingress:
  enabled: true
  className: traefik
  host: registry.example.com
  tlsSecretName: arka-tls
  annotations:
    nginx.ingress.kubernetes.io/proxy-body-size: null
    nginx.ingress.kubernetes.io/proxy-request-buffering: null
    nginx.ingress.kubernetes.io/proxy-read-timeout: null
    nginx.ingress.kubernetes.io/proxy-send-timeout: null
```

```sh
helm upgrade --install arka deploy/helm/arka -n arka -f production-values.yaml \
  --wait --timeout 10m
kubectl -n arka rollout status deployment/arka
curl -fsS https://registry.example.com/api/v1/ready
```

- **Migrations.** The default `migration.mode: hook` runs `arka migrate` before install and upgrade. Helm deletes a successful hook Job. For a failed Job, inspect `kubectl -n arka logs job/arka-migrate` before retrying. With `migration.mode: initContainer`, inspect `kubectl -n arka logs POD -c migrate`. The PostgreSQL advisory lock serializes migration attempts.
- **Secret management.** For a Helm-managed Secret, set `existingSecret: ""` and supply `secret.databaseURL`, `secret.authSigningKey`, `secret.bootstrapAdminPassword`, `secret.s3AccessKey` and `secret.s3SecretKey` through a private values file. Helm release records contain supplied values. Limit access to them. Helm rolls Pods when chart-managed config or credentials change. After editing a Secret with an unchanged external name, run `kubectl -n arka rollout restart deployment/arka`. For an existing database, coordinate blob endpoint or credential changes with the persisted storage pool configuration.
- **Scaling.** Helm starts two replicas by default. Enable `autoscaling.enabled` on clusters with the Resource Metrics API and size the PostgreSQL connection budget for the maximum replica count. For single-replica filesystem storage, set `storage.driver: fs`, `replicaCount: 1`, and `storage.fs.existingClaim` to a bound PVC writable by the Arka Pod.

## Deploy with Kustomize

Prepare `arka-runtime` as above. In `deploy/kustomize/overlays/prod/`, update `configmap.yaml` for the service origin and S3 endpoints. Update the Ingress rule and TLS host together in `ingress.yaml`. Set the class and annotations for your controller and provision `arka-tls`.

```sh
kubectl kustomize deploy/kustomize/overlays/prod
kubectl apply -k deploy/kustomize/overlays/prod
kubectl -n arka rollout status deployment/arka
kubectl -n arka get hpa arka
```

The production HPA maintains three to six replicas and owns the replica count. The initContainer runs migrations before each new Pod serves. After editing the ConfigMap or Secret in place, restart the Deployment to reload its environment.

For local Kustomize development, create namespace `arka-dev`, provision development PostgreSQL and RustFS, and use the [example Secret](kustomize/overlays/dev/secret.example.yaml) as a private copy with values filled in. Adjust the dev overlay's S3 endpoint, apply the Secret separately, then run `kubectl apply -k deploy/kustomize/overlays/dev`. Use `kubectl -n arka-dev port-forward svc/arka 8080:80` to access the instance.

## Try the bundled Helm development stack

```sh
helm upgrade --install arka deploy/helm/arka -n arka-dev --create-namespace \
  -f deploy/helm/arka/values-dev.yaml --wait --timeout 10m
kubectl -n arka-dev port-forward svc/arka 8080:80
```

This profile creates PostgreSQL 16 and RustFS with development credentials and ephemeral storage. Recreating a dependency Pod loses its data. If the release image is unavailable, build it with `docker build -t ghcr.io/ccsert/arka:0.3.0 .`, then load it into Kind with `kind load docker-image ghcr.io/ccsert/arka:0.3.0`. On a k3s node import it into the node's runtime with `docker save ghcr.io/ccsert/arka:0.3.0 | sudo k3s ctr images import -`. To use external development dependencies, disable `devDependencies.enabled` and supply your S3 endpoint and a runtime Secret or inline PostgreSQL DSN.

## Uploads, presigned downloads and monitoring

- **Uploads.** Keep `Prefix /` so repository paths and the OCI `/v2/` routes reach Arka unchanged. For controllers implementing ingress-nginx annotations, `proxy-body-size: "0"` removes the controller body limit and `proxy-request-buffering: "off"` streams the request upstream. The sample read and send timeouts are 600 seconds. For Traefik, leave Buffering middleware detached and size entrypoint request and response timeouts for your largest transfer at the slowest supported link. For Gateway API, point an `HTTPRoute` at Service port 80 and set limits, buffering, and timeouts on the chosen controller or load balancer. Check any outer CDN, WAF or proxy as well. [Ingress NGINX retirement](https://kubernetes.io/blog/2026/01/29/ingress-nginx-statement/) · [Traefik entrypoint timeouts](https://doc.traefik.io/traefik/routing/entrypoints/)
- **Presigned download offload.** Enable Helm `presign.enabled` and set `storage.s3.publicEndpoint` (`ARKA_S3_PUBLIC_ENDPOINT`) to the HTTPS S3 origin clients can reach. Keep `storage.s3.endpoint` for the in-cluster S3 origin. Preserve the signed host, path and query through proxies and keep the bucket private. Choose `presign.ttl` and `presign.minBytes` to control URL lifetime and the size threshold. Production Kustomize enables offload for eligible downloads at or above 1 MiB. Verify a client receives a 302 and can follow it to download the original bytes.
- **Prometheus.** With the Prometheus Operator CRD installed, enable `metrics.serviceMonitor.enabled` and set `metrics.serviceMonitor.labels` to match the Prometheus selectors. The monitor scrapes `/metrics` on the named `metrics` Service port (9090) by default. Keep 9090 on the internal network and restrict access to collectors. For bearer-token enforcement use the main HTTP listener with `metrics.dedicatedPort=false`, set `ARKA_METRICS_AUTH_TOKEN` in the runtime Secret, and enable `metrics.serviceMonitor.useAuthToken`. With Kustomize production, configure your Prometheus Operator monitor to select the Service labels `app.kubernetes.io/name: arka` and `app.kubernetes.io/component: server`, and scrape port `metrics`. The Prometheus namespace selector must include the workload namespace. [Prometheus Operator troubleshooting](https://prometheus-operator.dev/docs/platform/troubleshooting/)
- **Tracing.** Point `observability.otlpEndpoint` or `OTEL_EXPORTER_OTLP_ENDPOINT` at the OTLP/HTTP collector. Arka uses `/v1/traces` and identifies itself with `OTEL_SERVICE_NAME`.

From the repository root, run `./scripts/verify-deploy.sh` with Python 3 and PyYAML, Helm, and either kubectl or Kustomize to check all manifests locally.
