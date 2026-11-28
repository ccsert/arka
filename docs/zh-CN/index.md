# Arka 简体中文文档

**Arka** 是面向 Sonatype Nexus Repository 3 平滑替换的云原生通用制品库。服务以 Go 1.26 单二进制交付，内嵌 React 19 管理台，使用 PostgreSQL 16 保存元数据，支持 S3、Azure Blob 和文件系统存储。26 种格式的官方客户端均已通过隔离验收。百万资产精确 SHA-256 查询实测 p95 为 1.58 ms，真实 Nexus OSS 3.76.1 迁移中 3,376 项资产全部通过 SHA-256 校验。[实测条件与复现命令](../../README.zh-CN.md#为什么选择-arka)

[默认文档首页](../index.md) · [English README](../../README.md) · **简体中文**

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../assets/diagrams/arka-architecture-dark.svg">
  <img src="../assets/diagrams/arka-architecture-light.svg" alt="Arka 四层架构。原生客户端和 CI 经入口与鉴权访问无状态副本，副本连接 PostgreSQL、Blob 存储和独立扫描器。" width="1280">
</picture>

## 按任务阅读

| 手册 | 适用场景 |
| --- | --- |
| [中文文档首页](index.md) | 查找手册、格式指南、架构和 API 参考。 |
| [1 分钟快速开始](quickstart.md) | 本机启动 Quickstart，建立第一个仓库，验证发布、拉取和数据持久化，或搭建只读 Demo。 |
| [生产部署与存储](deployment.md) | 部署二进制、Docker 或 Kubernetes，配置 PostgreSQL 高可用、存储池、TLS 和下载卸载。 |
| [Nexus 3 迁移与切换](migration-nexus3.md) | 预检、重建拓扑、治理对账、逐项重试、增量同步、CI 门禁与回滚。 |
| [供应链安全、权限与代理治理](security-and-governance.md) | 配置身份认证、委托权限、内容选择器、路由规则、缓存与离线扫描。 |
| [运维、清理与 arkactl](operations-and-cli.md) | 查 CLI、看用量和指标、预演清理、演练恢复并复跑验收。 |

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../assets/diagrams/arka-nexus3-cutover-dark.svg">
  <img src="../assets/diagrams/arka-nexus3-cutover-light.svg" alt="Nexus 3 五阶段切换。源站在线，依次执行预检、全量导入、逐项重试与增量同步，并在通过 CI 门禁后切流。" width="1280">
</picture>

## 格式与扫描器接入

在管理台按需创建 Hosted（内部发布）、Proxy（缓存上游）和 Group（统一读取入口）。阅读对应指南，按示例验证原生客户端、仓库和成员权限、冷缓存解析及摘要。扫描器是独立的供应链服务。

| 范围 | 接入指南 |
| --- | --- |
| Core | [Maven](guides/maven.md) · [npm](guides/npm.md) · [PyPI](guides/pypi.md) · [OCI / Docker](guides/oci.md) |
| Wave 2 | [Go](guides/go.md) · [Cargo](guides/cargo.md) · [Helm](guides/helm.md) · [NuGet](guides/nuget.md) · [RubyGems](guides/rubygems.md) · [APT](guides/apt.md) · [RPM](guides/rpm.md) · [Conan](guides/conan.md) · [Alpine](guides/alpine.md) · [Composer](guides/composer.md) · [Dart / Pub](guides/pub.md) · [OHPM](guides/ohpm.md) |
| Wave 3 | [Raw](guides/raw.md) · [Ansible Galaxy](guides/ansible.md) · [CocoaPods](guides/cocoapods.md) · [Conda / Mamba](guides/conda.md) · [R / CRAN](guides/cran.md) · [Git LFS](guides/gitlfs.md) · [Hex](guides/hex.md) · [Hugging Face](guides/huggingface.md) · [Swift](guides/swift.md) · [Terraform](guides/terraform.md) |
| 独立扫描器 | [arka-scanner、Syft 与 Grype 离线漏洞库](guides/scanner.md) |

## 管理台实景

| 仓库浏览与 CycloneDX / SPDX SBOM（浅色） | 下载隔离与 Group 证据复用（深色） |
| --- | --- |
| ![仓库浏览与 SBOM](../assets/screenshots/01-console-overview-and-sbom-light.png) | ![供应链策略与 Group 证据](../assets/screenshots/02-proxy-governance-and-csel-dark.png) |

| Nexus 3 切换就绪与 CI 门禁（浅色） | 集群观测与独立扫描器（深色） |
| --- | --- |
| ![Nexus 3 切换就绪工作台](../assets/screenshots/03-nexus-cutover-dashboard-light.png) | ![集群观测与扫描器](../assets/screenshots/04-platform-scanner-and-pools-dark.png) |

## 参考资料

- [系统架构](../ARCHITECTURE.md) · [规模与性能调优](../PERFORMANCE.md) · [版本路线图](../ROADMAP.md)
- [OpenAPI 3.1 契约](../../api/openapi.json) · [管理 API 稳定性](../API_STABILITY.md) · [Nexus 3 兼容设计 ADR](../adr/0001-nexus3-compat-adapter.md)
- [Azure Blob 存储池](../guides/azure-blob.md) · [文件系统下载卸载](../guides/filesystem-offload.md)
- [贡献指南](../../CONTRIBUTING.md) · [社区行为准则](../../CODE_OF_CONDUCT.md) · [安全政策](../../SECURITY.md) · [变更日志](../../CHANGELOG.md)
