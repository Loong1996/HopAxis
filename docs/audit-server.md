# 独立审计存储服务

集中审计可以把档案放在控制器本机，也可以单独部署 `hopaxis-archive`。只有想把磁盘和检索负载从面板主机移走时，才需要这项服务。安装面板不会自动启动它。

| 场景 | 写入位置 | 检索方式 |
| --- | --- | --- |
| 集中审计，控制器本机 | 控制器数据目录下的 `security/audit.db`，可用 `--audit-dir` 指定目录 | 面板直接读取 |
| 集中审计，独立存储 | 独立服务的 `--data` 目录下的 `audit.db` | 面板经专用 mTLS 接口查询 |
| 节点本地审计 | 节点数据目录下的 `connection-history/audit.db` | 在线节点按需回传查询结果 |

独立存储时，节点仍经选定的管理通道向控制器上报，控制器补充线路归属并提交到存储服务。存储确认后，控制器才向节点确认。这个选择会增加控制器与存储服务器之间的流量，节点上报成本不会因此消失。希望减少 IX 上报流量时，优先评估[节点本地审计](connection-audit.md)和离线无法查询的风险。

## 获取程序

从与面板相同版本的[发布页](https://github.com/Loong1996/HopAxis/releases)选择包含独立审计服务的版本。下载路径为 `releases/download/<版本>/hopaxis-archive-linux-<架构>`。同版 `hopaxis-offline-linux.tar.gz` 解压后的 `hopaxis/` 目录也包含这些文件。

| Linux 主机 | 文件 |
| --- | --- |
| x86_64 | `hopaxis-archive-linux-amd64` |
| aarch64 | `hopaxis-archive-linux-arm64` |
| armv7l | `hopaxis-archive-linux-armv7` |

用可信渠道核对同版 `SHA256SUMS`。例如在 x86_64 Linux 上，从下载目录运行以下命令。使用独立的非特权账号，目录只允许该账号访问。

```sh
grep '  hopaxis-archive-linux-amd64$' SHA256SUMS | sha256sum -c -
install -m 0700 hopaxis-archive-linux-amd64 ./hopaxis-archive
./hopaxis-archive version
```

源码构建可以在仓库根目录运行 `CGO_ENABLED=0 go build -trimpath -o bin/hopaxis-archive ./cmd/hopaxis-archive`。按发布版本构建全部 Linux 目标时使用 `make linux VERSION=<版本>`，文件位于 `bin/`。

## 初始化和启动

以下示例假定存储主机的管理网地址为 `10.20.0.8`，控制器使用域名 `archive.example.org` 访问这台机器。替换为实际受控网络的地址，如直接访问 IP，就把 `--host` 和控制器地址中的域名都改为那个 IP。初始化时只填主机名或 IP，不含协议和端口。

1. 在存储主机上选一个已有的私有工作目录。以下命令只运行一次。两个输出目录必须尚不存在，且不能相互包含。

   ```sh
   umask 077
   ./hopaxis-archive --init --host archive.example.org \
     --data ./archive-data --client-out ./controller-client
   ```

2. 将 `controller-client/` 的三个文件 `ca.pem`、`client.pem` 和 `client.key` 通过可信渠道交给控制器，示例放在 `/etc/hopaxis/archive-client/`。确认权限和备份后清理临时副本。私钥使用所属服务账号可读的 `0600` 或 `0400` 权限。不要把存储目录、服务端私钥或 `archive.key` 复制到控制器或节点。持有这套客户端材料的程序具有完整审计读写和清理权限。
3. 在存储主机启动服务。建议用服务管理器托管前台进程，使用绝对路径，并在防火墙上仅放行控制器来源。默认监听 `127.0.0.1:9813`，跨机部署需要指定实际管理网 IP。

   ```sh
   ./hopaxis-archive --data ./archive-data --listen 10.20.0.8:9813
   ```

4. 在控制器现有启动参数中追加下列选项并重启控制器。容器部署时，证书目录需只读挂载到控制器实际可读的位置。也可使用 `HOPAXIS_AUDIT_SERVER` 和 `HOPAXIS_AUDIT_CLIENT_DIR`。独立存储启用后，`--audit-dir` 不再决定集中档案的位置。

   ```text
   --audit-server https://archive.example.org:9813
   --audit-client-dir /etc/hopaxis/archive-client
   ```

5. 在面板安装连接审计插件，选择集中留存的测试节点。用自有测试连接检查建连、结束、字节数、查询和保全。再检查缺口与待补报量。存储服务不可用时不会自动切换到其他档案库。持续故障可能超过节点队列容量，需及时恢复。

服务只接受经双向证书验证的 TLS 1.3 存储请求。初始化会建立独立信任链并丢弃签发私钥。没有公开的管理网页和通用 SQL 接口。请勿用会终止客户端证书验证的普通 Web 代理。每套服务和客户端证书仅供同一个逻辑控制器使用，多套独立面板应各自部署。

## 留存和维护

- 连接事件按开始时间的 UTC 日期分块，每块最多 256 条。当天事件优先快速压缩，再进行认证加密。历史块在留存维护时分批切换到更高压缩级别。冷热数据仍在同一个 SQLite 库内，不需要另挂冷盘。检索使用带密钥的块索引，解密后再逐条检查精确匹配。节点上报压缩和磁盘存储压缩是两个独立环节。
- 原有本机档案可由同一身份直接打开。历史逐条加密的连接记录会随留存维护分批转换，保留序号和保全状态。转换后旧版本无法读取新块，升级前需要一致性备份。切换至独立服务器不会搬运旧库或转换身份，旧档案须单独保管。需要回查时保留匹配版本与原机身份。
- 热、冷字节仅统计连接块的加密体。有效页包括记录和索引，文件占用还包括 WAL、共享内存及可重用页。清理属于逻辑删除，磁盘文件可能保留空闲页，备份副本也不会被自动删除。保全中的条目不会随普通记录到期，且会阻止整库清空。
- 独立服务器需单独备份。先暂停写入并等待补报完成，再停止服务，或使用支持 SQLite WAL 的一致性备份方案。妥善保存 `archive.key`、数据库和相应认证材料。缺少密钥无法打开档案。定期在隔离环境验证恢复和检索。
- 初始化生成的客户端证书有效期两年、服务端证书五年。到期前用两个新目录重新初始化一套证书，停止相关服务，配套替换服务端 `ca.pem`、`server.pem`、`server.key` 和控制器的三份访问文件。**保留原数据库和原 `archive.key`**，不要把新目录中的存储密钥覆盖到旧库。重启两端后复核已有记录和新写入，安全清理旧证书私钥与未使用的新密钥。
