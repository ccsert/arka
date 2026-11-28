# npm scoped 包发布与锁文件安装

## 仓库与认证

在「仓库」使用 `npm` 格式建 Hosted `npm-hosted` 和 Proxy `npm-upstream`，Proxy 上游填 `https://registry.npmjs.org/`。按 Hosted、Proxy 的顺序加入 Group `npm-public`。向 Hosted 发布，从 Group 读取合并后的包元数据与 tarball。

用实例的实际 HTTPS 域名替换示例域名。CI 注入 `ARKA_TOKEN`，权限由 Token 所属用户决定。发布需要 Hosted 的 `write`，消费私有包需要 Group 和相关成员的 `read`。项目 `.npmrc` 使用环境变量占位符，分别为读写路径指定凭据。

```ini
registry=https://packages.example.org/repository/npm-public/
@acme:registry=https://packages.example.org/repository/npm-public/
//packages.example.org/repository/npm-public/:_authToken=${ARKA_TOKEN}
//packages.example.org/repository/npm-hosted/:_authToken=${ARKA_TOKEN}
```

## 发布与消费

在发布项目的 `package.json` 固定发布目标，避免 scope 默认读取配置将发布发给 Group。

```json
{
  "name": "@acme/example",
  "version": "1.0.0",
  "main": "index.js",
  "publishConfig": { "@acme:registry": "https://packages.example.org/repository/npm-hosted/", "registry": "https://packages.example.org/repository/npm-hosted/" }
}
```

在发布目录准备 `index.js`，执行 `npm publish`。随后在使用上述 `.npmrc` 的独立消费项目验证安装。

```bash
npm install --save-exact @acme/example@1.0.0
npm ci --cache "$(mktemp -d)"
npm ls @acme/example
```

第一条命令生成或更新 `package-lock.json`。将锁文件随项目提交，CI 用 `npm ci` 按锁文件安装，并核对下载地址 `resolved` 和 SRI 字段 `integrity`。当发布元数据提供 `dist.shasum` 或 `dist.integrity` 时，Arka 会核验 tarball。[npm 发布实现](../../../internal/formats/npm/publish.go)

## 排障

| 现象 | 定位与处理 |
| --- | --- |
| 返回 401 | 核对 Token 环境变量及 `.npmrc` 的域名和路径，确认发布与消费使用各自有权访问的仓库。 |
| 安装仍请求旧域名 | 查看锁文件的 `resolved`。切换域名后用新配置重新生成并审核锁文件。 |
| 元数据可读而 tarball 失败 | 检查 `ARKA_BASE_URL`、Group 的成员与权限，以及反向代理是否保留 scoped 包的路径编码。 |
| 完整性校验失败 | 对照锁文件、版本元数据中的 `dist.integrity` 与所下载的 tarball。核准来源后再更新版本或锁文件。 |
