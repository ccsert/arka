# npm scoped 包与锁文件安装

在「仓库」中用格式 `npm` 创建 Hosted `npm-hosted`，再创建 Proxy `npm-upstream`，上游基址填 `https://registry.npmjs.org/`。创建 Group `npm-public`，依次添加 `npm-hosted` 和 `npm-upstream`。向 Hosted 发布；安装客户端可从 Group 读取合并后的包元数据及 tarball。

将示例域名替换为实例外部地址。CI 通过密钥注入 `ARKA_TOKEN`，访问令牌跟随创建用户的权限。发布身份须具备 Hosted 的 `write`；消费私有包需要 Group 及成员的 `read`。项目 `.npmrc` 中保留环境变量占位符。

```ini
registry=https://packages.example.org/repository/npm-public/
@acme:registry=https://packages.example.org/repository/npm-public/
//packages.example.org/repository/npm-public/:_authToken=${ARKA_TOKEN}
//packages.example.org/repository/npm-hosted/:_authToken=${ARKA_TOKEN}
```

发布项目在 `package.json` 中固定目标，避免 scope 路由把发布指向 Group。

```json
{
  "name": "@acme/example",
  "version": "1.0.0",
  "main": "index.js",
  "publishConfig": { "@acme:registry": "https://packages.example.org/repository/npm-hosted/", "registry": "https://packages.example.org/repository/npm-hosted/" }
}
```

在发布目录准备 `index.js`，运行 `npm publish`。在使用上述 `.npmrc` 的消费项目中运行：

```bash
npm install --save-exact @acme/example@1.0.0
npm ci --cache "$(mktemp -d)"
npm ls @acme/example
```

第一个命令生成或更新 `package-lock.json`。将锁文件随项目提交，CI 使用 `npm ci`。定位安装请求时检查锁文件的 `resolved` 和 `integrity`；旧锁文件可能保留旧域名。401 通常来自 Token 条目遗漏路径或环境变量未注入。若元数据能读但 tarball 失败，检查 Arka 公共基址、Group 成员权限及反向代理对 scoped 包编码路径的处理。
