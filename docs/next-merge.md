# D03 · 向已有业务的面板增量合并

## 使用条件

仅目标控制器的**主管理员**可在「系统运维 → 增量合并」或 `hopaxis merge` 使用。入口支持已存在节点、规则和交易的面板。只读员工、普通客户、临时支持会话、API 令牌和跨站请求均无权操作。轻量版也可使用该按需功能，导入不会启用应用或创建常驻任务。保留 `restore` 原空库恢复、`migrate` 本地转换和 `handoff` 单写交接流程。

1. 在来源侧取得经授权的离线副本，记录来源控制器公钥指纹和原文件 SHA-256。请从独立可信记录核对来源，不能只以同一次上传给出的值判断身份。优先使用加密备份。原数据库文件须为已完成的独立快照，禁止拷贝运行中缺少 WAL 内容的主文件。
2. 从独立可信记录核实目标 HTTPS 地址、控制器公钥指纹和目标数据目录。预留解密临时副本与目标备份所需空间。推荐业务低峰操作。来源和目标均应先完成正在下发或回退的作业，目标只允许一个受保护写连接。临时目录必须可写，且支持同一文件系统的硬链接。
3. 核对当前目标余额、待付款、签约、有效期、待提现与预扣金额。导入以两边是不同控制器身份为前提。同一签发根需要单写交接或恢复。已经迁过的同一来源必须保持原命名空间。
4. 预览和提交都先取得目标一致性快照，加密后重新解密验证摘要。相同内容仅在旧备份权限和摘要再验证通过后复用。任一次备份检查失败都会停止本次操作。回执中的 SHA-256 对应**加密文件**。备份位于目标数据目录 `merge-backups/target-<引擎>-<内容摘要>.age`，权限 0600。独立保管原目标 `update-backup.key`，勿连同归档向外提供。合并操作不会自动清除已保存的恢复点。

| 来源 | 准备与验证 | 适用范围 |
| --- | --- | --- |
| SQLite 控制器 | 普通受保护备份或加密 `age` 归档，核对公钥指纹或摘要，验证签发链、数据库结构、完整性与外键 | 控制器业务与资源。未加密副本还需明确允许明文，服务端要求文件摘要 |
| MySQL / PostgreSQL 控制器 | 现有交接、更新或合并功能生成的 HopAxis 加密外部归档，结构须匹配。校验表、列、各表摘要、行数、编号和来源版本 | 只将已验证的值装入私有临时 SQLite，目标保留自身主库绑定。原生 SQL 数据转储、在线 DSN 和普通 SQLite 备份接口不能代替该归档 |
| 普通迁移目录 | 独立 `spec.Catalog` JSON，稳定的 `--source` 标识及摘要。必须包含独立节点定义，不能伪造受管客户身份 | 资源目录及其约束。请使用仅含待迁移数据的目录，避免把目标数据重复放进来源 |
| realmctl v0.12.0 | CLI 通过 `--legacy-data` 从本地离线目录执行原转换器，再提交转换后的目录 | 旧转换器支持的静态来源、节点、模板及规则。不能转换的动态白名单、集成凭据和待处理变更仍会阻止转换 |

来源文件上限 1 GiB，目录上限 32 MiB，清单上限 1 MiB。单次裁决至多 10,000 项且仍受清单大小限制。原备份口令只在本次核验时解密使用，长度 16 到 1024 字节。控制器不接收任意服务器路径。临时文件在私有目录建立，普通 SQLite 源用只读、不可变连接检查，打开后即解除文件名。对外部归档的临时物化只使用程序内置表与列，来源不能提交 SQL。正常退出或校验失败会清理临时文件。异常掉电时应先隔离服务并按私有备份等级检查 `.merge-input-*`、`merge-backups/.stage-*` 暂存目录。

## 面板流程

