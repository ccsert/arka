# NuGet V3 源配置、发布与还原

NuGet 通过 V3 service index 发现发布、注册和 flat container 地址。当前驱动可读取包，.NET 8 原生 push 会在发布路径追加斜杠，详见下方兼容说明。

## 创建仓库

管理员在已登录的 `arkactl` 配置下运行以下 Bash 命令，需要 jq。将示例地址替换为实际 HTTPS 服务地址。Hosted 用于发布，Group 优先查询 Hosted，再查询 Proxy。发布账号需要 Hosted 的写权限，消费账号需要 Group 和目标成员的读权限。

初次发放客户端凭据时，用对应账号的已登录 profile 执行 `arkactl --json tokens create --name nuget-ci --expires-in-days 30 | jq -er .plaintext`，将输出直接存入 CI 密钥库。下文的读写 Token 分别属于消费和发布账号。

```bash
export ARKA_URL=https://packages.example.org
hosted=$(arkactl --json repo create --name nuget-hosted --type hosted --format nuget | jq -er .id)
proxy=$(arkactl --json repo create --name nuget-proxy --type proxy --format nuget \
  --upstream-url https://api.nuget.org/v3/index.json | jq -er .id)
arkactl repo create --name nuget-group --type group --format nuget --member "$hosted,$proxy"
WRITE="$ARKA_URL/repository/nuget-hosted"
READ="$ARKA_URL/repository/nuget-group"
```

## 配置 NuGet.Config

```xml
<?xml version="1.0" encoding="utf-8"?>
<configuration>
  <packageSources>
    <clear />
    <add key="arkaRead" value="https://packages.example.org/repository/nuget-group/v3/index.json" protocolVersion="3" />
    <add key="arkaWrite" value="https://packages.example.org/repository/nuget-hosted/v3/index.json" protocolVersion="3" />
  </packageSources>
</configuration>
```

私有源使用 Basic 读取。CI 通过环境变量提供源凭据；`dotnet nuget push` 另通过 `X-NuGet-ApiKey` 发送 API Token。

```bash
export NuGetPackageSourceCredentials_arkaRead="Username=$ARKA_USER;Password=$ARKA_READ_TOKEN;ValidAuthenticationTypes=Basic"
export NuGetPackageSourceCredentials_arkaWrite="Username=$ARKA_USER;Password=$ARKA_WRITE_TOKEN;ValidAuthenticationTypes=Basic"
dotnet pack -c Release -o dist
dotnet nuget push dist/Widget.1.2.3.nupkg --source arkaWrite --api-key "$ARKA_WRITE_TOKEN"
```

在当前基线上，原生 push 对 `/api/v2/package/` 的 PUT 返回 400。可先向 Hosted 下精确的发布路径发送原始 nupkg，再由真实客户端 restore。`api/v2/package` 是 NuGet 数据面在仓库前缀下的资源。

```bash
curl -fsS -H "X-NuGet-ApiKey: $ARKA_WRITE_TOKEN" \
  -T dist/Widget.1.2.3.nupkg "$WRITE/api/v2/package"
# 消费项目须声明 Widget 的 PackageReference
NUGET_PACKAGES="$(mktemp -d)" dotnet restore App.csproj --configfile NuGet.Config \
  --source "$READ/v3/index.json" --no-cache
```

| 现象 | 定位与处理 |
|---|---|
| 原生 push 返回 400 | 查看 CLI 输出的最后一条 PUT，确认是否含 `package/` 尾斜杠。 |
| NU1301 或返回登录页 | 验证 `v3/index.json` 是带 `resources` 的 JSON。核对凭据环境变量后缀与源名大小写。 |
| 能看见 ID 但还原指定版本失败 | 用读账号检查 `v3-flatcontainer/widget/index.json` 和版本目录下的 nupkg，确认相同版本没有重复发布不同字节。 |

[NuGet.Config 字段和凭据](https://learn.microsoft.com/en-us/nuget/reference/nuget-config-file)
