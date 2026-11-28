# Arka 文档

[简体中文文档](zh-CN/index.md) · [English README](../README.md)

**Arka** 是面向 Sonatype Nexus Repository 3 平滑替代的云原生全生态制品库（Go 1.26 单二进制 + PostgreSQL 16 + S3/Azure/FS + React 19 Console）：空载内存 **35 MiB RSS**、**26/26 官方客户端全通过**、百万资产精确 SHA-256 检索 **p95 1.58 ms**、真实 Nexus OSS 3.76.1 **3,376 资产 100% SHA-256 无损切流**。

- [本地 Quickstart](quickstart.md) · [自托管 Demo 与文档站](DEMO_AND_DOCS.md)
- [部署手册](../deploy/README.md) · [运维手册](OPERATIONS.md) · [性能调优](PERFORMANCE.md)
- [OpenAPI 契约](../api/openapi.json) · [API 稳定性](API_STABILITY.md)
- [系统架构](ARCHITECTURE.md) · [路线图](ROADMAP.md)
- [独立扫描器 Sidecar](guides/scanner.md) · [Azure Blob 存储池](guides/azure-blob.md) · [文件系统直链卸载](guides/filesystem-offload.md)

## 系统架构与 Nexus 3 切换

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/diagrams/arka-architecture-dark.svg">
  <img src="assets/diagrams/arka-architecture-light.svg" alt="Arka 四层架构。客户端流量经过入口和鉴权进入无状态副本，连接 PostgreSQL、Blob 存储与独立扫描器。" width="1280">
</picture>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/diagrams/arka-nexus3-cutover-dark.svg">
  <img src="assets/diagrams/arka-nexus3-cutover-light.svg" alt="Nexus 3 五阶段切换。源站在线，依次执行预检、全量导入、逐项重试与增量同步，最后通过 CI 门禁切流。实测校验 3,376 项，RSS 峰值 51 MiB。" width="1280">
</picture>

部署与分层设计见[架构手册](ARCHITECTURE.md)，切换和回滚步骤见[运维手册](OPERATIONS.md)。可用 [Nexus 3 实机验证脚本](../scripts/verify-nexus3-live-migration.sh)复跑校验。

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

## 社区、安全与版本

- [贡献指南](../CONTRIBUTING.md) · [社区行为准则](../CODE_OF_CONDUCT.md)
- [安全政策与私密漏洞报告](../SECURITY.md) · [版本变更日志](../CHANGELOG.md)