1. 打开「系统运维 → 增量合并」，核对目标主库与公钥指纹。选择加密归档并输入原口令和来源公钥指纹或原文件 SHA-256。若使用明文 SQLite，请明确勾选并输入独立核对的文件摘要。浏览器会先识别文件头，格式不符时不会上传。目录模式需输入稳定标识和 SHA-256。
2. 「核验并预览」会展示目标恢复点、目录版本、分币种新增实收、余额及佣金净增、历史流量字节、附件大小和各类新增、复用、复核、跳过数量。编号映射每页 500 项。预览翻页会重新读取所选文件并验证同一影响摘要，不会延长确认期限。合并后的回执可从服务端直接翻页。
3. 逐项裁决并填写核实依据。选择「重新预览」直至没有待裁决冲突。账号选择会影响授权、支付和资源归属，后续可能出现新的端口或支付冲突。缺少独立依据的冲突需先在原数据来源处理，禁止伪造历史流水绕过。
4. 核实最终影响摘要，勾选确认并输入末 8 位。后台检查完整摘要、同一管理会话、同一文件和全部裁决。预览 15 分钟过期，重启后重新预览。确认写入前会重新核对目标版本、合并涉及的身份和账务。若状态变化，重新预览后再决定。
5. 网络中断或会话过期后，登录并检查「合并记录」。列表保留最近 64 批，已知批次编号可直接取回执。原会话重复发送相同的已确认请求可取回原回执。再次上传同一来源快照会复用稳定映射，新的核验回执可以是 `unchanged`。同一时刻只处理一个合并请求。

## 命令行

下列路径指操作者本机的可信离线资料。`target_pin`、`source_pin` 和 `impact` 由操作者通过独立记录或最终预览核对。请使用新文件名，已有文件不会被覆盖。管理员密码、一次性动态码、解密口令和明文 SQLite 使用 0600 或更严的普通文件。命令行不接收口令字面值。开启两步验证的管理员在每次调用时附加 `--otp-file`，每次提供新的有效码。

```sh
umask 077
hopaxis merge --controller https://target.example.test \
  --fingerprint "$target_pin" --password-file ./target-admin \
  --from ./source.age --source-fingerprint "$source_pin" \
  --passphrase-file ./source-pass --out ./first-review.json
```

首次可能返回 `blocked`。按每个 `conflicts[]` 的 `key` 与 `options` 填写私人裁决文件。以下是结构示意，编号须换为同一来源当前输出的实际值，核实依据须如实填写。

```json
[
  {"key":"account-…","action":"separate","target":"archive@example.test","reason":"已核验独立邮箱和原账户归属"},
  {"key":"node-…","action":"reuse","target":"edge","reason":"已独立核对目标节点登记及地址"},
  {"key":"port-…","action":"move","target":"21002","reason":"已核对所有入口及预留端口"}
]
```

```sh
hopaxis merge --controller https://target.example.test \
  --fingerprint "$target_pin" --password-file ./target-admin \
  --from ./source.age --source-fingerprint "$source_pin" \
  --passphrase-file ./source-pass --decisions ./decisions.json \
  --out ./ready.json
```

需要查看剩余映射时追加 `--mapping-page 2` 等并改用新的 `--out` 文件。确认时回到第一页，使用最终 `review` 输出的完整 `digest`。CLI 每次重新登录与预览，输出省略确认令牌，摘要不一致时不会落库。

```sh
hopaxis merge --controller https://target.example.test \
  --fingerprint "$target_pin" --password-file ./target-admin \
  --from ./source.age --source-fingerprint "$source_pin" \
  --passphrase-file ./source-pass --decisions ./decisions.json \
  --confirm "$impact" --out ./receipt.json
```

明文 SQLite 可显式使用 `hopaxis restore --merge --from ./source.db --allow-plaintext --sha256 "$source_sha256"`。CLI 也接受独立核对的 `--source-fingerprint`，并在本机计算完整文件摘要随请求交叉检查。普通目录用 `hopaxis migrate --merge --from ./catalog.json --source office-2026`。旧目录直接使用 `hopaxis migrate --merge --legacy-data ./readonly-copy --node office-edge --source office-2026`，必要时加 `--address`。上述命令都应附加同样的 `--controller`、`--fingerprint`、`--password-file` 和新的 `--out`。`--merge` 要紧跟子命令。目录标识为 3 至 64 个 ASCII 字母、数字、点、下划线或短横线，以字母或数字开头。换标识相当于另一来源，严禁用它绕开旧映射。

