import { createContext, useContext, useState, type ReactNode } from 'react';

export type Locale = 'zh-CN' | 'en-US';

const LOCALE_KEY = 'arka_locale';

const zhCN = {
  // Brand & Navigation
  'brand.subtitle': '云原生制品仓库 · v1',
  'nav.overview': '总览仪表盘',
  'nav.repositories': '制品仓库',
  'nav.migrations': 'Nexus 迁移',
  'nav.platform': '平台与运维',
  'nav.access': '访问与令牌',
  'nav.audits': '审计日志',
  'nav.publicBrowse': '公开制品门户',
  'nav.apiDocs': 'OpenAPI 文档',
  'nav.signIn': '登录管理台',
  'nav.signOut': '退出登录',
  'nav.guest': '匿名访客',

  // Theme & Language
  'theme.light': '亮色主题',
  'theme.dark': '暗色主题',
  'theme.system': '跟随系统',
  'lang.switch': 'English',

  // Common actions
  'common.search': '搜索名称、路径或格式...',
  'common.allFormats': '全部格式',
  'common.allTypes': '全部类型',
  'common.cancel': '取消',
  'common.create': '创建',
  'common.creating': '创建中...',
  'common.save': '保存',
  'common.saving': '保存中...',
  'common.delete': '删除',
  'common.download': '下载',
  'common.copy': '复制',
  'common.copied': '已复制',
  'common.refresh': '刷新',
  'common.loading': '加载中...',
  'common.back': '返回',
  'common.enabled': '已启用',
  'common.disabled': '已禁用',
  'common.public': '匿名可读',
  'common.private': '仅授权访问',
  'common.hosted': '托管库',
  'common.proxy': '代理库',
  'common.group': '组合库',

  // Public Portal
  'public.badge': '匿名公开制品目录 · Drop-In Nexus 兼容',
  'public.title': '浏览与拉取公开制品仓库',
  'public.subtitle':
    '无需登录即可检索、下载开放匿名读取的 Maven / npm / PyPI / OCI / Raw 制品，并一键复制客户端配置。',
  'public.statRepos': '公开仓库',
  'public.statAssets': '公开资产文件',
  'public.statSize': '公开存储体量',
  'public.statFormats': '支持格式生态',
  'public.empty': '当前没有开放匿名读取的公开仓库，请登录管理台开启仓库的「匿名可读」开关。',
  'public.openRepo': '浏览制品',

  // Login
  'login.title': '登录 Arka 管理台',
  'login.subtitle': '使用本地管理员/成员账号登录，管理仓库、Nexus 迁移与访问令牌',
  'login.username': '用户名',
  'login.password': '密码',
  'login.submit': '登录',
  'login.submitting': '正在验证...',
  'login.backPublic': '以匿名访客身份浏览公开仓库',
  'login.ssoDivider': '或使用单点登录 (SSO)',
  'login.ssoContinue': '使用 {provider} 登录',
  'login.ssoRedirecting': '正在跳转到 {provider}...',

  // OIDC Callback
  'oidc.title': '正在完成 SSO 登录',
  'oidc.processing': '正在验证授权码并签发 Arka 会话令牌...',
  'oidc.missingParams': '回调参数不完整：缺少 code、state 或提供方标识。',
  'oidc.failed': 'SSO 登录失败',
  'oidc.backLogin': '返回登录页',

  // Overview
  'overview.title': '总览仪表盘',
  'overview.subtitle': '极简微内核多格式制品库 · 原生兼容 Sonatype Nexus 3 路径与协议',
  'overview.ctaMigrate': '从 Nexus 3 迁移',
  'overview.statRepos': '仓库总数',
  'overview.statArtifacts': '逻辑制品版本',
  'overview.statAssets': '可寻址资产数',
  'overview.statStorage': '内容寻址去重存储',
  'overview.uniqueBlobs': '{count} 个唯一物理 Blob',
  'overview.formatsTitle': '已注册包格式插件',
  'overview.formatsHint': '从 /api/v1/formats 动态发现，新增格式 0 修改核心与前端',
  'overview.nexusCompat': 'Nexus 路径兼容',

  // Repositories
  'repos.title': '制品仓库',
  'repos.subtitle': '托管库、代理库与组合库统一挂载于 Nexus 兼容路径 /repository/<name>/',
  'repos.new': '新建仓库',
  'repos.empty': '暂无仓库，点击右上角「新建仓库」开始发布或代理制品。',
  'repos.colName': '仓库名称',
  'repos.colFormat': '格式',
  'repos.colType': '类型',
  'repos.colAccess': '匿名访问',
  'repos.colAssets': '资产数',
  'repos.colSize': '占用空间',
  'repos.colEndpoint': 'Nexus 兼容地址',
  'repos.colActions': '操作',
  'repos.dialogTitle': '新建制品仓库',
  'repos.fieldFormat': '包格式',
  'repos.fieldType': '仓库类型',
  'repos.fieldName': '仓库名称',
  'repos.fieldDesc': '描述说明',
  'repos.fieldUpstream': '上游源地址（Maven Central 或旧 Nexus 3 仓库 URL）',
  'repos.fieldMembers': '成员仓库（按解析优先级选择）',
  'repos.fieldAnon': '允许匿名只读访问',
  'repos.fieldAnonHint': '开启后将自动展示在公开制品门户，客户端无需认证即可拉取',
  'repos.noMembers': '当前格式暂无可用的托管库或代理库成员。',

  // Repository Detail
  'repoDetail.back': '返回仓库列表',
  'repoDetail.promote': '热切流转正为 Hosted',
  'repoDetail.tabAssets': '资产文件',
  'repoDetail.tabArtifacts': '制品坐标',
  'repoDetail.tabSnippets': '客户端配置',
  'repoDetail.tabRetention': '留存清理',
  'repoDetail.tabSettings': '访问与设置',
  'repoDetail.uploadPath': '目标路径（例如 com/acme/demo/1.0.0/demo-1.0.0.jar）',
  'repoDetail.uploadBtn': '上传资产',
  'repoDetail.uploading': '上传中...',
  'repoDetail.dropzone': '点击选择或拖拽文件到此处上传',
  'repoDetail.noAssets': '该仓库中暂无资产文件。',
  'repoDetail.noArtifacts': '暂无已解析的逻辑制品版本记录。',
  'repoDetail.retentionTitle': '仓库留存与清理策略',
  'repoDetail.keepLast': '保留最新资产数',
  'repoDetail.maxAge': '最大保留天数（0 表示不限）',
  'repoDetail.pathPrefix': '路径前缀过滤',
  'repoDetail.enablePolicy': '启用留存策略',
  'repoDetail.dryRun': '模拟试跑 (Dry-Run)',
  'repoDetail.execCleanup': '立即执行清理',
  'repoDetail.settingsTitle': '仓库访问控制与运行状态',
  'repoDetail.onlineLabel': '仓库在线服务',
  'repoDetail.onlineHint': '关闭后所有读写与代理请求将被立即拦截',
  'repoDetail.grantsTitle': '仓库 RBAC 细粒度授权',
  'repoDetail.grantsHint': '为特定平台用户授予该仓库的只读、读写或管理权限',
  'repoDetail.grantsUser': '平台用户',
  'repoDetail.grantsSelectUser': '选择用户...',
  'repoDetail.grantsPermission': '权限级别',
  'repoDetail.grantsPermRead': '只读 (read)',
  'repoDetail.grantsPermWrite': '读写 (write)',
  'repoDetail.grantsPermAdmin': '管理 (admin)',
  'repoDetail.grantsAdd': '授予权限',
  'repoDetail.grantsEmpty': '暂未配置针对单个用户的显式授权。',
  'repoDetail.grantsColUser': '用户',
  'repoDetail.grantsColPermission': '权限',
  'repoDetail.grantsColGrantedAt': '授权时间',

  // Migrations
  'mig.title': 'Nexus 3 零停机迁移',
  'mig.subtitle': '一键发现 Sonatype Nexus 3 仓库，批量建库（托管或热切流代理），并执行可断点恢复的 SHA-256 校验导入。',
  'mig.addTitle': '接入 Nexus 3 迁移源',
  'mig.addBtn': '添加源',
  'mig.sourcesTitle': '已配置的迁移源',
  'mig.test': '连通测试',
  'mig.discover': '发现仓库',
  'mig.discoveredTitle': '已发现的 Nexus 仓库',
  'mig.provisionHosted': '一键批量建 Hosted 库',
  'mig.provisionProxy': '一键建热切流代理库',
  'mig.import': '开始导入',
  'mig.jobsTitle': '迁移任务历史',
  'mig.resume': '断点恢复',
  'mig.noSources': '尚未接入任何 Nexus 3 源，可在上方填写地址并添加。',
  'mig.noJobs': '暂无迁移任务记录。',

  // Platform & Enterprise
  'platform.title': '平台与企业运维',
  'platform.subtitle': '物理 Blob 垃圾回收、HMAC-SHA256 事件 Webhook 订阅与 OpenID Connect 单点登录配置。',
  'platform.gcTitle': '物理 Blob 垃圾回收 (GC)',
  'platform.gcHint': '采用「先原子删库、再删物理文件」的竞态安全机制，安全回收已被删除资产残留的孤儿 Blob。',
  'platform.gcDryRun': '扫描孤儿 Blob (Dry-Run)',
  'platform.gcRun': '立即回收释放空间',
  'platform.whTitle': '领域事件 Webhooks (HMAC-SHA256)',
  'platform.whAdd': '新增 Webhook',
  'platform.whDeliveries': '投递记录',
  'platform.whReplay': '重放',
  'platform.oidcTitle': 'OIDC 身份提供方 (Authorization Code + PKCE S256)',
  'platform.oidcSave': '保存提供方',

  // Access & Audits
  'access.title': '访问控制与 API 令牌',
  'access.subtitle': '生成的 arkat_* 令牌可同时用于 Bearer 认证、arkactl CLI 以及 Maven / npm / curl Basic Auth 密码。',
  'access.createToken': '签发新 API 令牌',
  'access.tokenPlaceholder': '例如 ci-maven-deploy',
  'access.generate': '生成令牌',
  'access.copyNotice': '请立即复制保存，该明文令牌仅展示一次：',
  'access.myTokens': '我的 API 令牌',
  'access.users': '平台用户列表',
  'access.createUser': '新建平台用户',
  'access.username': '用户名',
  'access.usernamePlaceholder': '例如 alice',
  'access.displayName': '显示名称',
  'access.displayNamePlaceholder': '例如 Alice Chen',
  'access.password': '初始密码',
  'access.passwordPlaceholder': '至少 8 位字符',
  'access.role': '角色',
  'access.roleMember': '成员',
  'access.roleAdmin': '管理员',
  'access.addUserBtn': '创建用户',
  'access.userCreated': '已创建用户 {username}',
  'audits.title': '不可变审计日志',
  'audits.subtitle': '通过 Arka 领域事件总线自动记录所有关键操作与请求追踪 ID。',
} as const;

