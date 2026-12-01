#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_root"

strict=${ARKA_VERIFY_DEPLOY_STRICT:-0}
missing_dependency() {
    local dependency=$1 skipped=$2
    if [[ $strict == 1 ]]; then
        echo "ERROR: strict deployment verification requires $dependency." >&2
        exit 1
    fi
    echo "SKIP: $dependency unavailable. $skipped" >&2
}

has_yaml=true
if ! command -v python3 >/dev/null || ! python3 -E -c 'import yaml' >/dev/null 2>&1; then
    has_yaml=false
    missing_dependency 'Python 3 with PyYAML' 'Skipping YAML validation.'
fi

if command -v kustomize >/dev/null; then
    kustomize=(kustomize build)
elif [[ $strict != 1 ]] && command -v kubectl >/dev/null; then
    kustomize=(kubectl kustomize)
else
    kustomize=()
    missing_dependency 'Kustomize' 'Skipping Kustomize rendering.'
fi

has_helm=true
if ! command -v helm >/dev/null; then
    has_helm=false
    missing_dependency 'Helm' 'Skipping Helm lint and rendering.'
fi

render_dir="$(mktemp -d)"
trap 'rm -rf "$render_dir"' EXIT

if [[ ${#kustomize[@]} -gt 0 ]]; then
    for target in base overlays/dev overlays/prod; do
        echo "Rendering Kustomize $target"
        "${kustomize[@]}" "deploy/kustomize/$target" > "$render_dir/kustomize-${target##*/}.yaml"
    done
    echo 'Rendering Kustomize scanner'
    "${kustomize[@]}" deploy/scanner/kustomize > "$render_dir/kustomize-scanner.yaml"
fi

if [[ $has_helm == true ]]; then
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
    scanner=(--set scanner.enabled=true --set-string scanner.dbExistingClaim=fixture-grype-db)

    render_helm default
    render_helm staging-budget --set-string tmp.sizeLimit=4Gi \
        --set-string resources.requests.ephemeral-storage=4Gi \
        --set-string resources.limits.ephemeral-storage=5Gi
    if [[ $has_yaml == true ]]; then
        # --reuse-values can supply old chart defaults instead of the current values.yaml.
        legacy_chart="$render_dir/legacy-chart"
        cp -R "$chart" "$legacy_chart"
        python3 -E - "$legacy_chart/values.yaml" <<'PY_LEGACY'
import sys
from pathlib import Path

import yaml

path = Path(sys.argv[1])
values = yaml.safe_load(path.read_text())
del values["tmp"]
for bucket in ("requests", "limits"):
    del values["resources"][bucket]["ephemeral-storage"]
values["resources"]["requests"]["cpu"] = "375m"
path.write_text(yaml.safe_dump(values))
PY_LEGACY
        echo "Rendering Helm upgrade with legacy values"
        helm template verify-arka "$legacy_chart" --namespace verify-arka --is-upgrade > "$render_dir/helm-legacy-values.yaml"
    fi
    render_helm dev -f "$chart/values-dev.yaml"
    render_helm init --set migration.mode=initContainer
    render_helm ingress-metrics --set ingress.enabled=true --set ingress.tlsSecretName=arka-tls \
        --set metrics.serviceMonitor.enabled=true --set autoscaling.enabled=true
    render_helm managed-hook "${managed_secret[@]}"
    render_helm managed-rotation "${managed_secret[@]}" --set-string secret.authSigningKey=rotated-test-key \
        --set-string 'baseURL=https://registry.example.invalid'
    render_helm shared-metrics "${managed_secret[@]}" --set metrics.dedicatedPort=false \
        --set metrics.serviceMonitor.enabled=true --set metrics.serviceMonitor.useAuthToken=true \
        --set-string secret.metricsAuthToken=fixture-scrape-token
    render_helm dedicated-metrics "${managed_secret[@]}" \
        --set metrics.serviceMonitor.enabled=true --set metrics.serviceMonitor.useAuthToken=true \
        --set-string secret.metricsAuthToken=fixture-scrape-token
    render_helm dedicated-metrics-existing-secret \
        --set metrics.serviceMonitor.enabled=true --set metrics.serviceMonitor.useAuthToken=true
    render_helm metrics-auth-without-monitor --set metrics.serviceMonitor.useAuthToken=true
    expect_helm_failure() {
        local expected=$1 output
        shift
        if output=$(helm template verify-arka "$chart" "$@" 2>&1) || [[ $output != *"$expected"* ]]; then
            echo "Expected chart validation error: $expected" >&2
            echo "$output" >&2
            return 1
        fi
    }
    for dedicated in true false; do
        monitor=("${managed_secret[@]}" --set "metrics.dedicatedPort=$dedicated" --set metrics.serviceMonitor.enabled=true)
        expect_helm_failure 'requires secret.metricsAuthToken' "${monitor[@]}" --set metrics.serviceMonitor.useAuthToken=true
        expect_helm_failure 'must be true when secret.metricsAuthToken is set' "${monitor[@]}" --set-string secret.metricsAuthToken=fixture-scrape-token
    done
    expect_helm_failure 'requires secret.metricsAuthToken' "${managed_secret[@]}" --set metrics.serviceMonitor.useAuthToken=true
    render_helm filesystem --set storage.driver=fs --set replicaCount=1 --set storage.fs.existingClaim=arka-blobs
    render_helm scanner "${scanner[@]}"
    digest=sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
    updater=("${scanner[@]}" --set scanner.dbUpdater.enabled=true)
    render_helm scanner-db-updater "${updater[@]}" --set networkPolicy.enabled=true \
        --set scanner.dbUpdater.rolloutRestart=true \
        --set-string scanner.dbUpdater.dbSource.updateURL=https://mirror.example.invalid/databases \
        --set-string scanner.dbUpdater.dbSource.proxySecretName=fixture-proxy \
        --set-string scanner.dbUpdater.dbSource.caConfigMapName=fixture-ca \
        --set-json 'scanner.dbUpdater.networkPolicy.egress=[{"to":[{"ipBlock":{"cidr":"192.0.2.10/32"}}],"ports":[{"protocol":"TCP","port":443}]}]'
    render_helm scanner-db-updater-default "${updater[@]}" --set networkPolicy.enabled=true
    render_helm scanner-db-updater-archive "${updater[@]}" \
        --set-string scanner.dbUpdater.dbSource.archiveURL=https://mirror.example.invalid/grype.tar.gz \
        --set-string scanner.dbUpdater.stagingDir=generations --set-string scanner.dbUpdater.currentLink=active \
        --set-string scanner.dbUpdater.image.repository=registry.example.invalid/grype \
        --set-string scanner.dbUpdater.image.tag=unused --set scanner.dbUpdater.image.pullPolicy=Always \
        --set-string scanner.dbUpdater.image.digest="$digest"
    render_helm image-tags "${scanner[@]}" \
        --set-string image.repository=registry.example.invalid/arka \
        --set-string scanner.image.repository=registry.example.invalid/arka-scanner \
        --set-string image.tag=registry-fixture --set-string scanner.image.tag=scanner-fixture \
        --set scanner.image.pullPolicy=Always
    render_helm image-digests "${scanner[@]}" \
        --set-string image.tag=unused --set-string image.digest="$digest" \
        --set-string scanner.image.tag=unused --set-string scanner.image.digest="$digest"
    render_helm scanner-legacy "${scanner[@]}" \
        --set-string scanner.image=registry.example.invalid/arka-scanner:legacy-fixture

    echo 'Packaging and rendering Helm packaged'
    helm package "$chart" --version 2.0.0-rc.1 --app-version 2.1.0-rc.2 --destination "$render_dir"
    helm template verify-arka "$render_dir/arka-2.0.0-rc.1.tgz" --namespace verify-arka \
        "${scanner[@]}" > "$render_dir/helm-packaged.yaml"
fi

if [[ $has_yaml != true ]]; then
    exit 0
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


def expected_images(variant, app_version):
    server = f"ghcr.io/ccsert/arka:{app_version}"
    scanner = f"ghcr.io/ccsert/arka-scanner:{app_version}"
    if variant == "helm-image-tags":
        return ("registry.example.invalid/arka:registry-fixture",
                "registry.example.invalid/arka-scanner:scanner-fixture")
    if variant == "helm-image-digests":
        digest = "sha256:" + "0123456789abcdef" * 4
        return f"ghcr.io/ccsert/arka@{digest}", f"ghcr.io/ccsert/arka-scanner@{digest}"
    if variant == "helm-scanner-legacy":
        return server, "registry.example.invalid/arka-scanner:legacy-fixture"
    return server, scanner


def check_scanner(documents, name, server_env, variant, expected_image):
    scanner_docs = [doc for doc in documents if doc["metadata"]["name"] == name]
    deployment = select(scanner_docs, "Deployment")
    service = select(scanner_docs, "Service")
    policy = select([doc for doc in documents if doc["metadata"]["name"] == f"{name}-offline"], "NetworkPolicy")
    template = deployment["spec"]["template"]
    pod = template["spec"]
    container = named(pod["containers"], "scanner")
    check_security(pod, container)
    assert container["image"] == expected_image and ":0.5.0" not in container["image"], container["image"]
    if variant == "helm-scanner-legacy":
        assert "imagePullPolicy" not in container
    else:
        assert container["imagePullPolicy"] == ("Always" if variant == "helm-image-tags" else "IfNotPresent")

    labels = template["metadata"]["labels"]
    selector = deployment["spec"]["selector"]["matchLabels"]
    assert selector and selector.items() <= labels.items()
    assert service["spec"]["selector"] == selector
    assert policy["spec"]["podSelector"] == {"matchLabels": selector}
    assert policy["spec"]["policyTypes"] == ["Egress"] and policy["spec"]["egress"] == []
    assert named(server_env, "ARKA_SCANNER_URL")["value"] == f"http://{name}:8091"
    token = named(container["env"], "ARKA_SCANNER_TOKEN")["valueFrom"]["secretKeyRef"]
    assert token == {"name": "arka-scanner", "key": "token"}
    assert named(server_env, "ARKA_SCANNER_TOKEN")["valueFrom"]["secretKeyRef"] == token
    assert named(container["env"], "GRYPE_DB_AUTO_UPDATE")["value"] == "false"
    assert named(container["env"], "GRYPE_DB_MAX_ALLOWED_BUILT_AGE")["value"] == "120h"

    claim_name = "fixture-grype-db" if variant.startswith("helm-") else "arka-scanner-grype-db"
    assert named(pod["volumes"], "database")["persistentVolumeClaim"] == {"claimName": claim_name, "readOnly": True}
    db_mount = named(container["volumeMounts"], "database")
    assert db_mount["mountPath"] == "/var/lib/grype" and db_mount["readOnly"] is True
    if variant.startswith("helm-scanner-db-updater"):
        link = "active" if variant.endswith("-archive") else "current"
        for variable in ("GRYPE_DB_CACHE_DIR", "ARKA_SCANNER_GRYPE_DB_DIR"):
            assert named(container["env"], variable)["value"] == f"/var/lib/grype/{link}"
        check_scanner_updater(documents, name, labels, container, variant, claim_name)
    else:
        assert not {"GRYPE_DB_CACHE_DIR", "ARKA_SCANNER_GRYPE_DB_DIR"} & {env["name"] for env in container["env"]}
        assert not any(doc["kind"] == "CronJob" for doc in documents)

    annotations = template["metadata"]["annotations"]
    assert annotations["prometheus.io/scrape"] == "true"
    assert annotations["prometheus.io/path"] == "/metrics"
    assert annotations["prometheus.io/port"] == str(named(container["ports"], "http")["containerPort"]) == "8091"
    assert named(service["spec"]["ports"], "http") == {"name": "http", "port": 8091, "targetPort": "http"}
    assert container["livenessProbe"]["httpGet"] == {"path": "/healthz", "port": "http"}
    assert container["readinessProbe"]["httpGet"] == {"path": "/readyz", "port": "http"}
    assert not service["spec"].get("publishNotReadyAddresses", False)


def check_scanner_updater(documents, scanner_name, scanner_labels, scanner, variant, claim_name):
    name = f"{scanner_name}-db-updater"
    updater_docs = [doc for doc in documents if doc["metadata"]["name"] == name]
    account = select(updater_docs, "ServiceAccount")
    config = select(updater_docs, "ConfigMap")
    cron = select(updater_docs, "CronJob")["spec"]
    role = select(updater_docs, "Role", required=False)
    binding = select(updater_docs, "RoleBinding", required=False)
    policy = select(updater_docs, "NetworkPolicy", required=False)
    assert account["automountServiceAccountToken"] is False
    assert cron["concurrencyPolicy"] == "Forbid" and cron["schedule"] == "0 */12 * * *"
    assert cron["successfulJobsHistoryLimit"] == cron["failedJobsHistoryLimit"] == 2
    job = cron["jobTemplate"]["spec"]
    job_template = job["template"]
    pod = job_template["spec"]
    restart = variant == "helm-scanner-db-updater"
    rotate = named(pod["initContainers"] if restart else pod["containers"], "rotate")
    check_security(pod, rotate)
    assert pod["serviceAccountName"] == name and pod["restartPolicy"] == "Never"
    assert job["backoffLimit"] == 0 and job["activeDeadlineSeconds"] > 0
    assert named(pod["volumes"], "database")["persistentVolumeClaim"] == {"claimName": claim_name}
    assert named(rotate["volumeMounts"], "database") == {"name": "database", "mountPath": "/var/lib/grype"}
    assert named(pod["volumes"], "script")["configMap"]["name"] == name
    assert rotate["command"] == ["/bin/sh", "/etc/arka-db-updater/rotate.sh"]
    assert named(rotate["volumeMounts"], "script")["readOnly"] is True
    assert config["data"]["rotate.sh"] == Path("deploy/helm/arka/files/scanner-db-rotate.sh").read_text().rstrip("\n")
    env = {entry["name"]: entry for entry in rotate["env"]}
    assert env["DB_KEEP_RELEASES"]["value"] == "2" and env["DB_MAX_AGE_HOURS"]["value"] == "96"
    if variant.endswith("-archive"):
        assert env["DB_STAGING_DIR"]["value"] == "generations" and env["DB_CURRENT_LINK"]["value"] == "active"
        assert env["DB_ARCHIVE_URL"]["value"] == "https://mirror.example.invalid/grype.tar.gz"
        assert "GRYPE_DB_UPDATE_URL" not in env and not policy
        assert rotate["image"] == "registry.example.invalid/grype@sha256:" + "0123456789abcdef" * 4
        assert rotate["imagePullPolicy"] == "Always"
    else:
        assert rotate["image"] == scanner["image"] and rotate["imagePullPolicy"] == scanner["imagePullPolicy"]
        assert policy["spec"]["podSelector"]["matchLabels"] == job_template["metadata"]["labels"]
        assert policy["spec"]["policyTypes"] == ["Egress"]
        assert not job_template["metadata"]["labels"].items() <= scanner_labels.items()
        if restart:
            assert policy["spec"]["egress"] == [{"to": [{"ipBlock": {"cidr": "192.0.2.10/32"}}],
                                                 "ports": [{"protocol": "TCP", "port": 443}]}]
        else:
            assert policy["spec"]["egress"] == []
    if restart:
        assert env["GRYPE_DB_UPDATE_URL"]["value"] == "https://mirror.example.invalid/databases"
        assert env["HTTPS_PROXY"]["valueFrom"]["secretKeyRef"]["name"] == "fixture-proxy"
        assert env["SSL_CERT_FILE"]["value"] == "/etc/arka-db-ca/ca.crt"
        assert named(pod["volumes"], "db-ca")["configMap"]["name"] == "fixture-ca"
        assert role["rules"] == [{"apiGroups": ["apps"], "resources": ["deployments"],
                                  "resourceNames": [scanner_name], "verbs": ["patch"]}]
        assert binding["roleRef"] == {"apiGroup": "rbac.authorization.k8s.io", "kind": "Role", "name": name}
        assert binding["subjects"] == [{"kind": "ServiceAccount", "name": name, "namespace": "verify-arka"}]
        patcher = named(pod["containers"], "restart-scanner")
        assert named(patcher["env"], "SCANNER_DEPLOYMENT")["value"] == scanner_name
        assert named(patcher["volumeMounts"], "api")["readOnly"] is True
        assert {"serviceAccountToken": {"path": "token", "expirationSeconds": 3600}} in (
            named(pod["volumes"], "api")["projected"]["sources"])
    else:
        assert not role and not binding and not pod.get("initContainers")
        assert not any(volume["name"] == "api" for volume in pod["volumes"])
    assert not any(volume["name"] == "api" for volume in rotate["volumeMounts"])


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


def check_runtime(documents, variant, chart):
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
    app_version = "2.1.0-rc.2" if variant == "helm-packaged" else chart["appVersion"]
    server_image, scanner_image = expected_images(variant, app_version)
    assert server["image"] == server_image and ":0.5.0" not in server["image"], server["image"]
    if variant.startswith("helm-"):
        chart_version = "2.0.0-rc.1" if variant == "helm-packaged" else chart["version"]
        assert app["metadata"]["labels"]["app.kubernetes.io/version"] == app_version
        assert app["metadata"]["labels"]["helm.sh/chart"] == f"{chart['name']}-{chart_version}"
    if variant.startswith("helm-scanner") or variant in {"helm-image-tags", "helm-image-digests",
                                                        "helm-packaged", "kustomize-scanner"}:
        check_scanner(documents, f"{name}-scanner", env, variant, scanner_image)
    assert server["args"] == ["serve"]
    check_security(pod, server)
    tmp_size, storage_request, storage_limit = (
        ("4Gi", "4Gi", "5Gi") if variant == "helm-staging-budget" else ("2Gi", "2Gi", "3Gi")
    )
    tmp = named(pod["volumes"], "tmp")["emptyDir"]
    assert tmp == {"sizeLimit": tmp_size}, (variant, tmp)
    resources = server["resources"]
    assert resources["requests"]["ephemeral-storage"] == storage_request, variant
    assert resources["limits"]["ephemeral-storage"] == storage_limit, variant
    if variant == "helm-legacy-values":
        assert resources["requests"]["cpu"] == "375m", variant
    assert pod["terminationGracePeriodSeconds"] == 45
    for probe, expected in (("startupProbe", "health"), ("livenessProbe", "health/live"),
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
    assert token_ref["name"] == secret_name and token_ref["key"] == "ARKA_METRICS_AUTH_TOKEN"
    token_required = variant in {"helm-shared-metrics", "helm-dedicated-metrics", "helm-dedicated-metrics-existing-secret",
                                 "helm-metrics-auth-without-monitor"}
    if variant.startswith("helm-"):
        assert config_data["ARKA_METRICS_REQUIRE_AUTH"] == ("true" if token_required else "false")
    assert token_ref.get("optional", False) is not token_required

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
        if token_required:
            assert endpoint["authorization"] == {
                "type": "Bearer", "credentials": {"name": secret_name, "key": token_ref["key"]}
            }
        else:
            assert "authorization" not in endpoint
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
    uses_init_migration = variant.startswith("kustomize-") or variant in {"helm-dev", "helm-init"}
    assert (job is None) == uses_init_migration, "unexpected migration mode"
    if job:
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
    if variant in {"helm-shared-metrics", "helm-dedicated-metrics"}:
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
        assert resources["requests"] == {"cpu": "50m", "memory": "64Mi", "ephemeral-storage": storage_request}
    if variant == "kustomize-prod":
        assert app["metadata"]["namespace"] == "arka" and "replicas" not in app["spec"]
        assert hpa["spec"]["minReplicas"] == 3 and pdb and dedicated and not secrets
        assert config_data["ARKA_STORAGE_PRESIGN_REDIRECT"] == "true"
        assert config_data["ARKA_S3_PUBLIC_ENDPOINT"].startswith("https://")
        assert ingress["spec"]["tls"][0]["secretName"] == "arka-tls"
    return template["metadata"].get("annotations", {})


source_roots = (Path("deploy/kustomize"), Path("deploy/scanner/kustomize"))
source_paths = sorted(path for root in source_roots for pattern in ("*.yaml", "*.yml") for path in root.rglob(pattern))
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
chart, = read_yaml(Path("deploy/helm/arka/Chart.yaml"))
checksums = {}
for path in rendered:
    try:
        documents = [doc for doc in read_yaml(path) if doc is not None]
        identities = {
            (doc["apiVersion"], doc["kind"], doc["metadata"].get("namespace"), doc["metadata"]["name"])
            for doc in documents
        }
        assert len(documents) == len(identities), "duplicate resource identity"
        checksums[path.stem] = check_runtime(documents, path.stem, chart)
    except (AssertionError, KeyError, IndexError, StopIteration, TypeError,
            ValueError, yaml.YAMLError) as error:
        raise SystemExit(f"Invalid rendered manifests {path.stem}: {error}") from error
    print(f"Validated {path.stem} ({len(documents)} resources).")

if "helm-managed-rotation" in checksums:
    for annotation in ("checksum/config", "checksum/secret"):
        assert checksums["helm-managed-hook"][annotation] != checksums["helm-managed-rotation"][annotation], annotation
    print("Validated Helm ConfigMap and Secret checksum changes.")
if rendered:
    print(f"Deployment verification passed ({len(rendered)} rendered variants).")
PY