## 冲突裁决与实际写入范围

以来源签发根的稳定标识或指定目录标识隔离编号，再按对象类型和原编号登记映射。原始文件摘要用来核对本次文件。相同业务快照即使重新加密或换成明文，仍能识别同一笔记录。控制器来源的目录版本早于已接受版本时拒绝。出现不一致的已确认余额流水、支付、订单、佣金、回复或附件时阻止覆盖，需要核实原始凭据。对一般配置的来源侧修改可选择保留目标内容。独立来源不能共用同一个目录标识。

| 资料或表 | 实际处理 | 管理员复核 |
| --- | --- | --- |
| `commerce_accounts`、`external_links` | 账号编号重映射，重建可核实的邀请关系。新账号关闭，密码不可登录，换新邀请标识。外部身份只保留不具登录能力的来源摘要 | 同名、同邮箱或同原编号不自动合并。`separate` 需独立的新邮箱，`omit` 跳过该客户及归属业务。仅同一外部提供者与同一主体唯一匹配时才提供 `link`，仍需指定经核实的目标账号。关联时撤销该目标客户旧会话，保留其原凭据。新账号须线下核实后设置新密码并单独启用，第三方绑定在目标重新办理 |
| `versions` 当前目录、入口组与出口组、节点、商家映射、落地、模板、服务 | 组成员、路径、出口与目标按新编号映射。节点只登记定义。新规则停用，重建后的监听与路由必须和目标原状一致。新增目录只写已完成的本地记录 | 节点地址或编号重复可 `copy`。仅地址符合时才可 `reuse`，需明确填目标编号。商家映射用 `endpoint` 另填核实的地址端口，完全一致才允许复用。端口冲突可 `move` 输入空闲端口，或 `park` 暂存为停用意向。启用前检查全部入口、NAT、主机排除、预留、合同和实际占用 |
| 托管 WireGuard、需证书或外部驱动的模板 | 托管隧道只保存重映射的定义。依赖目标侧配置的模板保留隔离引用 | 在回执「编号映射 → 复核定义」查看。目标重新建立隧道、密钥和对端授权，绑定本地证书与驱动，真实登记新节点，再走原规划器预览和下发。合并本身不创建凭据、后台命令或节点作业 |
| `usage`、逻辑入口历史 | 按来源、日期、节点、角色、服务和监听记录累计值，再导入新增差额。历史入口关联支持用户与规则归属、历史分组及日报排行。主机原始用量单独使用历史别名，不触发目标主机额度。不会重放原批次 | 历史数字回退或缺口变化时要求核实后 `keep`。预览原始字节包含所有角色，日报只计实际入口。UTC 以外的旧日期若缺目标时区切片会标示采样不全。主机人工校正、当前网卡和调度策略须重新核验 |
| `commerce_plans`、`commerce_grants`、`commerce_subscriptions`、自助归属与授权、个人组 | 停用新套餐，保留原期限、已售库存及订阅引用。原授权不直接扩大已上架目标套餐权限。导入自助授权停用且暂停，保留规则归属和个人分组。旧预留端口不抢占现有预留 | 核实套餐绑定、模板白名单、目标范围、客户购买资格、额度和端口。核对后重新授权，逐项上架或启用。需单独重新确认预留、赠量和自动续费。原有目标自助授权及入口预留保持独立 |
| `observe_schedule`、日报计划、按量计费方案与续期规则 | 保留禁用的复核资料，包括来源时区与时间、按量费率、应付记录和关联编号。原计划不会自动运行 | 在回执对照原单据后重新授权测试、配置接收者与时间。核实按量历史截止点，结清原合同后在目标重新签约 |
| `pay_orders`、`commerce_orders`、`commerce_ledger` | 分币种保留实收，验证实际结算、冻结报价、手续费、客户、直付订单或充值引用，按顺序勾稽所有余额与流水。目标账本只增加新差额。原支付商户改为隔离标识，无收银台和后续查单。未结算项只留历史供核对 | 同渠道交易号碰撞时先核实收款归属并 `verify`，仅原商户、客户、币种及金额均符合且目标已入账的正式充值可单独 `reuse`。其他重复收款须先纠正来源或跳过相关账户。原预扣、迟到或未交付收款必须在原商户另行核实，不自动补款、退款或发放 |
| `commerce_withdrawals` 及独立佣金账本 | 对照逐笔变动、可用、预留、待确认和冲正记录，保留原结余。待确认的佣金和未结提现需 `hold`，不触发自动结转。已结算提现保留状态，不导入原收款人明文、密钥或可下载凭证 | 建议先在原系统结清。已隔离的待核项只供对账，不能从回执发起转账或自动退款。原付款凭据和原系统密钥须独立留存 |
| `commerce_tickets`、`commerce_replies`、工单附件 | 复核原账号、发件人、回复序号、附件大小、格式和内容，更新接收方容量。保留内部备注的权限边界，清除旧员工指派和诊断授权。不改变目标附件开关 | 已在目标独立处理的讨论不会被覆盖。需要时选择 `keep`。旧服务和诊断需重新核实权限再关联。附件容量按单工单 8 MiB、单客户 16 MiB、控制器 32 MiB 校验 |
| `events`、`versions` 历史 | 审计事件保留时间、来源、伪名和对象摘要。历史版本仅留摘要。当前目标版本和运行中数据继续归目标所有 | 保留受保护的源副本以供后续查验。原历史不可直接在目标回放为执行任务 |

