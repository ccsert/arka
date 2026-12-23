import { cp, mkdir, readFile, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { build } from 'vitepress'
import { formatGroups, groupLabels } from '../.vitepress/formats.mjs'

const repo = fileURLToPath(new URL('../../', import.meta.url))
const [, , source, outDir] = process.argv
process.env.ARKA_DOCS_SOURCE = source
const specPath = join(repo, 'api/openapi.json')
const spec = JSON.parse(await readFile(specPath, 'utf8'))
const methods = new Set(['get', 'post', 'put', 'patch', 'delete', 'head', 'options', 'trace'])

await cp(join(repo, 'docs'), source, { recursive: true })
await cp(join(repo, 'deploy/README.md'), join(source, 'deployment.md'))
await mkdir(join(source, 'public/reference'), { recursive: true })
await cp(join(repo, 'docs/assets'), join(source, 'public/assets'), { recursive: true })
await cp(specPath, join(source, 'public/openapi.json'))
await cp(specPath, join(source, 'public/reference/openapi.json'))

function cell(value = '') {
  return String(value).replaceAll('|', '\\|').replace(/\s+/g, ' ')
}

const operations = Object.entries(spec.paths).sort(([a], [b]) => a.localeCompare(b))
const labels = {
  'zh-CN': {
    title: '管理 API 参考',
    intro: '下表由 Arka 的 OpenAPI 契约生成。原始契约包含参数、请求和响应结构，以及各操作的认证要求。',
    contract: '契约版本',
    policy: '管理 API 与升级策略',
    download: '下载完整的 OpenAPI JSON',
    method: '方法',
    path: '路径',
    operation: '操作 ID',
  },
  en: {
    title: 'Management API Reference',
    intro: 'This reference is generated from the Arka OpenAPI contract. The contract includes parameters, request and response schemas, and operation security requirements.',
    contract: 'Contract version',
    policy: 'Management API and upgrade policy',
    download: 'Download the full OpenAPI JSON',
    method: 'Method',
    path: 'Path',
    operation: 'Operation ID',
    summary: 'Summary',
  },
}

function resource(path) {
  const segments = path.split('/').slice(3)
  return segments[0] === 'admin' ? segments.slice(0, 2).join('/') : segments[0]
}

const resources = Map.groupBy(operations, ([path]) => resource(path))
for (const [locale, copy] of Object.entries(labels)) {
  const sections = []
  for (const [name, paths] of resources) {
    const columns = [copy.method, copy.path, copy.operation]
    if (copy.summary) columns.push(copy.summary)
    const row = (values) => '| ' + values.join(' | ') + ' |'
    const rows = [row(columns), row(columns.map(() => '---'))]
    for (const [path, entries] of paths) {
      for (const [method, operation] of Object.entries(entries)) {
        if (!methods.has(method)) continue
        const values = [method.toUpperCase(), '`' + cell(path) + '`', '`' + cell(operation.operationId) + '`']
        if (copy.summary) values.push(cell(operation.summary))
        rows.push(row(values))
      }
    }
    sections.push('## ' + name, '', ...rows, '')
  }
  const prefix = locale === 'en' ? '' : locale
  await writeFile(join(source, prefix, 'api-reference.md'), [
    '# ' + copy.title, '',
    copy.intro, '',
    'OpenAPI ' + spec.openapi + ' · ' + copy.contract + ' ' + spec.info.version, '',
    '[' + copy.policy + '](./API_STABILITY.md)', '',
    '[' + copy.download + '](/openapi.json)', '',
    ...sections,
  ].join('\n'))
}

// Native locale links keep the current path. Give untranslated paths a guide
// to the closest available page in the requested language.
const localizedAlternatives = {
  'ARCHITECTURE.md': ['index.md', '系统架构', '首页的系统架构图'],
  'OPERATIONS.md': ['operations-and-cli.md', '生产运维', '运维、清理与 arkactl'],
  'PERFORMANCE.md': ['deployment.md', '性能与资源规格', '生产部署与存储'],
  'ROADMAP.md': ['index.md', 'Arka 路线图', '中文文档首页'],
  'guides/azure-blob.md': ['deployment.md', 'Azure Blob 存储池', '生产部署与存储'],
  'guides/gcs.md': ['deployment.md', 'GCS 存储池', '生产部署与存储'],
  'guides/filesystem-offload.md': ['deployment.md', '文件系统下载卸载', '生产部署与存储'],
}
for (const [path, [target, title, label]] of Object.entries(localizedAlternatives)) {
  const page = join(source, 'zh-CN', path)
  await mkdir(join(page, '..'), { recursive: true })
  await writeFile(page, [
    '---', 'search: false', 'prev: false', 'next: false', '---', '',
    '# ' + title, '',
    '相关中文手册见[' + label + '](/zh-CN/' + target + ')。完整原文见[英文文档](/' + path + ')。', '',
  ].join('\n'), { flag: 'wx' })
}

for (const [locale, title, intro, scanner] of [
  ['en', '26 Format Guides', 'Choose a format for native publishing, dependency resolution, and proxy or group setup.', 'External scanner'],
  ['zh-CN', '26 种格式接入指南', '按格式查看如何使用原生客户端发布和解析制品，以及配置代理仓库或聚合仓库。', '独立扫描器'],
]) {
  const prefix = locale === 'en' ? '' : locale
  const page = ['# ' + title, '', intro, '']
  for (const [index, group] of formatGroups.entries()) {
    page.push('## ' + groupLabels[locale][index], '')
    page.push(...group.map(([name, slug]) => '- [' + name + '](' + slug + '.md)'), '')
  }
  page.push('## ' + scanner, '', '[' + scanner + '](scanner.md)', '')
  await writeFile(join(source, prefix, 'guides/index.md'), page.join('\n'))
}

await build(join(repo, 'docs-site'), {
  outDir,
  onAfterConfigResolve(config) {
    // VitePress otherwise shares its SSR directory across builds in this checkout.
    config.tempDir = join(source, '.ssr')
    config.cacheDir = join(source, '.cache')
  },
})
