<script setup lang="ts">
import { computed } from 'vue'
import { useData, withBase } from 'vitepress'
import { ArrowDownRight, ArrowRight, Box, Database, GitPullRequest, Layers, ScanLine, ShieldCheck } from 'lucide-vue-next'
import ThemeDiagram from './ThemeDiagram.vue'

const { lang } = useData()
const chinese = computed(() => lang.value === 'zh-CN')
const href = (path: string) => withBase((chinese.value ? '/zh-CN' : '') + path)
const copy = computed(() => chinese.value ? {
  category: '通用制品库',
  headline: ['单个 Go 二进制。', '支持 26 种制品格式。', 'PostgreSQL 原生性能。'],
  intro: '发布、代理和治理软件制品，让现有客户端和 CI 平滑迁移到 Arka。',
  start: '快速开始',
  formats: '浏览格式指南',
  metrics: ['空载内存 RSS', '容器镜像大小', '通过验收的官方客户端', 'SHA-256 精确查询 · p50'],
  featuresTitle: '从发布到生产运维',
  features: [
    ['26 种原生格式', '使用现有客户端发布制品、解析依赖。'],
    ['生产部署与存储', 'PostgreSQL 保存元数据，支持 S3、Azure Blob 和文件系统。'],
    ['Nexus 3 切换', '从预检和逐项校验到增量同步，再分批切流。'],
    ['供应链与代理治理', '配置内容选择器、发布冷却期与下载隔离。'],
    ['独立扫描器', '运行 Syft 和 Grype，为隔离环境同步漏洞库。'],
    ['管理 API', '按 OpenAPI 3.1 契约集成仓库、权限与迁移操作。'],
  ],
  diagramsTitle: '架构与切换',
  diagrams: [
    ['Arka 系统架构', '无状态 Arka 副本连接 PostgreSQL、Blob 存储与独立扫描器。', '生产部署'],
    ['Nexus 3 零停机切换', '在源站保持在线的同时完成全量导入、SHA-256 对账和增量同步。', '切换手册'],
  ],
  gallery: '管理台实景',
  screenshots: ['仓库浏览与 SBOM', '供应链策略与 Group 证据', 'Nexus 3 切换就绪', '集群观测与独立扫描器'],
} : {
  category: 'UNIVERSAL ARTIFACT REGISTRY',
  headline: ['One Go binary.', '26 artifact formats.', 'PostgreSQL-native speed.'],
  intro: 'Publish, proxy, and govern software artifacts with the clients and CI pipelines you already use.',
  start: 'Quickstart',
  formats: 'Browse format guides',
  metrics: ['Idle RSS', 'Container image', 'Verified official CLIs', 'Exact SHA-256 lookup · p50'],
  featuresTitle: 'From publishing to production',
  features: [
    ['26 native formats', 'Publish artifacts and resolve dependencies with your existing clients.'],
    ['Production deployment', 'Run on PostgreSQL with S3, Azure Blob, or filesystem storage.'],
    ['Nexus 3 cutover', 'Preflight, reconcile checksums, and sync changes before switching traffic.'],
    ['Supply chain & proxy governance', 'Set content selectors, release cooldowns, and download quarantine.'],
    ['External scanner', 'Use Syft and Grype with an offline vulnerability database.'],
    ['Management API', 'Integrate repository, authorization, and migration workflows with OpenAPI 3.1.'],
  ],
  diagramsTitle: 'Architecture & cutover',
  diagrams: [
    ['Arka system architecture', 'Stateless Arka replicas connect to PostgreSQL, blob storage, and an external scanner.', 'Architecture guide'],
    ['Nexus 3 zero-downtime cutover', 'Import, reconcile SHA-256 checksums, and sync changes while the source remains online.', 'Cutover playbook'],
  ],
  gallery: 'Inside the Console',
  screenshots: ['Repository browser and SBOM', 'Supply chain policy and Group evidence', 'Nexus 3 cutover readiness', 'Cluster health and external scanner'],
})