只导入上表业务所需的受控记录。原来的管理员、角色、客户登录密码、会话、API 令牌、验证码、兑换码库存、私钥、机器人绑定、待发送消息、站点脚本、AI 待办、主机处置、政策开关、作业及节点控制队列均不会复制到目标运行环境。`bots/`、`assistant/`、`website/` 等来源键值不接受整库覆盖。

## 接口和可复现核对

目标签发的主管理员安全 Cookie 只允许同源调用。`GET /api/v2/merge` 返回目标公钥、主库类型和近期批次。`GET /api/v2/merge?id=批次编号&page=2` 取已确认的第二页映射。另传 `kind` 与 `source` 可查看允许复核的停用定义，`source` 使用该回执的原编号。

预演与确认分别调用 `POST /api/v2/merge/preview`、`POST /api/v2/merge/apply`。请求使用 `multipart/form-data`，第一段 `manifest` 是 JSON，第二段 `source` 是源文件原始字节。清单字段为 `format`（`backup` 或 `catalog`）、`source`、`sha256`、`fingerprint`、`allow_plain`、`passphrase`、`decisions` 和可选 `mapping_page`。页面从 1 起算。翻页使用相同文件与裁决，只能用原第一页取得的确认令牌。提交的清单另携带 `preview` 及 `confirm`，后者是首份完整的 `digest`。同一确认凭据始终绑定会话、来源和核对结果。旧凭据用于不同资料时拒绝。超时后查回执，切勿自动切换来源标识重试。

管理界面和 CLI 复用上述受保护接口。入口分别位于 `internal/dashboard/assets/merge-panel.js` 和 `internal/cli/merge.go`。核心逻辑在 `internal/control/merge_*.go`。归档、表结构检查及单写连接位于 `internal/persist/merge_archive.go`、`external_archive.go`。来源映射、允许复核的定义、回执及恢复标记以 `merge/v1/` 隔离存入原有 KV，不创建新库表。普通节点 SDK、员工和个人凭据均不能执行该管理操作。

## 失败处理与回退

**提交前或提交中失败**。业务写入、变更版本、映射、批次与审计在同一事务完成。事务中途报错即回滚，保留已经核对过的恢复点。先查「合并记录」。若没有成功回执，可在排除原故障后按原来源重新预演。重复提交原始请求需同一会话且确认令牌仍有效。对相同文件换来源标识会破坏去重依据。

**成功提交后需要恢复**。恢复整个快照会把目标还原到该次提交前的时间点。建议先评估是否能在当前版本仅停用有关的新资源，并保留新增账务。需要完整回退时按以下步骤操作。