type MessageKey = keyof typeof zhCN;

const enUS: Record<MessageKey, string> = {
  'brand.subtitle': 'Artifact Registry · v1',
  'nav.overview': 'Overview',
  'nav.repositories': 'Repositories',
  'nav.migrations': 'Nexus Migration',
  'nav.platform': 'Platform & GC',
  'nav.access': 'Access & Tokens',
  'nav.audits': 'Audit Log',
  'nav.publicBrowse': 'Public Catalog',
  'nav.apiDocs': 'OpenAPI Docs',
  'nav.signIn': 'Sign In',
  'nav.signOut': 'Sign Out',
  'nav.guest': 'Anonymous Guest',

  'theme.light': 'Light Theme',
  'theme.dark': 'Dark Theme',
  'theme.system': 'System Theme',
  'lang.switch': '中文',

  'common.search': 'Search name, path, or format...',
  'common.allFormats': 'All Formats',
  'common.allTypes': 'All Types',
  'common.cancel': 'Cancel',
  'common.create': 'Create',
  'common.creating': 'Creating...',
  'common.save': 'Save',
  'common.saving': 'Saving...',
  'common.delete': 'Delete',
  'common.download': 'Download',
  'common.copy': 'Copy',
  'common.copied': 'Copied',
  'common.refresh': 'Refresh',
  'common.loading': 'Loading...',
  'common.back': 'Back',
  'common.enabled': 'Enabled',
  'common.disabled': 'Disabled',
  'common.public': 'Public Read',
  'common.private': 'Private',
  'common.hosted': 'Hosted',
  'common.proxy': 'Proxy',
  'common.group': 'Group',

  'public.badge': 'Public Artifact Portal · Drop-In Nexus Compatible',
  'public.title': 'Browse & Pull Public Repositories',
  'public.subtitle':
    'Discover, inspect, and download anonymously readable Maven, npm, PyPI, OCI, and Raw packages with instant client setup snippets.',
  'public.statRepos': 'Public Repositories',
  'public.statAssets': 'Public Assets',
  'public.statSize': 'Public Volume',
  'public.statFormats': 'Registered Formats',
  'public.empty': 'No anonymous-read repositories are published yet. Sign in to enable Anonymous Read on any repository.',
  'public.openRepo': 'Browse',

  'login.title': 'Sign in to Arka Console',
  'login.subtitle': 'Authenticate to manage repositories, Nexus migrations, retention, and tokens',
  'login.username': 'Username',
  'login.password': 'Password',
  'login.submit': 'Sign In',
  'login.submitting': 'Signing in...',
  'login.backPublic': 'Browse public repositories as anonymous guest',
  'login.ssoDivider': 'Or continue with SSO',
  'login.ssoContinue': 'Continue with {provider}',
  'login.ssoRedirecting': 'Redirecting to {provider}...',

  'oidc.title': 'Completing SSO Sign-In',
  'oidc.processing': 'Exchanging authorization code and issuing Arka session...',
  'oidc.missingParams': 'Missing OIDC callback parameters (code, state, or provider).',
  'oidc.failed': 'SSO sign-in failed',
  'oidc.backLogin': 'Back to Sign In',

  'overview.title': 'Overview',
  'overview.subtitle': 'Micro-kernel universal artifact registry with drop-in Sonatype Nexus 3 compatibility',
  'overview.ctaMigrate': 'Migrate from Nexus 3',
  'overview.statRepos': 'Repositories',
  'overview.statArtifacts': 'Logical Artifacts',
  'overview.statAssets': 'Addressable Assets',
  'overview.statStorage': 'Deduplicated Storage',
  'overview.uniqueBlobs': '{count} unique physical blobs',
  'overview.formatsTitle': 'Registered Format Plugins',
  'overview.formatsHint': 'Dynamically discovered from /api/v1/formats — zero core or UI hardcoding',
  'overview.nexusCompat': 'Nexus Path Compat',

  'repos.title': 'Repositories',
  'repos.subtitle': 'Hosted, proxy, and group repositories served under Nexus-compatible /repository/<name>/',
  'repos.new': 'New Repository',
  'repos.empty': 'No repositories yet. Click "New Repository" to start publishing or proxying artifacts.',
  'repos.colName': 'Name',
  'repos.colFormat': 'Format',
  'repos.colType': 'Type',
  'repos.colAccess': 'Access',
  'repos.colAssets': 'Assets',
  'repos.colSize': 'Size',
  'repos.colEndpoint': 'Nexus Endpoint',
  'repos.colActions': 'Actions',
  'repos.dialogTitle': 'Create Repository',
  'repos.fieldFormat': 'Package Format',
  'repos.fieldType': 'Repository Type',
  'repos.fieldName': 'Repository Name',
  'repos.fieldDesc': 'Description',
  'repos.fieldUpstream': 'Upstream URL (Maven Central or Legacy Nexus 3 URL)',
  'repos.fieldMembers': 'Member Repositories (Ordered Priority)',
  'repos.fieldAnon': 'Allow Anonymous Read',
  'repos.fieldAnonHint': 'Publishes this repository on the public catalog and allows unauthenticated pulls',
  'repos.noMembers': 'No hosted or proxy repositories available for this format yet.',

  'repoDetail.back': 'Back to Repositories',
  'repoDetail.promote': 'Promote to Hosted',
  'repoDetail.tabAssets': 'Assets',
  'repoDetail.tabArtifacts': 'Artifacts',
  'repoDetail.tabSnippets': 'Client Setup',
  'repoDetail.tabRetention': 'Retention',
  'repoDetail.tabSettings': 'Access & Settings',
  'repoDetail.uploadPath': 'Target path (e.g. com/acme/demo/1.0.0/demo-1.0.0.jar)',
  'repoDetail.uploadBtn': 'Upload Asset',
  'repoDetail.uploading': 'Uploading...',
  'repoDetail.dropzone': 'Click to choose or drop a file here to upload',
  'repoDetail.noAssets': 'No assets stored in this repository yet.',
  'repoDetail.noArtifacts': 'No logical artifact versions indexed yet.',
  'repoDetail.retentionTitle': 'Repository Retention Policy',
  'repoDetail.keepLast': 'Keep Latest N Assets',
  'repoDetail.maxAge': 'Max Age (Days, 0 = unlimited)',
  'repoDetail.pathPrefix': 'Path Prefix Filter',
  'repoDetail.enablePolicy': 'Enable retention policy',
  'repoDetail.dryRun': 'Dry-Run Sweep',
  'repoDetail.execCleanup': 'Execute Cleanup',
  'repoDetail.settingsTitle': 'Access Control & Availability',
  'repoDetail.onlineLabel': 'Repository Online',
  'repoDetail.onlineHint': 'When offline, all protocol reads and writes are rejected',
  'repoDetail.grantsTitle': 'Repository RBAC Grants',
  'repoDetail.grantsHint': 'Grant specific users read, write, or admin access to this repository',
  'repoDetail.grantsUser': 'User',
  'repoDetail.grantsSelectUser': 'Select user...',
  'repoDetail.grantsPermission': 'Permission',
  'repoDetail.grantsPermRead': 'Read',
  'repoDetail.grantsPermWrite': 'Write',
  'repoDetail.grantsPermAdmin': 'Admin',
  'repoDetail.grantsAdd': 'Grant Access',
  'repoDetail.grantsEmpty': 'No explicit per-user grants configured yet.',
  'repoDetail.grantsColUser': 'User',
  'repoDetail.grantsColPermission': 'Permission',
  'repoDetail.grantsColGrantedAt': 'Granted',

  'mig.title': 'Nexus 3 Zero-Downtime Migration',
  'mig.subtitle': 'Discover Sonatype Nexus 3 repositories, batch-provision hosted or pull-through proxies, and run resumable SHA-256 verified syncs.',
  'mig.addTitle': 'Register Nexus 3 Source',
  'mig.addBtn': 'Add Source',
  'mig.sourcesTitle': 'Configured Sources',
  'mig.test': 'Test',
  'mig.discover': 'Discover',
  'mig.discoveredTitle': 'Discovered Nexus Repositories',
  'mig.provisionHosted': 'Provision All Hosted',
  'mig.provisionProxy': 'Provision Pull-Through Proxies',
  'mig.import': 'Import',
  'mig.jobsTitle': 'Migration Jobs',
  'mig.resume': 'Resume',
  'mig.noSources': 'No Nexus 3 sources configured yet.',
  'mig.noJobs': 'No migration jobs recorded yet.',

  'platform.title': 'Platform & Enterprise',
  'platform.subtitle': 'Race-safe physical blob garbage collection, HMAC-SHA256 webhooks, and OpenID Connect SSO providers.',
  'platform.gcTitle': 'Physical Blob Garbage Collection',
  'platform.gcHint': 'Atomically deletes unreferenced DB rows before removing physical bytes from storage pools.',
  'platform.gcDryRun': 'Dry-Run Scan',
  'platform.gcRun': 'Reclaim Orphan Blobs',
  'platform.whTitle': 'Domain Event Webhooks (HMAC-SHA256)',
  'platform.whAdd': 'Add Webhook',
  'platform.whDeliveries': 'Deliveries',
  'platform.whReplay': 'Replay',
  'platform.oidcTitle': 'OIDC Identity Providers (PKCE S256)',
  'platform.oidcSave': 'Save Provider',

  'access.title': 'Access & API Tokens',
  'access.subtitle': 'Generated arkat_* tokens work with Bearer auth, arkactl CLI, and Maven/npm/curl Basic Auth passwords.',
  'access.createToken': 'Issue New API Token',
  'access.tokenPlaceholder': 'e.g. ci-maven-deploy',
  'access.generate': 'Generate Token',
  'access.copyNotice': 'Copy this token now — it will not be displayed again:',
  'access.myTokens': 'Your API Tokens',
  'access.users': 'Platform Users',
  'access.createUser': 'Create Platform User',
  'access.username': 'Username',
  'access.usernamePlaceholder': 'e.g. alice',
  'access.displayName': 'Display Name',
  'access.displayNamePlaceholder': 'e.g. Alice Chen',
  'access.password': 'Password',
  'access.passwordPlaceholder': 'Min. 8 characters',
  'access.role': 'Role',
  'access.roleMember': 'Member',
  'access.roleAdmin': 'Admin',
  'access.addUserBtn': 'Create User',
  'access.userCreated': 'Created user {username}',
  'audits.title': 'Immutable Audit Log',
  'audits.subtitle': 'All critical operations streamed automatically via the Arka EventBus with request IDs.',
};

