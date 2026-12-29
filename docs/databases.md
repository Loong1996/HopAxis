# 控制器运行主库与加密快照

默认配置将控制器状态保存在本机 SQLite。新部署可显式选择 MySQL 8.4 或 PostgreSQL 17 作为**运行主库**，直接读写原生业务表。使用 SQLite 的控制器还可以将[加密快照](#sqlite-控制器的加密快照)保存到独立的 MySQL 或 PostgreSQL 库。两种用法使用不同的表和恢复流程。Node 始终使用本机 SQLite。

## 选择运行主库

| 模式 | 启用条件 | 备份与恢复 |
| --- | --- | --- |
| 本机 SQLite | 不设置下列两个环境变量 | 管理面板、`hopaxis admin`、`hopaxis restore` 或加密快照命令 |
| MySQL 8.4 | `HOPAXIS_DB_DRIVER=mysql` 和 `HOPAXIS_DB_DSN_FILE` | MySQL 原生工具，保留 InnoDB 表、约束、触发器和自增状态 |
| PostgreSQL 17 及以上 | `HOPAXIS_DB_DRIVER=postgres` 和 `HOPAXIS_DB_DSN_FILE` | PostgreSQL 原生工具，保留 public 模式、序列、函数与触发器 |

请先创建专用空库和专用账号，允许初始化表、约束、索引、触发器和 PostgreSQL 函数，允许后续读写。请使用直连、可写、持久的单一主实例，并启用 TLS 验证。数据库保存控制器的管理 CA 私钥、凭证、配置和账单，应限制访问权限并为存储和备份配置加密。下文有 [DSN 文件示例](#准备连接)，运行库请换用独立库名，例如 `hopaxis_runtime`。服务器、文件路径及初始管理员密码需按部署环境设置。

```sh
export HOPAXIS_DB_DRIVER=mysql
export HOPAXIS_DB_DSN_FILE=/secure/mysql-primary.dsn
hopaxis controller --data /var/lib/hopaxis/mysql-controller --password-file /secure/admin
```

PostgreSQL 示例使用独立数据目录和 DSN。

```sh
export HOPAXIS_DB_DRIVER=postgres
export HOPAXIS_DB_DSN_FILE=/secure/pg-primary.dsn
hopaxis controller --data /var/lib/hopaxis/pg-controller --password-file /secure/admin
```

确保服务重启时仍提供同一组变量、同一个数据目录和对应 DSN。只配置一个变量、驱动不支持、主库不可用或目录中已有 `controller.db` 时，启动会失败。首次连接会创建原生表，并将数据库中的安装标识绑定到本机 `controller.db.external`。标识不含 DSN。已绑定的目录拒绝切换到其他库、空库或因缺少环境变量而创建 SQLite 库。保留本机目录和自有 TLS 证书。更换机器时须先隔离旧实例，再使用已完整恢复的对应主库及新的专用目录。

外部主库首次初始化请指定 `--password-file` 或 `HOPAXIS_ADMIN_PASSWORD_FILE`。程序不会生成本地 `admin-password`。重置管理员密码前停止控制器，保留相同的两个主库环境变量，在已绑定的原数据目录运行 `hopaxis passwd --data /var/lib/hopaxis/pg-controller < /secure/new-password`。该命令只更新 HopAxis 管理员密码，不修改数据库账号。原控制器仍在运行、绑定文件缺失或主库不匹配时会拒绝操作。

### 单写和兼容性

- 控制器在本地加文件锁，在同一条业务连接上持有 MySQL `GET_LOCK` 或 PostgreSQL 会话级 advisory lock。第二个控制器即使换目录也不能取得同一主库的写锁。连接丢失后不自动重连。检查 `/healthz`、确认旧实例已退出并检查最近一次事务结果后再重启。请勿使用事务池、读写分离代理、多主集群、自动切主或多个活跃控制器。控制器无法识别所有中间代理。数据库锁不能跨两个独立实例隔离写入。
- MySQL 使用 8.4 系列、InnoDB 和 `utf8mb4_0900_bin`，要求正常启用自动提交、外键和唯一检查。请为大目录调高服务端和驱动的单包上限。PostgreSQL 要求 17 或以上、UTF8、可写主库和专用 public 模式。容器已验证 MySQL 8.4、PostgreSQL 17。不要混用快照表、旧 SQLite 导出的 SQL 或其他应用表。MySQL 建表过程中断后若标识缺失，程序拒绝自动续建，请核对原因并重新准备专用空库。
- 业务表、主外键、唯一限制与触发器在两个后端分别定义。行号排序使用显式自增列，PostgreSQL 作业编号使用 `RETURNING revision`。业务值通过参数绑定。启动时检查已知模块结构和登记过的语句，未登记语句或参数数量不符会被拒绝。升级涉及结构变化时请先在隔离副本预演，暂不提供自动跨版本表结构迁移。

### 订单账单索引

首次打开新库、升级旧库或恢复备份后，控制器会尝试为 `commerce_orders` 补建非唯一索引 `commerce_orders_account`。MySQL 和 PostgreSQL 按 `(account,rowid)` 排序。SQLite 的普通索引自带行号，只需索引 `account`，另用部分索引 `commerce_orders_pending_account` 加速翻页时的待处理订单计数。已有同名索引会保留。索引不改变订单、行号、v2.1.0 结构签名或外部归档格式，回滚无需删索引。MySQL 可能自动用新复合索引承担原先单列索引的外键检查。

首次建索引会读取订单表并占用额外磁盘，订单较多时请预留启动时间，避开备份窗口。已有主库的运行账号缺少建索引权限或遇到锁冲突时，控制器会记录告警并继续使用原查询，下次启动再试。MySQL 仅尝试原地在线建索引。MySQL 的元数据锁和 PostgreSQL 的表锁在此次建索引时单次最多等待 1 秒，实际构建时间另计。连接中断、主库身份或结构校验失败仍会阻止启动。

### 外部运行主库的备份

外部主库的面板备份和 SQLite 快照备份、恢复命令会被拒绝。请使用对应数据库的原生一致性备份，例如 MySQL `mysqldump --single-transaction --triggers` 或 PostgreSQL `pg_dump -Fc`。保留整个应用库、安装标识和编号生成器，另行保管启动配置、自有 TLS 凭据与数据目录。备份期间避免 DDL。恢复到独立库时先隔离原控制器，按原厂工具流程完整还原，核对身份指纹、目录版本、作业、节点状态和账户余额后再切换。原生库不执行 SQLite 的 `VACUUM`。目前不提供 SQLite 与外部主库之间或两种原生主库之间的在线转换。切换环境变量不会迁移历史数据。

## SQLite 控制器的加密快照

以下命令用于 SQLite 控制器。确保执行备份或恢复的进程未设置外部运行主库变量。两种外部快照库都支持列出、核验、跨库复制和恢复快照。MySQL 用 `MEDIUMBLOB`，PostgreSQL 用 `BYTEA` 保存分块密文。备份时可以继续处理业务，恢复时只能写入新目录。两次备份之间的变更不会自动同步。

## 准备连接

1. 在可信数据库服务器上建一个专用空库，例如 `hopaxis_backup`。为每个独立控制器使用独立的库或 PostgreSQL 模式。写入端需要建表、创建外键、查询和插入权限，读端只需查询两张表。首次 `backup` 或复制到目标库时自动建表。只读命令不会初始化空库。
2. 将 DSN 和独立的 age 备份口令分别放在仅运行用户可读的文件中，例如权限 `0600`。口令须为 16 至 1024 字节，建议使用随机生成的长口令，异地保管。文件末尾的换行会被移除。不要把口令、DSN 或私钥写进命令行和日志。
3. 在能访问本机控制器目录的环境执行命令。配置可信的临时目录 `TMPDIR`，备份期间为 SQLite 明文副本和 age 密文各留一份磁盘空间。正常退出会删除临时目录。若主机崩溃，检查并妥善处理遗留的 `hopaxis-database-*` 目录。使用容器时，在与控制器相同的主机上挂载数据卷和凭据，确保可以访问 SQLite 的 WAL 与共享内存文件。

以下示例使用 TLS。请替换用户名、密码、主机、证书路径和数据库名，按相应驱动格式转义。MySQL 示例要求系统信任数据库证书。

`/secure/mysql.dsn` 使用 Go MySQL 驱动格式。

```text
archive:PASSWORD@tcp(mysql.example.org:3306)/hopaxis_backup?tls=true&timeout=10s
```

`/secure/pg.dsn` 使用 PostgreSQL 连接 URL。

```text
postgres://archive:PASSWORD@postgres.example.org:5432/hopaxis_backup?sslmode=verify-full&sslrootcert=/secure/pg-ca.pem&connect_timeout=10
```

## 在线备份与跨库复制

在控制器所在主机上执行以下命令。示例中的 `jq` 只用于读取 JSON，也可手动复制完整的 `id`。

```sh
set -eu
umask 077
result=$(hopaxis database backup --backend mysql --dsn-file /secure/mysql.dsn \
  --data /var/lib/hopaxis/controller --passphrase-file /secure/backup-key)
printf '%s\n' "$result"
id=$(printf '%s\n' "$result" | jq -er .id)

hopaxis database list --backend mysql --dsn-file /secure/mysql.dsn --limit 20
hopaxis database verify --backend mysql --dsn-file /secure/mysql.dsn --id "$id"
hopaxis database copy --backend mysql --dsn-file /secure/mysql.dsn --id "$id" \
  --target-backend postgres --target-dsn-file /secure/pg.dsn
hopaxis database verify --backend postgres --dsn-file /secure/pg.dsn --id "$id"
```

可直接使用 `--backend postgres --dsn-file /secure/pg.dsn` 备份。反向复制时交换来源和目标。复制只传输密文，保留 ID 和元数据，不需要口令，也不会删除源记录。所有操作支持 `--timeout 15m` 设置数据库操作超时，默认 15 分钟。大库需根据磁盘和网络速度适当调大。

- `id` 是完整 age 密文的 SHA-256，用 64 个小写十六进制字符表示。应将可信 ID 单独保存，恢复时必须指定，不能自动选择最近的一份。独立加密的两次备份会产生不同的 ID。
- `created_ms` 是备份开始时的 Unix 毫秒时间，`revision` 是快照中的目录版本，`bytes` 是密文字节数。清单中的元数据可明文查询，目录版本相同的两次备份可能包含不同的账单、用量和审计记录。`list` 默认显示最近 50 项，可指定 1 至 1000 项。
- `verify` 检查分块序号、长度和完整密文摘要，不需要口令。它无法确认口令可用或元数据可信。请定期在隔离环境实际恢复并核对控制器身份与业务数据。

## 恢复与迁移

需要尽量缩小迁移缺口时，暂停配置变更和其他写入，停止旧控制器后再执行最后一次 `backup`。在线快照只包含读取时已提交的事务。迁移完成前保留原数据库和最后一份可信备份。

```sh
hopaxis database restore --backend postgres --dsn-file /secure/pg.dsn \
  --id "$id" --passphrase-file /secure/backup-key --data /var/lib/hopaxis/controller-new
```

程序先验证密文，再复用 `hopaxis restore` 的 age 解密、SQLite 完整性、身份、目录和作业检查。只向新的空目录发布 `controller.db`，拒绝覆盖原库。恢复命令不会启动服务。核对版本和证书指纹，另行还原自有 TLS 证书、私钥和启动配置，确认旧实例已隔离后再切换数据目录。节点私钥及尚未上报的用量不在快照中。检查备份之后发生的撤销、付款、用量与任务回执，详见[备份与恢复](operations.md#备份与恢复)。

## 事务与容量

备份通过独立的 SQLite 只读事务固定视图，用在线备份 API 逐页复制，保留隐式行号并包含已提交的 WAL 数据。快照复制完成后立即释放读事务，再做完整性检查和加密。复制期间 WAL 可能增大。不要直接复制运行中的 `controller.db`。

建表与上传事务分开。每次上传把 `hopaxis_snapshots_v1` 中的一条清单和 `hopaxis_blocks_v1` 中的全部 256 KiB 分块写入同一事务，最后一块可较短。提交前回读整份密文校验，重复 ID 会报错。读取使用可重复读事务。跨库复制先完整下载、校验，再在目标库提交，两个数据库间没有分布式事务。若提交时断网，请在目标库按报错中的 ID 运行 `verify` 确认结果。

每次备份都是全量快照，上传时还要回读一次。为源库、临时目录、外部库和数据库事务日志预留空间。命令不自动定时或清理历史，可用系统定时任务调用并监控退出状态。制定保留策略前先确认另一处可信副本能够恢复。

## 本地验证

需要 Go、Docker 和 OpenSSL。以下脚本使用临时 MySQL 8.4 和 PostgreSQL 17 容器，共用隔离的回环网络，不发布宿主端口。退出时清理测试容器与匿名卷。

- `scripts/test_database_runtime.sh` 对每个引擎使用独立的新库，验证控制器登录、单写锁、目录与作业、重启、节点交换和去重、账户结算、双因素、插件与探测。
- `scripts/test_database.sh` 验证在线 WAL、分块上传、跨库复制、错误口令、拒绝覆盖、事务回滚、损坏检测、恢复后的指纹和二进制数据。