1. 先隔离所有可能写入同一身份的控制器、机器人、付款回调和节点接入，记录截止时间、已确认批次及备份摘要。在当前状态另存受保护快照，并单独导出 C16 全部支付、余额、订单和佣金账单，保留审计、工单、订阅、用量及节点状态。对仍在途的支付按商户原始凭证单独列清单。
2. 从合并回执确认该次**实际提交**的备份文件名和密文摘要，勿误用较早一次预览生成的恢复点。独立核对密钥文件来源与权限。选择与备份一致的数据库引擎。只向新的空库和空数据目录恢复，先使用制作该备份的兼容版本验证。
3. 核对快照内管理身份、控制器公钥、已登记节点和原线路。逐笔比较恢复点之后发生的交易、调整、发放、退款、提现、密码撤销、规则与授权变动。应先在隔离的新实例用原业务接口核对并补录获得批准的差额或补偿。若出现无法安全重建的后续事实，保留新版本并继续核对，不能直接切回旧状态。不可简单重放支付回调、批量码、命令或消息队列。恢复后如有原凭据失效、权限降低或已撤销客户，先在新实例恢复这些限制。
4. 确认截止时间后的新数据均有处理记录，核对 C16、B11、账户结余和原商户凭据。确保只保留一个活动写入端，再逐步恢复入口、观察回执。保留原有两套受保护资料，直至业务复核结束。
5. 如还要切回 v2.2.0，先核查 `GET /api/v2/updates/compatibility` 和已有降级检查。首次导入支付、订单、订阅、自助授权、佣金或提现时保留该次合并前备份指引，阻止旧版直接接管隔离记录。普通目录与纯预览不会新增该阻断。使用首次受限批次之前的备份完成恢复后，重新检查全部降级条件，仍有其他警告时保持当前兼容版本。后续发生的每笔交易都须单独保留和核实。

SQLite 恢复示例。`archive`、`recovery_key`、`expected_sha256` 和 `empty_dir` 均来自操作者独立核实的受保护资料。

```sh
test "$(shasum -a 256 "$archive" | awk '{print $1}')" = "$expected_sha256" &&
  hopaxis restore --from "$archive" --data "$empty_dir" \
    --passphrase-file "$recovery_key"
```

MySQL 或 PostgreSQL 的恢复目标需为同一引擎的新空库，使用指向新库的私有 DSN 文件。仅在已确认旧写入端隔离后传 `--source-isolated`。使用自有 TLS 的实例还需提供匹配的 `--tls-cert` 和 `--tls-key`。目录、主库和凭据交接沿用原流程。

```sh
HOPAXIS_DB_DRIVER="$verified_engine" HOPAXIS_DB_DSN_FILE="$new_dsn_file" \
  hopaxis handoff restore --data "$empty_dir" --from "$archive" \
    --sha256 "$expected_sha256" --passphrase-file "$recovery_key" \
    --source-isolated
```

## 隔离验收与证据

测试使用临时数据库、回环控制器、真实本机浏览器引擎、临时密钥和受控交易资料。没有真实付款、退款、外发邮件、聊天投递或生产节点接管。下表证据位于 `bin/next-release/commerce/`。

