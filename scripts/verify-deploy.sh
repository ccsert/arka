#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_root"

if ! command -v python3 >/dev/null || ! python3 -E -c 'import yaml' >/dev/null 2>&1; then
    echo 'ERROR: deployment validation requires Python 3 with PyYAML.' >&2
    exit 1
fi

render_dir="$(mktemp -d)"
trap 'rm -rf "$render_dir"' EXIT

if command -v kubectl >/dev/null; then
    kustomize=(kubectl kustomize)
elif command -v kustomize >/dev/null; then
    kustomize=(kustomize build)
else
    kustomize=()
fi

if [[ ${#kustomize[@]} -gt 0 ]]; then
    for target in base overlays/dev overlays/prod; do
        echo "Rendering Kustomize $target"
        "${kustomize[@]}" "deploy/kustomize/$target" > "$render_dir/kustomize-${target##*/}.yaml"
    done
else
    echo 'SKIP: kubectl/kustomize unavailable. Checking Kustomize sources only.'
fi

if command -v helm >/dev/null; then
    chart=deploy/helm/arka
    render_helm() {
        local variant=$1
        shift
        echo "Linting and rendering Helm $variant"
        helm lint "$chart" --strict "$@"
        helm template verify-arka "$chart" --namespace verify-arka "$@" > "$render_dir/helm-$variant.yaml"
    }

    managed_secret=(
        --set existingSecret=
        --set-string 'secret.databaseURL=postgres://arka:fixture@postgres:5432/arka?sslmode=require'
        --set-string secret.authSigningKey=fixture-signing-key
        --set-string secret.bootstrapAdminPassword=fixture-admin-password
        --set-string secret.s3AccessKey=fixture-access-key
        --set-string secret.s3SecretKey=fixture-secret-key
    )

    render_helm default
    render_helm dev -f "$chart/values-dev.yaml"
    render_helm init --set migration.mode=initContainer
    render_helm ingress-metrics         --set ingress.enabled=true --set ingress.tlsSecretName=arka-tls         --set metrics.serviceMonitor.enabled=true --set autoscaling.enabled=true
    render_helm managed-hook "${managed_secret[@]}"
    render_helm managed-rotation "${managed_secret[@]}"         --set-string secret.authSigningKey=rotated-test-key         --set-string 'baseURL=https://registry.example.invalid'
    render_helm shared-metrics "${managed_secret[@]}"         --set metrics.dedicatedPort=false         --set metrics.serviceMonitor.enabled=true         --set metrics.serviceMonitor.useAuthToken=true         --set-string secret.metricsAuthToken=fixture-scrape-token
    render_helm filesystem --set storage.driver=fs --set replicaCount=1         --set storage.fs.existingClaim=arka-blobs
else
    echo 'SKIP: helm unavailable. Skipping Helm lint and rendering.'
fi

python3 -E - "$render_dir" <<'PY'
import sys
from pathlib import Path

import yaml


class UniqueKeyLoader(yaml.SafeLoader):
    def construct_mapping(self, node, deep=False):
        mapping = super().construct_mapping(node, deep=deep)
        if len(mapping) != len(node.value):
            raise ValueError(f"duplicate YAML mapping key at {node.start_mark}")
        return mapping


def read_yaml(path):
    with path.open() as stream:
        return list(yaml.load_all(stream, Loader=UniqueKeyLoader))


def check_source(document):
    if isinstance(document, list):
        assert document and all(
            isinstance(operation, dict) and {"op", "path"} <= operation.keys()
            for operation in document
        ), "invalid JSON Patch"
    else:
        assert isinstance(document, dict), "expected a Kubernetes object"
        assert isinstance(document["apiVersion"], str)
        assert isinstance(document["kind"], str)
        if document["kind"] == "Kustomization":
            assert document["resources"], "empty Kustomize resources"
            for patch in document.get("patches", []):
                if "patch" in patch:
                    check_source(yaml.load(patch["patch"], Loader=UniqueKeyLoader))
        else:
            assert document["metadata"]["name"], "missing resource name"


def select(documents, kind, *, required=True):
    matches = [doc for doc in documents if doc["kind"] == kind]
    assert len(matches) <= 1 and (matches or not required), f"expected one {kind}"
    return matches[0] if matches else None


def named(entries, name):
    matches = [entry for entry in entries if entry["name"] == name]
    assert len(matches) == 1, f"expected one {name}"
    return matches[0]


def check_security(pod, container):
    assert pod["securityContext"]["runAsNonRoot"] is True
    assert pod["securityContext"]["runAsUser"] > 0
    assert pod["securityContext"]["seccompProfile"]["type"] == "RuntimeDefault"
    assert pod["automountServiceAccountToken"] is False
    security = container["securityContext"]
    assert security["allowPrivilegeEscalation"] is False
    assert security["readOnlyRootFilesystem"] is True
    assert "ALL" in security["capabilities"]["drop"]
    assert named(container["volumeMounts"], "tmp")["mountPath"] == "/tmp"
    assert "emptyDir" in named(pod["volumes"], "tmp")


def check_migration(pod, container, image):
    check_security(pod, container)
    assert container["args"] == ["migrate"]
    assert container["image"] == image
    db_ref = named(container["env"], "ARKA_DATABASE_URL")["valueFrom"]["secretKeyRef"]
    assert db_ref["key"] == "ARKA_DATABASE_URL" and not db_ref.get("optional")
    assert named(container["env"], "ARKA_STORAGE_DRIVER")["value"] == "fs"
    return db_ref["name"]


def check_ingress(ingress, service):
    assert ingress["apiVersion"] == "networking.k8s.io/v1"
    annotations = ingress["metadata"]["annotations"]
    assert annotations["nginx.ingress.kubernetes.io/proxy-body-size"] == "0"
    assert annotations["nginx.ingress.kubernetes.io/proxy-request-buffering"] == "off"
    rule = ingress["spec"]["rules"][0]
    route = rule["http"]["paths"][0]
    assert route["path"] == "/" and route["pathType"] == "Prefix"
    assert route["backend"]["service"] == {
        "name": service["metadata"]["name"], "port": {"name": "http"}
    }
    for tls in ingress["spec"].get("tls", []):
        assert rule["host"] in tls["hosts"] and tls["secretName"]


def check_runtime(documents, variant):
    deployments = [doc for doc in documents if doc["kind"] == "Deployment"]
    app = next(doc for doc in deployments
               if doc["metadata"].get("labels", {}).get("app.kubernetes.io/component") == "server")
    name = app["metadata"]["name"]
    app_docs = [doc for doc in documents if doc["metadata"]["name"] == name]
    service = select(app_docs, "Service")
    config = select(app_docs, "ConfigMap")
    ingress = select(app_docs, "Ingress", required=False)
    hpa = select(app_docs, "HorizontalPodAutoscaler", required=False)
    pdb = select(app_docs, "PodDisruptionBudget", required=False)
    monitor = select(app_docs, "ServiceMonitor", required=False)

    template = app["spec"]["template"]
    pod = template["spec"]
    server = named(pod["containers"], "arka")
    env = server["env"]
    config_data = config["data"]
    assert all(isinstance(value, str) for value in config_data.values())
    assert server["image"] == "ghcr.io/ccsert/arka:0.3.0"
    assert server["args"] == ["serve"]
    check_security(pod, server)
    for probe, expected in (("startupProbe", "health"), ("livenessProbe", "health"),
                            ("readinessProbe", "ready")):
        assert server[probe]["httpGet"] == {"path": f"/api/v1/{expected}", "port": "http"}
    assert named(env, "ARKA_REPLICA_ID")["valueFrom"]["fieldRef"]["fieldPath"] == "metadata.name"
    assert {"configMapRef": {"name": name}} in server["envFrom"]

    assert not {"ARKA_DATABASE_URL", "ARKA_AUTH_SIGNING_KEY", "ARKA_BOOTSTRAP_ADMIN_PASSWORD",
                "ARKA_S3_ACCESS_KEY", "ARKA_S3_SECRET_KEY", "ARKA_METRICS_AUTH_TOKEN"} & config_data.keys()
    secret_keys = ["ARKA_DATABASE_URL", "ARKA_AUTH_SIGNING_KEY", "ARKA_BOOTSTRAP_ADMIN_PASSWORD"]
    if config_data["ARKA_STORAGE_DRIVER"] == "s3":
        secret_keys.extend(["ARKA_S3_ACCESS_KEY", "ARKA_S3_SECRET_KEY"])
    secret_name = named(env, "ARKA_DATABASE_URL")["valueFrom"]["secretKeyRef"]["name"]
    for key in secret_keys:
        assert named(env, key)["valueFrom"]["secretKeyRef"] == {"name": secret_name, "key": key}
    token_ref = named(env, "ARKA_METRICS_AUTH_TOKEN")["valueFrom"]["secretKeyRef"]
    assert token_ref == {"name": secret_name, "key": "ARKA_METRICS_AUTH_TOKEN", "optional": True}

    labels = template["metadata"]["labels"]
    assert app["spec"]["selector"]["matchLabels"].items() <= labels.items()
    assert service["spec"]["selector"].items() <= labels.items()
    assert named(service["spec"]["ports"], "http")["port"] == 80
    assert named(service["spec"]["ports"], "http")["targetPort"] == "http"
    assert named(server["ports"], "http")["containerPort"] == 8080
    dedicated = config_data["ARKA_METRICS_LISTEN_ADDR"] == ":9090"
    if dedicated:
        assert config_data["ARKA_METRICS_ENABLED"] == "true"
        metrics_port = named(service["spec"]["ports"], "metrics")
        assert metrics_port["port"] == 9090 and metrics_port["targetPort"] == "metrics"
        assert named(server["ports"], "metrics")["containerPort"] == 9090
    else:
        assert not any(port["name"] == "metrics" for port in service["spec"]["ports"] + server["ports"])
    if monitor:
        assert monitor["apiVersion"] == "monitoring.coreos.com/v1"
        assert monitor["spec"]["selector"]["matchLabels"].items() <= service["metadata"]["labels"].items()
        endpoint = monitor["spec"]["endpoints"][0]
        assert endpoint["path"] == "/metrics" and endpoint["port"] == ("metrics" if dedicated else "http")
    if pdb:
        assert pdb["apiVersion"] == "policy/v1"
        assert pdb["spec"]["selector"]["matchLabels"].items() <= labels.items()
    if hpa:
        assert hpa["apiVersion"] == "autoscaling/v2"
        assert hpa["spec"]["scaleTargetRef"]["name"] == name
    if ingress:
        check_ingress(ingress, service)

    job = select(documents, "Job", required=False)
    secrets = {doc["metadata"]["name"]: doc for doc in documents if doc["kind"] == "Secret"}
    if variant.startswith("helm-"):
        annotations = template["metadata"]["annotations"]
        assert len(annotations["checksum/config"]) == 64
        assert ("checksum/secret" in annotations) == (secret_name in secrets)
        if secret_name in secrets:
            assert all(secrets[secret_name]["stringData"][key] for key in secret_keys)
        else:
            assert secret_name == "arka-runtime"
    if job:
        assert variant in {"helm-default", "helm-ingress-metrics", "helm-managed-hook",
                           "helm-managed-rotation", "helm-shared-metrics", "helm-filesystem"}
        assert not pod.get("initContainers"), "unexpected duplicate migration mode"
        annotations = job["metadata"]["annotations"]
        assert annotations["helm.sh/hook"] == "pre-install,pre-upgrade"
        assert annotations["helm.sh/hook-delete-policy"] == "before-hook-creation,hook-succeeded"
        job_pod = job["spec"]["template"]["spec"]
        db_secret = check_migration(job_pod, named(job_pod["containers"], "migrate"), server["image"])
        if secret_name in secrets:
            assert db_secret != secret_name, "hook depends on a post-hook resource"
            hook_secret = secrets[db_secret]
            assert hook_secret["metadata"]["annotations"]["helm.sh/hook"] == "pre-install,pre-upgrade"
            assert int(hook_secret["metadata"]["annotations"]["helm.sh/hook-weight"]) < 0
            assert hook_secret["stringData"] == {
                "ARKA_DATABASE_URL": secrets[secret_name]["stringData"]["ARKA_DATABASE_URL"]
            }
        else:
            assert db_secret == secret_name
    else:
        assert variant in {"helm-dev", "helm-init", "kustomize-base", "kustomize-prod", "kustomize-dev"}
        assert check_migration(pod, named(pod["initContainers"], "migrate"), server["image"]) == secret_name

    if variant == "helm-default":
        assert app["spec"]["replicas"] == 2 and not ingress and not monitor and not hpa
        assert pdb and dedicated and config_data["ARKA_STORAGE_DRIVER"] == "s3"
    if variant == "helm-dev":
        assert app["spec"]["replicas"] == 1 and not hpa and not pdb and not dedicated
        assert len(deployments) == 3
        postgres = named([doc["metadata"] for doc in deployments], f"{name}-dev-postgres")["name"]
        rustfs = named([doc["metadata"] for doc in deployments], f"{name}-dev-rustfs")["name"]
        for dependency in (postgres, rustfs):
            deps = [doc for doc in documents if doc["metadata"]["name"] == dependency]
            assert select(deps, "Service") and select(deps, "Secret")
        assert f"@{postgres}:5432/" in secrets[secret_name]["stringData"]["ARKA_DATABASE_URL"]
        assert config_data["ARKA_S3_ENDPOINT"] == f"http://{rustfs}:9000"
        assert config_data["ARKA_S3_AUTO_CREATE_BUCKET"] == "true"
    if variant == "helm-ingress-metrics":
        assert ingress and monitor and hpa and dedicated
        assert ingress["spec"]["tls"][0]["secretName"] == "arka-tls"
        assert "replicas" not in app["spec"]
    if variant == "helm-shared-metrics":
        assert monitor["spec"]["endpoints"][0]["authorization"] == {
            "type": "Bearer", "credentials": {"name": secret_name, "key": token_ref["key"]}
        }
        assert token_ref["key"] in secrets[secret_name]["stringData"]
    if variant == "helm-filesystem":
        assert app["spec"]["replicas"] == 1 and not hpa
        assert app["spec"]["strategy"]["type"] == "Recreate"
        assert named(pod["volumes"], "blobs")["persistentVolumeClaim"]["claimName"] == "arka-blobs"
        assert named(server["volumeMounts"], "blobs")["mountPath"] == config_data["ARKA_STORAGE_FS_ROOT"]
    if variant == "kustomize-base":
        assert ingress and not dedicated and hpa and pdb
    if variant == "kustomize-dev":
        assert app["metadata"]["namespace"] == "arka-dev" and app["spec"]["replicas"] == 1
        assert not ingress and not hpa and not pdb and not dedicated and not secrets
        assert server["resources"]["requests"] == {"cpu": "50m", "memory": "64Mi"}
    if variant == "kustomize-prod":
        assert app["metadata"]["namespace"] == "arka" and "replicas" not in app["spec"]
        assert hpa["spec"]["minReplicas"] == 3 and pdb and dedicated and not secrets
        assert config_data["ARKA_STORAGE_PRESIGN_REDIRECT"] == "true"
        assert config_data["ARKA_S3_PUBLIC_ENDPOINT"].startswith("https://")
        assert ingress["spec"]["tls"][0]["secretName"] == "arka-tls"
    return template["metadata"].get("annotations", {})


source_root = Path("deploy/kustomize")
source_paths = sorted(source_root.rglob("*.yaml")) + sorted(source_root.rglob("*.yml"))
assert source_paths, "missing Kustomize sources"
for path in source_paths:
    try:
        documents = read_yaml(path)
        assert documents, "empty YAML file"
        for document in documents:
            check_source(document)
    except (AssertionError, KeyError, TypeError, ValueError, yaml.YAMLError) as error:
        raise SystemExit(f"Invalid source {path}: {error}") from error
print(f"Validated {len(source_paths)} Kustomize YAML sources.")

rendered = sorted(Path(sys.argv[1]).glob("*.yaml"))
checksums = {}
for path in rendered:
    try:
        documents = [doc for doc in read_yaml(path) if doc is not None]
        identities = {
            (doc["apiVersion"], doc["kind"], doc["metadata"].get("namespace"), doc["metadata"]["name"])
            for doc in documents
        }
        assert len(documents) == len(identities), "duplicate resource identity"
        checksums[path.stem] = check_runtime(documents, path.stem)
    except (AssertionError, KeyError, IndexError, StopIteration, TypeError,
            ValueError, yaml.YAMLError) as error:
        raise SystemExit(f"Invalid rendered manifests {path.stem}: {error}") from error
    print(f"Validated {path.stem} ({len(documents)} resources).")

if "helm-managed-rotation" in checksums:
    for annotation in ("checksum/config", "checksum/secret"):
        assert checksums["helm-managed-hook"][annotation] != checksums["helm-managed-rotation"][annotation], annotation
    print("Validated Helm ConfigMap and Secret checksum changes.")
print(f"Deployment verification passed ({len(rendered)} rendered variants).")
PY
