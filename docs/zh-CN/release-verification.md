# 发行版验签与离线部署指南

从 **`v1.0.0-rc.1`** 起，Arka 每次发版都会构建一套版本完全统一、可复现的发布产物：双架构容器镜像、OCI Helm Chart、多平台服务端与独立 `arkactl` 归档，以及 Cosign Keyless OIDC 签名和**纯断网离线验签套件**，让外网下载与空气隔离内网搬运都能形成完整信任链。

---

## 1. 发版产物清单（`v1.0.0-rc.1`+）

注意区分版本号格式：Git Tag 和归档文件名带 `v` 前缀（如 `v1.0.0-rc.1`），容器镜像标签与 Helm Chart 版本不带 `v`（如 `1.0.0-rc.1`）。

| 产物类别 | 发布地址 / 文件名 | 平台与说明 |
| :--- | :--- | :--- |
| **Arka 服务端镜像** | `ghcr.io/ccsert/arka:<version>` | 双架构 OCI Index（`linux/amd64` + `linux/arm64`），附带 SBOM / SLSA Provenance 与 Cosign 签名 |
| **Arka 扫描器镜像** | `ghcr.io/ccsert/arka-scanner:<version>` | 双架构 OCI Index（`linux/amd64` + `linux/arm64`），内置 Syft + Grype，Cosign 签名 |
| **OCI Helm Chart** | `oci://ghcr.io/ccsert/charts/arka`（`--version <version>`）及 `arka-<version>.tgz` | 结构化 `image.*` / `scanner.image.*`；`tag: ""` 自动继承 `Chart.AppVersion`，`digest` 优先于 `tag` |
| **完整服务端归档** | `arka-<tag>-{linux,darwin}-{amd64,arm64}.tar.gz` | 内含 `bin/arka`、`bin/arkactl`、`console/dist/` 与 `BUILDINFO` |
| **独立 `arkactl`（Unix）** | `arkactl-<tag>-{linux,darwin}-{amd64,arm64}.tar.gz` | 轻量纯 CLI 归档（`bin/arkactl`、`BUILDINFO`） |
| **独立 `arkactl`（Windows）** | `arkactl-<tag>-windows-amd64.zip` | Windows 64 位独立 CLI 归档（`arkactl.exe`、`BUILDINFO`） |
| **校验和与离线信任资产** | `SHA256SUMS.txt`、`SHA256SUMS.txt.bundle`、`SHA256SUMS.txt.sig`、`SHA256SUMS.txt.pem`、`release-manifest.json`、`sigstore-trusted-root.json` | 全部 `.tar.gz`、`.zip`、`.tgz`、`release-manifest.json` 和 `sigstore-trusted-root.json` 均纳入 `SHA256SUMS.txt` |

> **Pre-release（`-rc.*`）规则**：任何包含连字符的版本号（例如 `v1.0.0-rc.1`）均标记为 Pre-release，**绝对不会移动 `:latest` 镜像标签或 GitHub Latest Release**。只有稳定版 `vX.Y.Z` 会单调推进 `:latest`。生产环境务必显式固定版本号或 `@sha256:...` 不可变摘要。

---

## 2. 联网环境在线验签

需要 `cosign`（v2/v3）、`jq` 和 `sha256sum`（macOS 使用 `shasum -a 256`）。

### A. 校验下载的归档与 Chart `.tgz`

将 `SHA256SUMS.txt`、`SHA256SUMS.txt.bundle`、`release-manifest.json` 以及你需要的平台归档下载到同一目录：

```bash
TAG="v1.0.0-rc.1"
VER="${TAG#v}"
BASE="https://github.com/ccsert/arka/releases/download/${TAG}"
mkdir -p arka-release && cd arka-release

curl -fsSLO "${BASE}/SHA256SUMS.txt"
curl -fsSLO "${BASE}/SHA256SUMS.txt.bundle"
curl -fsSLO "${BASE}/release-manifest.json"
curl -fsSLO "${BASE}/arka-${TAG}-linux-amd64.tar.gz"
curl -fsSLO "${BASE}/arka-${VER}.tgz"

# 1. 验证 SHA256SUMS.txt 的 Cosign Keyless OIDC 签名
cosign verify-blob \
  --bundle SHA256SUMS.txt.bundle \
  --certificate-identity "https://github.com/ccsert/arka/.github/workflows/release.yml@refs/tags/${TAG}" \
  --certificate-oidc-issuer "https://token.actions.githubusercontent.com" \
  SHA256SUMS.txt

# 2. 对照已验签的 SHA256SUMS.txt 核对所有本地文件哈希
sha256sum -c --ignore-missing SHA256SUMS.txt
```

### B. 校验 GHCR 双架构容器镜像签名

从已验签的 `release-manifest.json` 读取权威镜像摘要并逐一验证：

```bash
SERVER_REF="$(jq -er '.images.server | .repository + "@" + .digest' release-manifest.json)"
SCANNER_REF="$(jq -er '.images.scanner | .repository + "@" + .digest' release-manifest.json)"

for REF in "$SERVER_REF" "$SCANNER_REF"; do
  cosign verify \
    --certificate-identity "https://github.com/ccsert/arka/.github/workflows/release.yml@refs/tags/${TAG}" \
    --certificate-oidc-issuer "https://token.actions.githubusercontent.com" \
    "$REF"
done
```

---

## 3. 空气隔离环境纯离线验签（`scripts/verify-release-offline.sh`）