const metrics = ['35 MiB', '~40 MB', '26/26', '1.25 ms']
const features = [
  { icon: Box, link: '/guides/' },
  { icon: Database, link: '/deployment' },
  { icon: GitPullRequest, link: '/migration-nexus3' },
  { icon: ShieldCheck, link: '/security-and-governance' },
  { icon: ScanLine, link: '/guides/scanner' },
  { icon: Layers, link: '/api-reference' },
]
const screenshots = [
  '01-console-overview-and-sbom-light.png',
  '02-proxy-governance-and-csel-dark.png',
  '03-nexus-cutover-dashboard-light.png',
  '04-platform-scanner-and-pools-dark.png',
]
</script>

<template>
  <div class="arka-home">
    <section class="arka-hero arka-wrap" aria-labelledby="arka-headline">
      <div class="arka-hero-copy">
        <p class="arka-category">{{ copy.category }}</p>
        <h1 id="arka-headline">
          {{ copy.headline[0] }}<br>
          {{ copy.headline[1] }}<br>
          <span>{{ copy.headline[2] }}</span>
        </h1>
        <p class="arka-intro">{{ copy.intro }}</p>
        <div class="arka-actions">
          <a class="arka-button arka-primary" :href="href('/quickstart')">{{ copy.start }} <ArrowRight :size="16" /></a>
          <a class="arka-button arka-secondary" :href="href('/guides/')">{{ copy.formats }} <ArrowDownRight :size="16" /></a>
        </div>
      </div>
      <div class="arka-hero-art" aria-hidden="true">
        <div class="arka-art-frame"></div>
        <div class="arka-art-ring"></div>
        <img :src="withBase('/assets/brand/arka-mark.svg')" alt="" width="208" height="208" fetchpriority="high">
      </div>
    </section>

    <div class="arka-evidence">
      <dl class="arka-wrap arka-metrics">
        <div v-for="(value, index) in metrics" :key="value">
          <dt>{{ copy.metrics[index] }}</dt>
          <dd>{{ value }}</dd>
        </div>
      </dl>
    </div>

    <section class="arka-wrap arka-features">
      <h2>{{ copy.featuresTitle }}</h2>
      <div class="arka-feature-grid">
        <a v-for="(feature, index) in features" :key="feature.link" class="arka-feature" :href="href(feature.link)">
          <div class="arka-feature-icons">
            <span class="arka-feature-icon"><component :is="feature.icon" :size="19" :stroke-width="1.65" /></span>
            <ArrowRight class="arka-feature-arrow" :size="16" :stroke-width="1.7" />
          </div>
          <h3>{{ copy.features[index][0] }}</h3>
          <p>{{ copy.features[index][1] }}</p>
        </a>
      </div>
    </section>

    <section class="arka-wrap arka-home-section">
      <h2>{{ copy.diagramsTitle }}</h2>
      <figure class="arka-home-figure">
        <ThemeDiagram name="architecture" :alt="copy.diagrams[0][1]" />
        <figcaption>
          <span>{{ copy.diagrams[0][0] }}</span>
          <a :href="href(chinese ? '/deployment' : '/ARCHITECTURE')">{{ copy.diagrams[0][2] }} <ArrowRight :size="15" /></a>
        </figcaption>
      </figure>
      <figure class="arka-home-figure">
        <ThemeDiagram name="nexus3-cutover" :alt="copy.diagrams[1][1]" />
        <figcaption>
          <span>{{ copy.diagrams[1][0] }}</span>
          <a :href="href('/migration-nexus3')">{{ copy.diagrams[1][2] }} <ArrowRight :size="15" /></a>
        </figcaption>
      </figure>
    </section>

    <section class="arka-wrap arka-home-section">
      <h2>{{ copy.gallery }}</h2>
      <div class="arka-gallery">
        <figure v-for="(file, index) in screenshots" :key="file" class="arka-home-figure">
          <a :href="withBase('/assets/screenshots/' + file)">
            <img :src="withBase('/assets/screenshots/' + file)" :alt="copy.screenshots[index]" loading="lazy" decoding="async">
          </a>
          <figcaption>{{ copy.screenshots[index] }}</figcaption>
        </figure>
      </div>
    </section>
  </div>
</template>