| 检查 | 通过的场景与边界 | 日志或文件 |
| --- | --- | --- |
| 原版与普通目录 | `aba2308d13b362eb32a6024964bd349671afa4b9` 生成的 v2.2.0 SQLite 与加密备份，目标也有账号和交易。重复合并无重复余额、流水、工单或附件，源文件摘要不变。普通目录与 realmctl v0.12.0 格式的人工夹具只读迁入，旧静态白名单保留 | `delivery-legacy-merge.log`、`merge-cli-format-fixed.log` |
| 真实操作界面 | Chromium 宽 1360 中文浅色，WebKit 宽 320 英文深色。读取原版加密备份，误选明文时没有上传，处理重名账号、重复节点、错误摘要、确认与回执。505 项资源全部可翻页，已确认回执保留裁决与核实依据 | `merge-ui-chromium-1360-delivery.log`、`merge-ui-webkit-320-integrated.log`、`merge-chromium-1360-*.png` |
| 角色与身份 | 访客、客户、受限员工、跨源请求、携带令牌的请求和其他登录会话均不能确认。相同邮箱无关联权限，同一第三方标识也需主管理员明确指定并且只撤销该账号会话 | `merge-mapping-pages.log`、`merge-first-reconcile.log` |
| 事务与恢复 | 在支付、订阅和余额入账后由测试触发器拒绝工单写入，验证所有业务变动回滚。排障后原确认仅写入一次。新快照只追加余额及用量差值，目标余额有变更时旧摘要拒绝。将合并前、合并后又记入 12 分的两个 SQLite 加密快照分别恢复至空目录。前一份为 2 户、目标推广人 210 分、0 条收款，后一份为 4 户、222 分、1 条收款。运行中的隔离目标仍为 222 分 | `merge-duplicate-transfer-verified.log`、`merge-source-safety.log` |
| 实收记录去重与归属 | `TestMergeDuplicateReceipt` 使用两份同商户、同客户的模拟已收款。先单独核实绑定和商户，复用同一笔 100 分的余额充值，两边各有 200 分独立余额，合并后共 500 分。再次导入无增量。`TestMergeCorruptFinancialAndFileRejected` 在附件与收款归属损坏时阻止写入 | `merge-duplicate-transfer-verified.log` |
| 入口组、出口组与隧道 | `TestMergeGroupedTunnelIsolation` 在模拟节点通过正常能力授权后提交待执行的 WireGuard 配置。选择隔离复制两台同名节点，核对两组、隧道成员及两端引用全部重映射。目标未建立隧道、路由或监听，复核定义中未携带对端授权与命令状态，重复合并无增量。未在宿主启动真实 WireGuard | `merge-groups-first.log`、`delivery-authority-race.log` |
| 真实外部引擎 | 本机临时 Docker 私有网络内 MySQL 8.4、PostgreSQL 17 各三个空库。加密快照、带业务目标、二次去重、XLSX 与第三库恢复。MySQL 用例 20.80 秒，PostgreSQL 用例 22.06 秒，未计镜像和容器准备时间。验证了同引擎导入，未对生产规模、跨引擎组合或自有 TLS 证书做实机承诺 | `delivery-merge-external.log`、`scripts/test_merge_external.sh` |
| 业务对账 | `TestMergeReceiptBook` 在同一测试中执行直付、九折续费、重复签名通知、兑换、计佣与冲正、主机用量校正。2.10 CNY、1.01 USD、101 JPY、1.123456789012345678 USDT 分别与 C16、B11 和合并预览核对。7 分兑换只进余额，佣金 11＋10－10 后余额 11 分。主机原始 578023 字节校正为 452200，入口与中转各 14000 字节，日报实际入口 14000。重复导入后相同 | `merge-bridge-reversal-xlsx.log`、`TestMergeReceiptBook-all.xlsx` |
| 两边都有运行中自助授权 | `TestMergeSelfLease` 使用隔离控制器和受控节点回执。原端口 21000 与原预留保留，导入规则单独裁决 21002，归属重映射，授权暂停，未创建新监听 | `merge-business-bridge.log` |

```sh
GOMAXPROCS=2 go test -p 2 -mod=readonly -count=1 \
  ./internal/control ./internal/cli -run '^TestMerge'
sh scripts/test_merge_external.sh
python3 -B scripts/test_merge_journey.py \
  --binary "$new_binary" --source-binary "$original_v220" --work "$work"
python3 -B scripts/test_merge_journey.py \
  --binary "$new_binary" --source-binary "$original_v220" --work "$work" \
  --browser chromium --width 1360 --pages
python3 -B scripts/test_merge_journey.py \
  --binary "$new_binary" --source-binary "$original_v220" --work "$work" \
  --browser webkit --width 320 --pages --english
```

`original_v220` 为从指定基线独立构建的本机 CLI。`new_binary` 为当前工作树构建的本机 CLI，`work` 为新的私有临时目录。浏览器脚本需本机 Playwright 和对应引擎。外部数据库脚本仅使用已存在的本地镜像、私有回环和一次性测试凭据，普通单元测试默认跳过外部数据库夹具。
