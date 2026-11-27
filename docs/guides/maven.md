# Maven 发布与依赖解析

在管理台的「仓库」中选择格式 `maven`。分别创建 Hosted 仓库 `maven-releases` 与 `maven-snapshots`，将发布目的地分开。Proxy 仓库 `maven-central` 的上游基址可填 `https://repo.maven.apache.org/maven2/`。创建 Group 仓库 `maven-public`，按业务优先级依次添加两个 Hosted 和 Proxy。同坐标的制品读取受成员顺序和权限影响。

以下示例统一使用 `https://packages.example.org`，请替换为实例的外部地址。在 `~/.m2/settings.xml` 配置构建账号和 Group，将 API Token 注入环境变量 `ARKA_TOKEN`、用户名注入 `ARKA_USER`。发布账号需要对应 Hosted 的 `write`，消费账号需要 Group 和相关成员的 `read`。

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

将以下片段放入项目 `pom.xml` 的 `<project>` 内。

```xml
<distributionManagement>
  <repository><id>arka-release</id><url>https://packages.example.org/repository/maven-releases/</url></repository>
  <snapshotRepository><id>arka-snapshot</id><url>https://packages.example.org/repository/maven-snapshots/</url></snapshotRepository>
</distributionManagement>
```

在 release 版本（如 `1.0.0`）以及 `1.0.1-SNAPSHOT` 的项目中分别执行 `mvn -B deploy`。Maven 按 POM 的版本选择目标，在快照仓库写入时间戳文件和 `maven-metadata.xml`。从消费工程验证：

```bash
mvn -U dependency:get -Dartifact=org.example:demo:1.0.0
mvn -U dependency:get -Dartifact=org.example:demo:1.0.1-SNAPSHOT
```

遇到 401 时核对 server id 是否匹配发布仓库或 mirror id。快照解析不到时，先确认 Group 成员中有快照 Hosted、当前账号有读取权限及客户端允许 snapshots。使用临时 `-Dmaven.repo.local=/临时路径` 可区分本地缓存命中和 Arka 下载。上传校验和报错时比较主文件与 `.sha1`、`.md5` 或 `.sha256` sidecar。