const dictionaries: Record<Locale, Record<MessageKey, string>> = {
  'zh-CN': zhCN,
  'en-US': enUS,
};

interface I18nContextValue {
  locale: Locale;
  setLocale: (loc: Locale) => void;
  toggleLocale: () => void;
  t: (key: MessageKey, params?: Record<string, string | number>) => string;
}

const I18nContext = createContext<I18nContextValue | null>(null);

export function I18nProvider({ children }: { children: ReactNode }) {
  const [locale, setLocaleState] = useState<Locale>(() => {
    const saved = localStorage.getItem(LOCALE_KEY);
    if (saved === 'zh-CN' || saved === 'en-US') return saved;
    return navigator.language.toLowerCase().startsWith('zh') ? 'zh-CN' : 'en-US';
  });

  const setLocale = (next: Locale) => {
    localStorage.setItem(LOCALE_KEY, next);
    document.documentElement.lang = next;
    setLocaleState(next);
  };

  const toggleLocale = () => setLocale(locale === 'zh-CN' ? 'en-US' : 'zh-CN');

  const t = (key: MessageKey, params?: Record<string, string | number>): string => {
    let text = dictionaries[locale][key];
    if (params) {
      for (const [k, v] of Object.entries(params)) {
        text = text.replace(`{${k}}`, String(v));
      }
    }
    return text;
  };

  return (
    <I18nContext.Provider value={{ locale, setLocale, toggleLocale, t }}>
      {children}
    </I18nContext.Provider>
  );
}

export function useI18n(): I18nContextValue {
  const ctx = useContext(I18nContext);
  if (!ctx) throw new Error('useI18n must be used within I18nProvider');
  return ctx;
}