在完全断网的内网中，`cosign` 无法访问 Sigstore Fulcio、Rekor 或 TUF 根服务器。仓库自带 `scripts/verify-release-offline.sh`，使用 `sigstore-trusted-root.json` 与 `SHA256SUMS.txt.bundle` 完成**零外网依赖**的端到端校验。

### 第 1 步：在联网中转机打包发版资产与镜像

1. 下载该版本的全部 Release 资产（归档、`arka-<version>.tgz`、`SHA256SUMS.txt`、`SHA256SUMS.txt.bundle`、`release-manifest.json`、`sigstore-trusted-root.json`）：
   ```bash
   TAG="v1.0.0-rc.1"
   mkdir -p airgap-bundle/assets airgap-bundle/images
   gh release download "$TAG" --repo ccsert/arka --pattern '*' --dir airgap-bundle/assets
   ```
2. 使用 `cosign save` 将双架构镜像**连同 Cosign 签名**一并导出为本地 OCI 目录布局：
   ```bash
   SERVER_REF="$(jq -er '.images.server | .repository + "@" + .digest' airgap-bundle/assets/release-manifest.json)"
   SCANNER_REF="$(jq -er '.images.scanner | .repository + "@" + .digest' airgap-bundle/assets/release-manifest.json)"

   cosign save "$SERVER_REF" --dir airgap-bundle/images/arka
   cosign save "$SCANNER_REF" --dir airgap-bundle/images/arka-scanner
   ```
3. **带外确认信任根**：通过组织受控渠道确认 `sigstore-trusted-root.json`（或由可信主机 `cosign initialize` 导出），将 `airgap-bundle/` 与 `scripts/verify-release-offline.sh` 拷入隔离网。

### 第 2 步：在纯断网内网执行离线验签

以下命令全程不需要任何网络连接：

```bash
TRUSTED_ROOT="/trusted/path/sigstore-trusted-root.json"

# 1. 离线验证 SHA256SUMS.txt 签名、trusted-root 摘要绑定、release-manifest.json 及目录内所有归档
./scripts/verify-release-offline.sh \
  --dir ./airgap-bundle/assets \
  --trusted-root "$TRUSTED_ROOT"

# 2. 离线验证 Arka 服务端本地 OCI 布局（校验签名并核对摘要与 release-manifest.json 一致）
./scripts/verify-release-offline.sh \
  --dir ./airgap-bundle/assets \
  --trusted-root "$TRUSTED_ROOT" \
  --image ./airgap-bundle/images/arka

# 3. 离线验证 Arka 扫描器本地 OCI 布局
./scripts/verify-release-offline.sh \
  --dir ./airgap-bundle/assets \
  --trusted-root "$TRUSTED_ROOT" \
  --image ./airgap-bundle/images/arka-scanner
```

`verify-release-offline.sh` 严格执行四道防线：
- 使用 `--offline=true --trusted-root` + `SHA256SUMS.txt.bundle` 校验 `SHA256SUMS.txt` 的签名者身份（Arka Release Workflow Tag 正则）和 OIDC 签发方（`https://token.actions.githubusercontent.com`）。
- 校验 `release-manifest.json` 及目录中所有存在文件的 SHA-256（未下载的可选平台归档会自动跳过）。
- 核对 `--trusted-root` 文件的 SHA-256 与已验签 `release-manifest.json` 中 `.trustedRoot.sha256` 完全一致。
- 传入 `--image` 时，离线验证 OCI 镜像签名，并强制确认签名对应的 manifest digest 必须等于已验签 `release-manifest.json` 中的 `serverImageDigest` 或 `scannerImageDigest`。

### 第 3 步：搬运镜像至内网镜像库并安装本地 Chart

使用 `cosign load` 将已验证的镜像（连同签名）推送到内网镜像库（如 `registry.internal.example.com`）：

```bash
VER="1.0.0-rc.1"
cosign load --dir ./airgap-bundle/images/arka "registry.internal.example.com/arka/arka:${VER}"
cosign load --dir ./airgap-bundle/images/arka-scanner "registry.internal.example.com/arka/arka-scanner:${VER}"

# 可选：针对内网镜像库中的搬运引用再次执行离线验签
SERVER_DIGEST="$(jq -er '.serverImageDigest' ./airgap-bundle/assets/release-manifest.json)"
./scripts/verify-release-offline.sh \
  --dir ./airgap-bundle/assets \
  --trusted-root "$TRUSTED_ROOT" \
  --image "registry.internal.example.com/arka/arka@${SERVER_DIGEST}"
```

随后在 `values-prod.yaml` 中指定内网镜像仓库与不可变 `digest`，并使用已验签的本地 `arka-1.0.0-rc.1.tgz` 安装：

```yaml
image:
  repository: registry.internal.example.com/arka/arka
  digest: "sha256:<release-manifest 中的 serverImageDigest>"
scanner:
  image:
    repository: registry.internal.example.com/arka/arka-scanner
    digest: "sha256:<release-manifest 中的 scannerImageDigest>"
```

```bash
helm upgrade --install arka ./airgap-bundle/assets/arka-1.0.0-rc.1.tgz \
  -n arka -f values-prod.yaml --post-renderer ./arka-post-renderer --wait --timeout 10m
```

如需在隔离网中离线同步 Grype 漏洞库，见[独立扫描器与双阶段漏洞库轮换指南](guides/scanner.md)。
