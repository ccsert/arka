# Arka 文档

**Arka** 是面向 Sonatype Nexus Repository 3 平滑替代的云原生全生态制品库（Go 1.26 单二进制 + PostgreSQL 16 + S3/Azure/FS + React 19 Console）：空载内存 **35 MiB RSS**、**26/26 官方客户端全通过**、百万资产精确 SHA-256 检索 **p95 1.58 ms**、真实 Nexus OSS 3.76.1 **3,376 资产 100% SHA-256 无损切流**。

- [本地 Quickstart](quickstart.md) · [自托管 Demo 与文档站](DEMO_AND_DOCS.md)
- [部署手册](../deploy/README.md) · [运维手册](OPERATIONS.md) · [性能调优](PERFORMANCE.md)
- [OpenAPI 契约](../api/openapi.json) · [API 稳定性](API_STABILITY.md)
- [系统架构](ARCHITECTURE.md) · [路线图](ROADMAP.md)
- [独立扫描器 Sidecar](guides/scanner.md) · [Azure Blob 存储池](guides/azure-blob.md) · [文件系统直链卸载](guides/filesystem-offload.md)

## Console 实景预览（Precision Vault Cobalt）

| 仓库浏览与 CycloneDX / SPDX SBOM 检视（浅色） | 供应链安全隔离与 Group 跨成员证据复用（深色） |
|---|---|
| ![仓库浏览与 SBOM 检视](assets/screenshots/01-console-overview-and-sbom-light.png) | ![安全策略与 Group 复用](assets/screenshots/02-proxy-governance-and-csel-dark.png) |

| Nexus 3 逐仓切换就绪仪表板与 CI 门禁（浅色） | 集群观测、独立扫描器 Sidecar 与兼容层状态（深色） |
|---|---|
| ![Nexus 3 切换就绪仪表板](assets/screenshots/03-nexus-cutover-dashboard-light.png) | ![平台观测与扫描器 Sidecar](assets/screenshots/04-platform-scanner-and-pools-dark.png) |

## 26 种格式接入指南

| 客户端矩阵 | 指南 |
|---|---|
| Core | [Maven](guides/maven.md) · [npm](guides/npm.md) · [PyPI](guides/pypi.md) · [OCI / Docker](guides/oci.md) |
| Wave 2 | [Go](guides/go.md) · [Cargo](guides/cargo.md) · [Helm](guides/helm.md) · [NuGet](guides/nuget.md) · [RubyGems](guides/rubygems.md) · [APT](guides/apt.md) · [RPM](guides/rpm.md) · [Conan](guides/conan.md) · [Alpine](guides/alpine.md) · [Composer](guides/composer.md) · [Dart / Pub](guides/pub.md) · [OHPM](guides/ohpm.md) |
| Wave 3 | [Raw](guides/raw.md) · [Ansible Galaxy](guides/ansible.md) · [CocoaPods](guides/cocoapods.md) · [Conda / Mamba](guides/conda.md) · [R / CRAN](guides/cran.md) · [Git LFS](guides/gitlfs.md) · [Hex](guides/hex.md) · [Hugging Face](guides/huggingface.md) · [Swift](guides/swift.md) · [Terraform](guides/terraform.md) |
