[English](./README.md) · **简体中文**

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/brand/arka-readme-banner-dark.svg">
  <img src="docs/assets/brand/arka-readme-banner-light.svg" alt="Arka 通用制品库。单个 Go 二进制，支持 26 种制品格式，基于 PostgreSQL 提供高性能检索。" width="1280">
</picture>

[![Go 1.26](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)](./go.mod)
[![PostgreSQL 16](https://img.shields.io/badge/PostgreSQL-16-4169E1?logo=postgresql&logoColor=white)](./internal/store/postgres/)
[![支持 26 种格式，26 个官方客户端通过验证](https://img.shields.io/badge/Formats-26%20%C2%B7%2026%2F26%20Official%20CLIs%20Verified-10B981)](#26-种格式与原生客户端验证)
[![容器镜像](https://img.shields.io/badge/Alpine%20Image-~36--45%20MB-2563EB)](./Dockerfile)
[![空载内存](https://img.shields.io/badge/Idle%20RSS-35%20MiB-2563EB)](#为什么选择-arka)
[![OpenAPI 3.1](https://img.shields.io/badge/OpenAPI-3.1%20Code--First-6BA539)](./api/openapi.json)
[![Apache-2.0 许可证](https://img.shields.io/badge/License-Apache%202.0-blue.svg)](LICENSE)

[安装与快速开始](#安装与快速开始) · [管理台](#管理台实景) · [系统架构](#系统架构) · [Nexus 3 切换](#nexus-3-切换) · [格式指南](#26-种格式与原生客户端验证) · [在线文档](https://ccsert.github.io/arka/zh-CN/)

**Arka** 是一款采用洁净室方式独立实现的云原生通用制品库，设计目标是平滑替换 **Sonatype Nexus Repository 3**。服务以单个 Go 二进制交付，使用 PostgreSQL 16，支持 S3、Azure Blob、GCS 和文件系统存储，并内嵌 React 19 管理台。

---

## 为什么选择 Arka

Arka 以格式无关的 Go 微内核替代动辄数 GB 的 JVM 制品库，直接从代码生成 OpenAPI 3.1 契约，支持零拷贝下载卸载，并在 Nexus 3 切换时默认阻断未通过校验的仓库。

下表为本仓库在 Apple Silicon 上使用 Linux 容器、PostgreSQL 16.14 和 RustFS 1.0.4 进行的隔离基准测试及黑盒验收结果。可按对应脚本和实现复核。

| 项目 | 实测结果 | 测试范围 |
| :--- | :--- | :--- |
| **内存占用** | 空载 RSS **35 MiB**，在线迁移 3,356 项资产期间峰值 **50.95 MiB** | Linux Arka 二进制，5 个异步工作线程。[实机迁移脚本](scripts/verify-nexus3-live-migration.sh) |
| **镜像与管理台体积** | Alpine 镜像 **约 36–45 MB**，管理台入口 **69.35 kB gzip**（首屏框架和依赖共 **221.90 kB gzip**，Vite 告警 0 条） | 多阶段构建，React 19 按路由拆包（`make console-build`）。[Dockerfile](Dockerfile) |
| **精确 SHA-256 查询** | **p95 1.58 ms**（773.6 ops/s） | PostgreSQL 16.14，1,000 个仓库、100 万项资产。[性能脚本](scripts/perf/run_ab_bench.sh) |
| **低频关键词全局搜索** | **p95 3.96 ms**（较加索引前快 **261 倍**） | `/api/v1/search` 通过 trigram 索引和 RBAC 过滤检索 100 万项资产。[性能脚本](scripts/perf/run_ab_bench.sh) |
| **千仓列表与热点仓库统计** | 1,000 仓列表 **p95 12.08 ms**（快 **184 倍**），25 万项资产仓库的统计 **p95 0.18 ms**（快 **225 倍**） | 增量物化统计和索引化列表。[性能脚本](scripts/perf/run_ab_bench.sh) |
| **热索引 `304` 再验证** | APT、RPM、Helm、PyPI、npm **3.41–4.17 µs**，对象存储打开次数为 **0** | 按修订号索引的 singleflight 元数据缓存。[缓存实现](internal/spi/metadata_cache.go) |
| **S3 分片与大包发布** | 32 MiB 并行 S3 PUT **304.28 MB/s**，npm 发布 128 MiB 时堆内存 **132 KB**（原为 892 MB） | 流式计算摘要，并行 `SectionReader` 上传。[分片实现](internal/storage/s3/multipart.go) |
| **原生客户端覆盖** | **26 / 26 官方客户端通过**，失败和跳过均为 0 | 每批在独立 Quickstart 实例上运行。[客户端矩阵](scripts/cli-matrix-all.sh) |
| **真实大型项目安装** | 754 节点的 `npm ci`，双并发热缓存 **6.55 s**，隔离断网 **3.79 s**，上游调用 **0** 次 | npm、pnpm、Yarn、Go + sumdb、PyPI 和 Maven 实际项目。[真实项目验收](scripts/verify-real-projects.sh) |
| **Nexus OSS 3.76.1 实机切换** | **3,376 / 3,376 项资产通过 SHA-256 校验**，增量同步 **4.64 s**，重试无重复拉取 | 真实 `sonatype/nexus3:3.76.1` 容器，含旧 CI 地址切换。[实机迁移脚本](scripts/verify-nexus3-live-migration.sh) |

---

## 管理台实景

内嵌的管理台采用 Precision Vault Cobalt 设计，基于 React 19、Tailwind v4 和 Radix UI，提供浅色与深色主题、按路由拆包、严格 TypeScript 和生成式 Zod SDK，以及完整的 `en-US` / `zh-CN` 界面。

<table>
  <tr>
    <td width="50%">
      <img src="docs/assets/screenshots/01-console-overview-and-sbom-light.png" alt="Arka 仓库浏览和 CycloneDX / SPDX SBOM 检视（浅色）" />
      <p align="center"><sub><b>仓库浏览与 SBOM 检视（浅色）</b> · 按目录或包浏览，查看制品来源、签名状态和 CycloneDX 1.5 / SPDX 2.3 文档。</sub></p>
    </td>
    <td width="50%">
      <img src="docs/assets/screenshots/02-proxy-governance-and-csel-dark.png" alt="Arka 供应链安全策略、下载隔离与 Group 证据复用（深色）" />
      <p align="center"><sub><b>供应链策略与 Group 复用（深色）</b> · 下载隔离默认拒绝，支持 CVE / GHSA 允许列表，按 SHA-256 在成员间复用扫描证据。</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <img src="docs/assets/screenshots/03-nexus-cutover-dashboard-light.png" alt="Arka Nexus 3 切换就绪仪表板和 arkactl CI 门禁（浅色）" />
      <p align="center"><sub><b>Nexus 3 切换工作台（浅色）</b> · 逐仓展示 <code>verified / manual_required / blocked</code> 状态，给出 JEXL 和 HTTP 502 处理建议，提供 <code>arkactl</code> CI 门禁。</sub></p>
    </td>
    <td width="50%">
      <img src="docs/assets/screenshots/04-platform-scanner-and-pools-dark.png" alt="Arka 平台观测、独立扫描器与 Nexus 3 兼容适配器（深色）" />
      <p align="center"><sub><b>平台观测与独立扫描器（深色）</b> · 查看集群就绪状态、302 预签名和缓存命中指标、<code>arka-scanner</code> 容量水位以及 Nexus 3 兼容状态。</sub></p>
    </td>
  </tr>
</table>

---

## 系统架构

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/diagrams/arka-architecture-dark.svg">
  <img src="docs/assets/diagrams/arka-architecture-light.svg" alt="Arka 四层架构。原生客户端和 CI 经入口与鉴权访问无状态副本，副本连接 PostgreSQL、Blob 存储和独立扫描器。" width="1280">
</picture>

<details>
<summary>查看 Mermaid 架构图源文件</summary>

```mermaid
flowchart LR
    CLI["26 种原生客户端\n(Maven / npm / pip / Docker / Go / Cargo / APT / RPM / ...)"]
    LegacyCI["旧版 Nexus 3 CI 脚本\n(/service/rest/v1/*)"]
    UI["浏览器 / arkactl CLI"]

    subgraph Arka["Arka 单二进制（Go 1.26 微内核）"]
        Proto["协议数据面\n/repository/{repo}/... + /v2/*"]
        Compat["Nexus 3 兼容适配器\n(internal/compat/nexus3 · 12 条路由 · 默认关闭)"]
        API["管理 API (/api/v1)\nHuma v2 代码生成 OpenAPI 3.1 + 内嵌 React 19 管理台"]
        Kernel["格式无关内核\nRBAC · Portable CSEL · 路由规则 · 代理治理 · 迁移"]
        Proto --> Kernel
        Compat --> Kernel
        API --> Kernel
    end

    subgraph State["权威状态与高可用"]
        PG["PostgreSQL 16\n元数据 · 迁移 advisory lock · LISTEN/NOTIFY · SKIP LOCKED 作业"]
    end

    subgraph Storage["零拷贝下载卸载"]
        S3["S3 / RustFS\n302 预签名下载"]
        Azure["Azure Blob Storage\n静态密钥 / SAS / 托管身份"]
        FS["本地文件系统\nX-Accel-Redirect / X-Sendfile"]
    end

    subgraph Security["独立供应链扫描服务"]
        Scanner["arka-scanner Sidecar\nSyft SBOM + Grype 离线漏洞库 · 并发与磁盘保护"]
    end

    CLI --> Proto
    LegacyCI -. "ARKA_NEXUS3_COMPAT_ENABLED=true" .-> Compat
    UI --> API

    Kernel <--> PG
    Kernel <--> S3
    Kernel <--> Azure
    Kernel <--> FS
    Kernel <--> Scanner
```

</details>

### Nexus 3 切换

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/diagrams/arka-nexus3-cutover-dark.svg">
  <img src="docs/assets/diagrams/arka-nexus3-cutover-light.svg" alt="Nexus 3 五阶段切换。源站在线，经过预检、全量导入、逐项重试和增量同步，最后由 CI 就绪门禁放行切换。实测 3,376 项资产均通过 SHA-256 校验，RSS 峰值约 51 MiB。" width="1280">
</picture>

按手册执行切换与回滚，或用实机脚本在隔离环境中重跑验收。[切换手册](docs/zh-CN/migration-nexus3.md) · [实机迁移脚本](scripts/verify-nexus3-live-migration.sh)

---

## 安装与快速开始

先按你的实际场景选择一条安装路径，每条路径彼此独立、命令可直接复制运行：

| 路径 | 适用场景 | 关键命令 / 入口 | 完整指南 |
| :--- | :--- | :--- | :--- |
| **路径 A · 本机 3 分钟体验（Docker Compose）** | 本机拉起 PostgreSQL 16 + RustFS + 管理台（`127.0.0.1:18080`，`admin` / `arka-admin-dev`） | `ARKA_IMAGE=ghcr.io/ccsert/arka:1.4.0 ./scripts/quickstart.sh --verify`（源码构建用 `--build --verify`） | [安装与快速开始 · 路径 A](docs/zh-CN/quickstart.md#path-a) |
| **路径 B · 单机 / VM 部署（二进制 + PG 16）** | 无 Kubernetes 的 Linux / macOS 主机（`arka-v1.4.0-*.tar.gz` + PG 16 + `ARKA_CREDENTIAL_KEY`） | 下载归档 → 核对 `SHA256SUMS.txt` → `arka migrate` → `arka serve` → `GET /api/v1/ready` | [安装与快速开始 · 路径 B](docs/zh-CN/quickstart.md#path-b) |
| **路径 C · 生产 Kubernetes（OCI Helm Chart）** | 多副本高可用、外置 PostgreSQL 16 + S3/RustFS/Azure + Ingress TLS + 可选 `arka-scanner` 与漏洞库自动轮换 | `helm upgrade --install arka oci://ghcr.io/ccsert/charts/arka --version 1.4.0 -n arka -f values-prod.yaml --post-renderer ./arka-post-renderer` | [生产 Kubernetes 部署](docs/zh-CN/deployment.md) |
| **路径 D · 仅安装客户端 `arkactl`** | Linux / macOS / **Windows（`amd64.zip`）** 运维与 CI 节点管理已有 Arka 服务 | 下载 `arkactl-v1.4.0-*` → 验签 → `arkactl --url https://... login` | [安装与快速开始 · 路径 D](docs/zh-CN/quickstart.md#path-d) |

> **Pre-release 与断网离线验签**：双架构镜像（`linux/amd64` + `linux/arm64`）发布至 `ghcr.io/ccsert/arka:<version>` 与 `ghcr.io/ccsert/arka-scanner:<version>`。**`-rc.*` 预发布版绝不移动 `:latest`**，生产请务必固定版本或 `@sha256:...` 摘要。联网 Cosign 验签与纯断网离线验签（`scripts/verify-release-offline.sh`）见[发行版验签与离线部署指南](docs/zh-CN/release-verification.md)。

### 启动后 10 秒验证建仓与推拉包

```bash
BASE="http://127.0.0.1:18080"
curl -fsS -u admin:arka-admin-dev -H 'Content-Type: application/json' \
  -d '{"name":"my-raw","format":"raw","type":"hosted"}' "$BASE/api/v1/repositories"
printf 'hello from Arka\n' | curl -fsS -u admin:arka-admin-dev -T - "$BASE/repository/my-raw/hello.txt"
curl -fsS -u admin:arka-admin-dev "$BASE/repository/my-raw/hello.txt"
```

### 贡献者开发与只读演示

- **本地开发环路**：`make db-up` → `make run-rustfs`（或 `make run`）→ `make verify`。
- **自托管只读 Demo 与静态文档站**：见 [docs/zh-CN/DEMO_AND_DOCS.md](docs/zh-CN/DEMO_AND_DOCS.md)。

---

## 架构原则

1. **单版本管理 API 与代码定义的唯一契约（`/api/v1`）**。Huma v2 运行于标准 `net/http`。Go 结构体及验证标签生成 OpenAPI 3.1（`api/openapi.json`），并驱动管理台 TypeScript SDK 和 Zod schema 生成。`arkactl` 直接复用 `pkg/api` 和 `pkg/client`。
2. **微内核与插件 SPI（`internal/spi`）**。内核管理 `Repository`（Hosted、Proxy、Group）、`Artifact`、`Asset`、`Blob`、`Grant`、`Event` 和 `MigrationJob`。格式行为由插件实现，内核无需逐格式 `switch`，PostgreSQL 无需格式专用 `CHECK` 约束。
3. **平滑替换 Nexus 3**。数据面原生支持 `/repository/{repo}/...`，沿用 Basic/Bearer 认证并统一解析 Hosted、Proxy 与 Group。满足仓库名、路径和认证等兼容条件的 CI 只需切换主机名。通过 `ARKA_NEXUS3_COMPAT_ENABLED=true` 可选启用 `/service/rest/v1/*` 入站适配器（`internal/compat/nexus3`，12 条白名单路由）。
4. **内置迁移引擎**。`MigrationSource` SPI 支持 Nexus 3 健康与拓扑预检、`preserve_topology` 建仓、可恢复的 SHA-256 同步、CSEL/RBAC 严格对账、`retry-failed` 逐项重试、按水位增量同步以及 `arkactl migration cutover-check` CI 门禁。
   普通导入会持续补位搬运相互独立的摘要寻址对象；复合记录和可变引用仍按顺序处理。同一 S3 服务的 OCI blob 可通过运维清单开启校验复制。见[迁移吞吐与验收](docs/zh-CN/migration-nexus3.md#迁移吞吐与验收)。
5. **单一持久化实现**。使用 PostgreSQL（`pgx/v5`）持久化，内嵌 SQL 迁移由 advisory lock 串行执行。

---

## 功能全景（`v1.4.0`–`v1.2+`）

- **26 个独立格式插件**。覆盖 Hosted、Proxy 和 Group，按驱动能力启用：包括 `raw`、`maven`、`npm`、`pypi`、`oci`（Docker/OCI v2）、`go`（含离线 `sumdb` 代理）、`cargo`、`helm`、`conan`、`nuget`（v3）、`apt`（Debian/Ubuntu + OpenPGP 自动刷新）、`rpm`（YUM/DNF + 分拆索引 + OpenPGP）、`composer`（Packagist v2）、`rubygems`、`huggingface`（AI 模型 + Git LFS）、`alpine`（APK）、`conda`、`terraform`（Provider 与 Module）、`ohpm`（OpenHarmony）、`gitlfs`、`pub`（Dart/Flutter v2）、`swift`（SE-0292）、`cocoapods`（CDN Trunk）、`cran`（R）、`ansible`（Galaxy v3）和 `hex`（Elixir/Erlang）。
- **统一双架构交付与离线验签**。双架构（`linux/amd64` + `linux/arm64`）`ghcr.io/ccsert/arka` 与 `arka-scanner` 镜像、OCI Helm Chart（`oci://ghcr.io/ccsert/charts/arka`）、Unix + Windows 独立 `arkactl` 归档、Cosign Keyless OIDC 签名，以及零外网 `scripts/verify-release-offline.sh` 离线校验。
- **云原生数据面、存储与高可用**。RustFS/S3 302 预签名、Azure Blob 存储池（静态密钥、SAS、托管身份）、文件系统 `X-Accel-Redirect` / `X-Sendfile` 零拷贝卸载、HTTP `Range`（206）/`ETag`（304）、分设 TTL 与发布冷却期、流式代理下载、出站代理、Routing Rules、存储池热更新与容量配额（HTTP 507）、PostgreSQL `LISTEN/NOTIFY` 跨副本失效与 `FOR UPDATE SKIP LOCKED` 异步任务、Maven/OCI 语义化及 RE2 保留规则、Blob GC、Prometheus `/metrics`、Grafana 仪表板与 OTLP 追踪。
- **供应链安全、漏洞库自动轮换与 SBOM 许可证门禁**。Teams 角色继承、Portable CSEL、OIDC PKCE + 纯 Go RFC 4511 LDAP/AD、独立 `arka-scanner` Sidecar（只读漏洞库 + 零外网 `egress: []`、双阶段 `scanner.dbUpdater` CronJob 原子轮换保留 `keepReleases: 2` 代际、`/readyz` 503 时 `/metrics` 仍 200 并暴露 96h 预警指标）、Group SHA-256 证据复用、下载隔离、**SBOM 许可证合规门禁**（`off`/`audit`/`enforce`，纯 Go SPDX 2.3 支持 `AND`/`OR`/`WITH`/`LicenseRef` 与带过期时间豁免）、Cosign/DSSE 验签与 OpenPGP 分阶段密钥轮换。
- **Nexus 3 零停机切换**。健康与拓扑预检、`preserve_topology` 建仓、可恢复的多格式 SHA-256 同步、切换就绪工作台（`verified` / `manual_required` / `blocked`）、逐项 `retry-failed`、按水位增量同步、`arkactl migration cutover-check --source-wide`，以及按需启用的 `/service/rest/v1/*` 适配器。
- **白标品牌配置、双层全面审计与统一质感管理台（`v1.2`）**。支持自定义网站名称、副标题与亮/暗双主题 Logo（`GET`/`PUT`/`DELETE /api/v1/system/branding`、`arkactl branding`、**平台与运维 → 品牌与外观**实时双主题预览）；双层审计拦截（领域精细审计 + Huma 安全网兜底 + 限流 `401/403` 越权拒绝记录，绝不落盘密码/密钥）；语义化审计日志页（90+ 中英文动作标签、操作摘要、结构化详情与可折叠 JSON）；全站统一满宽 `PageHeader`/`SectionToolbar`/`SegmentedControl` 布局原语，以及极简 50/50 亮/暗双主题分屏登录页。

---

## 26 种格式与原生客户端验证

在 `6eb3006` 和 `a2060ba` 补齐原生协议、以 `57d38b8` 加固黑盒测试后，使用各生态官方客户端在隔离 Quickstart（PostgreSQL 16 + RustFS）上完成验证。结果为 **26 / 26 通过，失败和跳过均为 0**。

| 生产接入指南 | 原生客户端 | 结果 | 验收链路 |
| :--- | :--- | :---: | :--- |
| [Maven](docs/zh-CN/guides/maven.md) | Maven 3.9 | **通过** | 发布 release 和时间戳 SNAPSHOT，从 Hosted 与 Group 解析，运行离线 `go-offline` 和 Spring Boot / JUnit 5 测试。 |
| [npm](docs/zh-CN/guides/npm.md) | npm / pnpm / Yarn | **通过** | 发布带 scope 的包，协商精简 install-v1 元数据，核对 lockfile SRI，执行 754 节点并发和隔离断网安装。 |
| [PyPI](docs/zh-CN/guides/pypi.md) | Twine / pip | **通过** | 上传 wheel 与 sdist，流式处理 multipart，隔离验证冷缓存、热缓存及离线 `pip install` 和 `pip check`。 |
| [OCI / Docker](docs/zh-CN/guides/oci.md) | crane / Docker | **通过** | 推送、按 digest 拉取、逐字节比对 rootfs、按清单引用关系验证保留策略。 |
| [Go](docs/zh-CN/guides/go.md) | Go 1.26 | **通过** | 上传 info/mod/zip，通过 `GOPROXY`、`GOSUMDB` 获取依赖与 sumdb tile 并验证离线路径，完成 `go mod download all` 和构建。 |
| [Cargo](docs/zh-CN/guides/cargo.md) | Cargo 1.85 | **通过** | 通过 sparse registry 发布，空缓存下载、离线执行、撤回并核对索引。 |
| [Helm](docs/zh-CN/guides/helm.md) | Helm 3.17 | **通过** | 打包与 multipart 上传，`helm repo add/update`，按版本拉取并比对字节。 |
| [NuGet](docs/zh-CN/guides/nuget.md) | .NET SDK 8.0 | **通过** | 原生 `dotnet nuget push`，冷缓存 restore 并比对字节。 |
| [RubyGems](docs/zh-CN/guides/rubygems.md) | RubyGems 3.6 | **通过** | 构建、认证后 `gem push`，从配置的源拉取并比对字节。 |
| [APT](docs/zh-CN/guides/apt.md) | APT 2.6 | **通过** | 构建和上传 `.deb`，生成并刷新签名或未签名索引，用 `apt-get` 下载指定版本。 |
| [RPM](docs/zh-CN/guides/rpm.md) | DNF 5.2 / rpm | **通过** | 上传 RPM，生成分拆元数据索引，`dnf makecache`、下载并核对包标识。 |
| [Conan](docs/zh-CN/guides/conan.md) | Conan 2.22 | **通过** | 原生登录与上传，按引用冷缓存下载并比对二进制。 |
| [Alpine](docs/zh-CN/guides/alpine.md) | apk-tools 2.14 | **通过** | 上传 APK、生成 `APKINDEX.tar.gz`、拉取并比对字节。 |
| [Composer](docs/zh-CN/guides/composer.md) | Composer 2.11 | **通过** | 上传 dist ZIP，禁用 Packagist 后经 v2 `/p2/` 解析，核对锁文件和内容。 |
| [Dart / Pub](docs/zh-CN/guides/pub.md) | Dart 3.14 | **通过** | 上传 tarball，在空 `PUB_CACHE` 中解析并执行导入该包的代码。 |
| [OHPM](docs/zh-CN/guides/ohpm.md) | 华为 OHPM 5.0 | **通过** | 认证后上传 HAR，检查包元数据，通过官方 `ohpm install` 验证字节。 |
| [Raw](docs/zh-CN/guides/raw.md) | curl 8.x | **通过** | 认证 `PUT`、冷缓存 Group 下载、Range/304 和 SHA-256 校验。 |
| [Ansible Galaxy](docs/zh-CN/guides/ansible.md) | Ansible Core 2.19 | **通过** | 认证后以 multipart 发布 Galaxy v3 collection，经 Proxy/Group 冷安装并核对内容。 |
| [CocoaPods](docs/zh-CN/guides/cocoapods.md) | CocoaPods 1.16 | **通过** | 上传归档和 podspec，通过 CDN Trunk 分片解析，安装并比对源码。 |
| [Conda / Mamba](docs/zh-CN/guides/conda.md) | micromamba 2.3 | **通过** | 上传 noarch 包，经 `repodata.json` 解析，核对冷缓存归档和安装结果。 |
| [R / CRAN](docs/zh-CN/guides/cran.md) | R 4.5 | **通过** | 构建、上传并安装源码包，核对归档和安装字节。 |
| [Git LFS](docs/zh-CN/guides/gitlfs.md) | Git LFS 3.7 | **通过** | 原生 batch 上传与校验，全新 clone 后 LFS pull，验证 OID。 |
| [Hex](docs/zh-CN/guides/hex.md) | Hex 2.7 | **通过** | 发布签名 registry tarball，经原生 `/packages/<name>` 解析并验证冷安装。 |
| [Hugging Face](docs/zh-CN/guides/huggingface.md) | hf 0.34 | **通过** | 上传固定版本的模型文件，使用原生客户端冷下载并比对字节。 |
| [Swift](docs/zh-CN/guides/swift.md) | SwiftPM 6.2 | **通过** | SE-0292 原生登录、multipart 版本发布和冷缓存包解析。 |
| [Terraform](docs/zh-CN/guides/terraform.md) | Terraform 1.13 | **通过** | HTTPS 服务发现，经 `terraform init` 冷缓存拉取 Group 模块并校验源码。 |
| [独立 Scanner](docs/zh-CN/guides/scanner.md) | Syft / Grype | 独立服务 | 使用离线漏洞库，生成 SBOM，执行扫描门禁及 Group 证据复用。 |

运行整套矩阵、单批或指定格式。脚本使用临时的独立 Quickstart 环境。

```bash
./scripts/cli-matrix-all.sh --wave all --report-dir "$(mktemp -d)"
./scripts/cli-matrix-wave3.sh --report-dir "$(mktemp -d)"
./scripts/cli-matrix-wave3.sh --formats ansible,hex,swift --report-dir "$(mktemp -d)"
```

使用 `--wave core`、`--wave wave2` 或 `--wave wave3` 选择单批。按需设置 `ARKA_MATRIX_OHPM_HOME`（解压后的 OHPM 目录，包含 `bin/pm-cli.js`）、`ARKA_MATRIX_MAVEN_CENTRAL`（可达的 Maven 镜像）和 `ARKA_MATRIX_IMAGE_HELM`。退出码 `0` 表示所选格式全部通过，`1` 表示测试或环境失败，`2` 表示参数不合法。

---

## 验真与性能基准

| 验收项目 | 命令 | 验证范围 |
| :--- | :--- | :--- |
| **完整工程验收** | `make verify && pnpm --dir console test` | Go `-race`、`archtest` 边界、OpenAPI 3.1 和 Go/TS SDK 生成、管理台 Vitest 和 Vite 分包构建、11 套部署渲染和 3 个二进制。 |
| **PostgreSQL 与 RustFS 集成验收** | `make db-up && make test-e2e && make test-s3` | 在真实 PostgreSQL 16 和 RustFS 上验证认证、格式协议、S3 分片与预签名、迁移和扫描。 |
| **26 种格式原生客户端矩阵** | `./scripts/cli-matrix-all.sh --wave all --report-dir "$(mktemp -d)"` | 原生包管理器发布、经 Proxy/Group 冷安装的端到端链路。 |
| **多生态大型项目验收** | `./scripts/verify-real-projects.sh --ecosystems npm,go,pypi,maven --output "$(mktemp -d)"` | 真实 pnpm/npm/Yarn（754 节点）、Go + sumdb、PyPI、Maven Spring Boot 项目的冷安装、并发热安装与隔离断网安装。 |
| **Nexus 3.76.1 实机迁移** | `./scripts/verify-nexus3-live-migration.sh` | 用 `sonatype/nexus3:3.76.1` 迁移 3,376 项资产，模拟 HTTP 502 并运行 `retry-failed`，验证增量同步、CSEL 默认拒绝和旧 CI 基址切换。 |
| **百万资产和千仓性能** | `./scripts/perf/run_ab_bench.sh` | 隔离 PostgreSQL 16 与 HTTP 时延及吞吐基准，覆盖 SHA-256 查询、搜索、列表、统计和配额。 |
| **灾难恢复演练** | `./scripts/backup-drill.sh` | 验证 PostgreSQL、RustFS、凭据密钥备份和从零恢复。 |

---

## 文档

- **在线双语文档站**：[https://ccsert.github.io/arka/zh-CN/](https://ccsert.github.io/arka/zh-CN/)（[English](https://ccsert.github.io/arka/)）
- [安装与快速开始](docs/zh-CN/quickstart.md) — 四路径安装矩阵（Compose 体验、单机二进制 + PG 16、Kubernetes OCI Helm、独立 `arkactl`）。
- [生产 Kubernetes 与存储部署](docs/zh-CN/deployment.md) — OCI Helm Chart（`oci://ghcr.io/ccsert/charts/arka`）、`ARKA_CREDENTIAL_KEY` 注入、`scanner.dbUpdater`、Kustomize 与存储卸载。
- [发行版验签与离线部署指南](docs/zh-CN/release-verification.md) — Cosign Keyless 在线验签、`scripts/verify-release-offline.sh` 断网验签与内网镜像搬运。
- [安全扫描与许可证合规门禁](docs/zh-CN/security-and-governance.md) · [独立扫描器指南](docs/zh-CN/guides/scanner.md) — 双阶段漏洞库轮换、96h 告警与 `off`/`audit`/`enforce` SPDX 2.3 许可证策略。
- [常见安装与排障 FAQ](docs/zh-CN/troubleshooting.md) — PG 16、必填密钥、S3 Path Style、Scanner 503 与大文件上传反代调优。
- [运维、清理与 `arkactl`](docs/zh-CN/operations-and-cli.md) · [Nexus 3 迁移与切换](docs/zh-CN/migration-nexus3.md) · [Demo 与静态文档站](docs/zh-CN/DEMO_AND_DOCS.md)。
- [工程守则](AGENTS.md) · [系统架构](docs/ARCHITECTURE.md) · [规模与性能](docs/PERFORMANCE.md) · [管理 API 与升级策略](docs/zh-CN/API_STABILITY.md) · [路线图](docs/ROADMAP.md)。

---

## 项目结构

```text
cmd/
  arka/                 # 服务入口（serve、migrate、openapi）
  arka-scanner/         # 独立供应链扫描服务，内含 Syft 和 Grype
  arkactl/              # 面向运维和 CI 的 CLI，复用 pkg/client
  arkagen/              # 根据 api/openapi.json 生成 Go SDK
pkg/
  api/                  # 共用的强类型 API DTO 与错误码
  client/               # 生成的 /api/v1 强类型 Go HTTP 客户端
internal/
  domain/               # 强类型领域模型和 ID
  spi/                  # 插件接口（FormatDriver、BlobStore、MigrationSource、EventBus）
  core/                 # 格式无关的领域服务（仓库、制品、安全、迁移、审计）
  store/postgres/       # PostgreSQL 持久化与 advisory lock 保护的内置迁移
  storage/              # BlobStore 驱动（fs + X-Accel、s3/RustFS、azure_blob）
  formats/              # 26 个独立格式插件（raw、maven、npm、oci、go 等）
  migration/            # MigrationSource 驱动（nexus3、arka）与切换对账
  compat/nexus3/        # /service/rest/v1/* 入站适配器（12 条路由，默认关闭）
  scanner/              # 独立扫描器客户端、本地后备执行和离线数据库校验
  protocol/             # /repository/{repo}/... 与 /v2/* 数据面路由
  httpapi/              # Huma v2 Code-First /api/v1 处理器和 SPA 静态文件服务
  auth/                 # 本地、Token、OIDC PKCE、LDAP/AD、默认拒绝的 RBAC 和 Portable CSEL
  events/               # 进程内领域事件总线与 PostgreSQL LISTEN/NOTIFY 广播
  archtest/             # 自动检查依赖和契约边界
api/
  openapi.json          # 由代码生成的 OpenAPI 3.1 契约
console/                # React 19 按路由拆包，Tailwind v4、Radix、生成的 SDK 和 Zod
deploy/                 # Helm、Kustomize、Grafana、Demo 和 Scanner 部署文件
docs/                   # VitePress 内容、26 种格式指南、架构与运维文档及高清实拍图
scripts/                # Quickstart、客户端矩阵、真实项目压测、Nexus 3 切换与性能脚本
```

## 社区安全与发布

- 用 GitHub Issue 表单报告普通缺陷或提交功能与格式请求。[贡献指南](CONTRIBUTING.md) · [社区行为准则](CODE_OF_CONDUCT.md)
- 查询受支持的版本与私密漏洞报告方式。[安全政策](SECURITY.md)
- 查看版本变更和项目社交预览图。[更新日志](CHANGELOG.md) · [GitHub 社交预览图](docs/assets/brand/arka-social-preview.png)
- Arka 采用 Apache License 2.0。[许可证](LICENSE) · [归属声明](NOTICE)
