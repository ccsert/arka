import { existsSync, statSync } from 'node:fs'
import { dirname, isAbsolute, relative, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { defineConfig, type DefaultTheme } from 'vitepress'
import { formatGroups, groupLabels } from './formats.mjs'

const repo = fileURLToPath(new URL('../../', import.meta.url))
const source = process.env.ARKA_DOCS_SOURCE
const base = process.env.ARKA_DOCS_BASE || '/arka/'
const github = 'https://github.com/ccsert/arka'

if (!/^\/(?:[\w-]+\/)*$/.test(base)) {
  throw new Error('ARKA_DOCS_BASE must be / or a slash-delimited mount path, e.g. /docs/.')
}

function formatSidebar(locale: 'en' | 'zh-CN', prefix: string): DefaultTheme.SidebarItem[] {
  return formatGroups.map((group, index) => ({
    text: groupLabels[locale][index],
    collapsed: true,
    items: group.map(([text, slug]) => ({ text, link: prefix + '/guides/' + slug })),
  }))
}

const searchFooter = {
  selectText: 'to select',
  selectKeyAriaLabel: 'Enter',
  navigateText: 'to navigate',
  navigateUpKeyAriaLabel: 'Up arrow',
  navigateDownKeyAriaLabel: 'Down arrow',
  closeText: 'to close',
  closeKeyAriaLabel: 'Escape',
}

export default defineConfig({
  title: 'Arka',
  description: 'The PostgreSQL-native artifact registry for 26 package formats.',
  srcDir: source,
  outDir: process.env.ARKA_DOCS_OUT_DIR,
  srcExclude: ['public/**', 'node_modules/**'],
  base,
  cleanUrls: true,
  assetsDir: '_assets',
  ignoreDeadLinks: false,
  head: [
    ['link', { rel: 'icon', type: 'image/svg+xml', href: base + 'assets/brand/arka-icon.svg' }],
  ],
  markdown: {
    config(md) {
      const renderLink = md.renderer.rules.link_open!
      md.renderer.rules.link_open = (tokens, index, options, env, self) => {
        const href = tokens[index].attrGet('href')
        if (href && !href.startsWith('/') && !href.startsWith('#') && !href.startsWith('?') && !/^\w[\w+.-]*:/.test(href)) {
          const [, path, suffix] = href.match(/^([^?#]+)(.*)$/s)!
          const stagedPath = resolve(dirname(env.path), decodeURI(path))
          if (!existsSync(stagedPath) && source) {
            const original = env.relativePath === 'deployment.md'
              ? resolve(repo, 'deploy/README.md')
              : resolve(repo, 'docs', env.relativePath)
            const target = resolve(dirname(original), decodeURI(path))
            const name = relative(repo, target)
            if (name === 'api/openapi.json') {
              tokens[index].attrSet('href', '/openapi.json' + suffix)
            } else if (name === 'deploy/README.md') {
              tokens[index].attrSet('href', '/deployment.md' + suffix)
            } else if (!name.startsWith('..') && !isAbsolute(name) && existsSync(target)) {
              const view = statSync(target).isDirectory() ? 'tree' : 'blob'
              tokens[index].attrSet('href', github + '/' + view + '/main/' + name + suffix)
            }
          }
        }
        return renderLink(tokens, index, options, env, self)
      }
    },
  },
  themeConfig: {
    logo: { src: '/assets/brand/arka-mark.svg', alt: '' },
    socialLinks: [{ icon: 'github', link: github }],
    outline: { level: [2, 3], label: 'On this page' },
    search: {
      provider: 'local',
      options: {
        miniSearch: {
          options: {
            // Keep Latin words and index overlapping Han pairs so Chinese
            // subsequences match even when the source text has no spaces.
            tokenize: (text: string) => (text.match(/\p{Script=Han}+|[\p{L}\p{N}]+/gu) ?? [])
              .flatMap((word) => {
                const chars = Array.from(word)
                return /^\p{Script=Han}/u.test(word) && chars.length > 1
                  ? chars.slice(1).map((char, index) => chars[index] + char)
                  : [word]
              }),
          },
          searchOptions: { combineWith: 'AND' },
        },
        translations: {
          button: { buttonText: 'Search', buttonAriaLabel: 'Search the documentation' },
          modal: {
            displayDetails: 'Display detailed results',
            resetButtonTitle: 'Clear search',
            backButtonTitle: 'Close search',
            noResultsText: 'No results for',
            footer: searchFooter,
          },
        },
        locales: {
          'zh-CN': {
            translations: {
              button: { buttonText: '搜索', buttonAriaLabel: '搜索文档' },
              modal: {
                displayDetails: '显示详细结果',
                resetButtonTitle: '清空搜索',
                backButtonTitle: '关闭搜索',
                noResultsText: '没有找到结果',
                footer: {
                  selectText: '选择',
                  selectKeyAriaLabel: '回车键',
                  navigateText: '浏览',
                  navigateUpKeyAriaLabel: '上方向键',
                  navigateDownKeyAriaLabel: '下方向键',
                  closeText: '关闭',
                  closeKeyAriaLabel: '退出键',
                },
              },
            },
          },
        },
      },
    },
  },
  locales: {
    root: {
      lang: 'en-US',
      label: 'English',
      themeConfig: {
        langMenuLabel: 'English',
        nav: [
          { text: 'Install', link: '/quickstart' },
          { text: 'Production', link: '/deployment' },
          { text: 'Security & Licenses', link: '/security-and-governance' },
          { text: '26 Formats', link: '/guides/', activeMatch: '/guides/' },
          { text: 'FAQ', link: '/troubleshooting' },
          { text: 'API Reference', link: '/api-reference' },
        ],
        sidebar: [
          { text: 'Overview', items: [{ text: 'Documentation home', link: '/' }] },
          {
            text: 'Install & Deploy',
            items: [
              { text: 'Installation & quickstart', link: '/quickstart' },
              { text: 'Production Kubernetes & storage', link: '/deployment' },
              { text: 'Release verification & air-gap', link: '/release-verification' },
              { text: 'Troubleshooting FAQ', link: '/troubleshooting' },
            ],
          },
          {
            text: 'Security, Cutover & Ops',
            items: [
              { text: 'Security & license compliance', link: '/security-and-governance' },
              { text: 'External scanner & DB rotation', link: '/guides/scanner' },
              { text: 'Nexus 3 cutover', link: '/migration-nexus3' },
              { text: 'Webhooks & Event Catalog', link: '/guides/webhooks' },
              { text: 'Operations & arkactl CLI', link: '/operations-and-cli' },
              { text: 'Self-hosted demo & docs', link: '/DEMO_AND_DOCS' },
            ],
          },
          {
            text: 'Architecture & Deep Dives',
            collapsed: true,
            items: [
              { text: 'System architecture', link: '/ARCHITECTURE' },
              { text: 'Nexus 3 compatibility ADR', link: '/adr/0001-nexus3-compat-adapter' },
              { text: 'Production operations handbook', link: '/OPERATIONS' },
              { text: 'Performance & tuning', link: '/PERFORMANCE' },
              { text: 'Roadmap', link: '/ROADMAP' },
              { text: 'Azure Blob storage pools', link: '/guides/azure-blob' },
              { text: 'GCS storage pools', link: '/guides/gcs' },
              { text: 'Filesystem download offload', link: '/guides/filesystem-offload' },
            ],
          },
          { text: '26 Format Guides', link: '/guides/' },
          ...formatSidebar('en', ''),
          {
            text: 'OpenAPI Reference',
            items: [
              { text: 'Management API', link: '/api-reference' },
              { text: 'API and upgrade policy', link: '/API_STABILITY' },
            ],
          },
        ],
        footer: { message: 'Released under the Apache 2.0 License.' },
      },
    },
    'zh-CN': {
      lang: 'zh-CN',
      label: '简体中文',
      link: '/zh-CN/',
      description: '基于 PostgreSQL 的通用制品库，支持 26 种制品格式。',
      themeConfig: {
        langMenuLabel: '简体中文',
        returnToTopLabel: '回到顶部',
        sidebarMenuLabel: '文档导航',
        darkModeSwitchLabel: '外观',
        lightModeSwitchTitle: '切换为浅色',
        darkModeSwitchTitle: '切换为深色',
        outline: { level: [2, 3], label: '本页目录' },
        docFooter: { prev: '上一篇', next: '下一篇' },
        skipToContentLabel: '跳到正文',
        nav: [
          { text: '安装与上手', link: '/zh-CN/quickstart' },
          { text: '生产部署', link: '/zh-CN/deployment' },
          { text: '安全与许可证', link: '/zh-CN/security-and-governance' },
          { text: '26 种格式', link: '/zh-CN/guides/', activeMatch: '/zh-CN/guides/' },
          { text: '排障 FAQ', link: '/zh-CN/troubleshooting' },
          { text: 'API 参考', link: '/zh-CN/api-reference' },
        ],
        sidebar: [
          { text: '总览', items: [{ text: '中文文档首页', link: '/zh-CN/' }] },
          {
            text: '安装与生产部署',
            items: [
              { text: '安装与快速开始', link: '/zh-CN/quickstart' },
              { text: '生产 Kubernetes 与存储', link: '/zh-CN/deployment' },
              { text: '发行版验签与离线部署', link: '/zh-CN/release-verification' },
              { text: '常见安装与排障 FAQ', link: '/zh-CN/troubleshooting' },
            ],
          },
          {
            text: '安全、切换与运维',
            items: [
              { text: '安全扫描与许可证门禁', link: '/zh-CN/security-and-governance' },
              { text: '独立扫描器与双阶段轮换', link: '/zh-CN/guides/scanner' },
              { text: 'Nexus 3 零停机切换', link: '/zh-CN/migration-nexus3' },
              { text: 'Webhooks 集成与事件目录', link: '/zh-CN/guides/webhooks' },
              { text: '运维、清理与 arkactl', link: '/zh-CN/operations-and-cli' },
              { text: '自托管演示与文档站', link: '/zh-CN/DEMO_AND_DOCS' },
            ],
          },
          { text: '26 种格式接入指南', link: '/zh-CN/guides/' },
          ...formatSidebar('zh-CN', '/zh-CN'),
          { text: 'OpenAPI 参考', link: '/zh-CN/api-reference' },
          { text: '管理 API 与升级策略', link: '/zh-CN/API_STABILITY' },
        ],
        footer: { message: '采用 Apache 2.0 许可证发布。' },
      },
    },
  },
})
