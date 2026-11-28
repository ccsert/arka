# Maven 发布与依赖解析

## 仓库与权限

在管理台「仓库」选择 `maven` 格式。建两个 Hosted 仓库 `maven-releases` 和 `maven-snapshots`，分别承接正式版本与快照。建 Proxy `maven-central`，上游设为 `https://repo.maven.apache.org/maven2/`。建立 Group `maven-public`，按业务优先级加入两个 Hosted 和 Proxy。同坐标的制品按成员顺序和调用者权限解析。

用实际 HTTPS 入口替换 `https://packages.example.org`。通过 CI 的密钥注入 `ARKA_USER` 和 `ARKA_TOKEN`。发布身份需要目标 Hosted 的 `write`，消费身份需要 Group 和所读成员的 `read`。在 `~/.m2/settings.xml` 配置账号与读取源。

```xml
<settings>
  <servers>
    <server><id>arka-read</id><username>${env.ARKA_USER}</username><password>${env.ARKA_TOKEN}</password></server>
    <server><id>arka-release</id><username>${env.ARKA_USER}</username><password>${env.ARKA_TOKEN}</password></server>
    <server><id>arka-snapshot</id><username>${env.ARKA_USER}</username><password>${env.ARKA_TOKEN}</password></server>
  </servers>
  <mirrors>
    <mirror><id>arka-read</id><mirrorOf>central</mirrorOf>
      <url>https://packages.example.org/repository/maven-public/</url></mirror>
  </mirrors>
  <profiles>
    <profile><id>arka</id><repositories><repository>
      <id>arka-read</id><url>https://packages.example.org/repository/maven-public/</url>
      <releases><enabled>true</enabled></releases><snapshots><enabled>true</enabled></snapshots>
    </repository></repositories></profile>
  </profiles>
  <activeProfiles><activeProfile>arka</activeProfile></activeProfiles>
</settings>
```

## 发布 release 和 SNAPSHOT

将以下片段放进项目 `pom.xml` 的 `<project>`。Maven 按 POM 版本选择发布目的地，在快照仓库写入时间戳构建和 `maven-metadata.xml`。

```xml
<distributionManagement>
  <repository><id>arka-release</id><url>https://packages.example.org/repository/maven-releases/</url></repository>
  <snapshotRepository><id>arka-snapshot</id><url>https://packages.example.org/repository/maven-snapshots/</url></snapshotRepository>
</distributionManagement>
```

分别在版本为 `1.0.0` 和 `1.0.1-SNAPSHOT` 的项目目录执行 `mvn -B deploy`。

## 从 Group 解析并排障

在消费工程运行下列命令。可加 `-Dmaven.repo.local=/临时路径` 用新缓存验证 Arka 实际提供的制品。

```bash
mvn -U dependency:get -Dartifact=org.example:demo:1.0.0
mvn -U dependency:get -Dartifact=org.example:demo:1.0.1-SNAPSHOT
```

| 现象 | 定位与处理 |
| --- | --- |
| 返回 401 | `settings.xml` 的 server ID 须与发布仓库或 mirror ID 一致。核对环境中的凭据。 |
| SNAPSHOT 解析失败 | 确认 Group 包含快照 Hosted、消费账号能读成员、客户端允许 snapshots，并强制刷新元数据。 |
| 上传校验和错误 | 逐一比较主文件与对应的 `.sha1`、`.md5`、`.sha256`，校验文件应由本次实际上传的字节生成。 |

[时间戳 SNAPSHOT 清理语义](../operations-and-cli.md)
