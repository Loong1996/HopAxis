# 原生和 Docker 节点一键开启 BBR

在 **应用中心 → 功能插件** 安装或启用来源为 `hopaxis` 的 **BBR 参数管理**，选择 **一键开启 BBR**。这需要包含 `setup-bbr.sh` 的新版控制器和 Linux 节点。旧版发行包不会自动增加宿主机服务。

1. 选择节点。面板自动检查并展示执行位置、算法、默认队列和启动文件的变化。选择节点、检查、预览和安装插件都不会修改网络。
2. 默认选择「开机持久化」。需要随系统启动时，核对专用文件并勾选文件写入确认。只想试用时，取消「开机持久化」。若本机禁用了持久化，界面只提供运行值变更。
3. 点击「确认开启 BBR」。在「任务回执」核对 `bbr` 与 `fq`。只有看到成功回执才能确认本次写入通过读回核验。快速方案保留已保存的手动方案和已由插件管理的扩展值。
4. 要撤销时，先「检查网络参数」，再点「恢复原参数」。输入节点 ID，核对原值。之前由插件创建了启动文件时，须另行确认移除。

变更作用于这台 Linux 主机的 TCP 默认拥塞控制和默认队列，可能影响其他服务。[TCP 默认算法](https://docs.kernel.org/networking/ip-sysctl.html)主要影响新连接，已有监听套接字可能继续沿用原算法。设置[默认队列](https://docs.kernel.org/admin-guide/sysctl/net.html)不会直接替换所有网卡现有的队列。UDP 不使用 TCP 拥塞控制。

## 本机授权

| 节点环境变量 | 缺省值 | 设为 `0` 的效果 |
| --- | --- | --- |
| `HOPAXIS_ALLOW_BBR` | `1` | 关闭 BBR 参数写入和恢复，含持久化 |
| `HOPAXIS_ALLOW_BBR_PERSIST` | `1` | 仅允许变更运行值，不写入或移除启动文件 |

只有未定义或精确值 `1` 允许相应操作。显式空值和其他值均关闭该项。**默认授权不会自动开启 BBR**。只有主管理员确认后才会下发写入任务，其他插件和 API 密钥没有写入权限。显式关闭前请先还原不再需要的设置。关闭权限、删除方案和卸载插件都会保留当前网络参数。

- 使用同版 `join-node.sh native`、`docker` 或 `docker --compose` 接入时，两个值都默认为 `1`。原生模式写入 `/etc/hopaxis/node.env`，Docker 模式记录在容器环境和安装记录里。可在首次运行接入命令时设置以上变量。授权独立于更新、外置内核管理、主机防护和管理中继。
- 原生 systemd 服务保留动态用户和只读内核目录，由 `hopaxis-bbr.service` 读取 root 管理的 `/etc/hopaxis/node.env`，跟随节点启动和停止。OpenRC、SysV 由原生服务管理助手启动对应辅助进程。调整 `node.env` 后重启节点。手工以前台运行的节点若直接拥有系统写权限，也可以管理其所在网络命名空间的参数。
- Docker 的官方接入脚本会在 Linux **宿主机** 安装 `hopaxis-bbr-docker` 服务，前提是存在支持的 systemd、OpenRC 或 SysV 管理器且未关闭 BBR。绑定文件是 `/etc/hopaxis/bbr-docker.env`，由安装脚本维护。容器保留非 root 用户、只读根目录、`cap_drop: ALL`。无需特权容器、Docker 套接字或宿主机的 `/proc` 挂载。
- 若只使用原始 Compose 模板或自己执行 `docker run`，需在宿主机上完成下面的一次性安装。默认使用 host 网络。辅助服务保留独立的宿主机程序，更换容器镜像时保留该程序。升级该程序时，从已核验的新版目录用原节点 ID 和指纹重新执行安装命令。
- 宿主机服务只接受指定节点、控制器公钥指纹、本机实例和时限均匹配的签名指令。每台 Linux 宿主机用一个节点管理 BBR。重复接收同一指令不会重复改变参数。远程请求不包含可执行命令、内核模块名或配置路径。

## 已有节点怎么接入

先升级控制器和 Node 程序。旧版节点曾直接改过内核参数时，先在原运行环境用旧恢复记录还原，再迁移到辅助服务。安装器只处理有本机安装记录且未被修改的受管文件。

**原生**　使用同版 `join-node.sh upgrade` 或按[原生升级步骤](linux.md)更新程序和服务文件。只替换二进制不会增加新的 systemd 单元。启动后可在宿主机执行 `systemctl status hopaxis-bbr.service`。

**Docker**　从独立可信来源核对 Linux 离线包的 SHA-256。进入解压后同时含有 `setup-bbr.sh`、`SHA256SUMS` 和本机架构 `hopaxis-linux-*` 的目录。下方用示例节点 `edge-a`，指纹须替换成控制器的完整公钥指纹。面板中选择「未就绪」节点也能复制命令。

```sh
sudo sh ./setup-bbr.sh install --offline . --id edge-a --fingerprint "$HOPAXIS_FINGERPRINT"
```

脚本会核对本机架构和程序摘要。可另传环境变量 `HOPAXIS_SUMS_SHA256` 固定清单摘要。host 网络容器通过本地抽象 Unix 套接字连接，不用重建已升级的节点容器。辅助服务启动后等待心跳刷新，面板应显示「Docker 宿主机」。

独立网络的容器需要在上面的安装命令中追加 `--share-socket`，并在重建节点容器时只读挂载专用目录 `/run/hopaxis-bbr:/run/hopaxis-bbr:ro`。请保留原数据卷和身份。宿主机参数属于主机网络命名空间，独立网络内的连接有自己的内核设置。Docker Desktop 中运行的 Linux 主机与 macOS 或 Windows 主系统也分属不同环境。

服务维护命令为 `sudo sh /usr/local/lib/hopaxis/setup-bbr.sh pause`、`resume` 和 `remove`。移除辅助服务前请先确认是否要恢复参数。移除会保留恢复数据库和网络参数，不会关闭已经生效的 BBR。关闭持久化可在安装命令中使用 `sudo HOPAXIS_ALLOW_BBR_PERSIST=0 sh ./setup-bbr.sh install …`。节点和宿主机两侧都允许时才能持久化。

## 自定义参数

[内置清单 1.2.0](../internal/plugins/catalog/bbr.json)的 SHA-256 为 `6afef13bed5bd98b33e020fce8722d065a8a03fadfac3a5e6d31558d2e689d63`，继续兼容原安装记录。

选择「检查网络参数」查看实测值，展开「查看方案和恢复信息」核对可用算法。选择「核对并保存方案」，填写算法和队列，其他参数可留空。保存成功后只替换该节点的方案。检查或保存后的 5 分钟内，点「应用到节点」，核对差异和文件操作，输入完整节点 ID。涉及启动文件时还须单独勾选确认。确认只适用于当前管理员会话、节点身份、执行位置、安装版本、观测值和目标，最长有效 90 秒。变更任务有效期 1 分钟，超时后先重新检查。

内核尚未列出 BBR 时，支持按需加载的新版节点会在快速预览里提示。确认后先请求内核使用 BBR。内核缺少对应模块或不允许加载时，操作失败并检查原值。插件不下载模块，不更换内核。手动方案仍要求目标算法已可用。

## 参数范围

下表是插件自己的限制。TCP 选项的内核语义见 [Linux IP Sysctl 文档](https://docs.kernel.org/networking/ip-sysctl.html)。缓冲上限和 Fast Open 位掩码按本插件限定范围校验，其他内核取值会被标为不可用。

| 方案字段 | 内核键 | 允许值 |
| --- | --- | --- |
| `algorithm` | `net.ipv4.tcp_congestion_control` | 已加载的 `bbr`、`cubic`、`reno` |
| `qdisc` | `net.core.default_qdisc` | `fq` 或 `fq_codel`。另允许还原原有 `pfifo_fast` |
| `tcp_rmem` | `net.ipv4.tcp_rmem` | 接收缓冲的最小、默认、最大字节数 |
| `tcp_wmem` | `net.ipv4.tcp_wmem` | 发送缓冲的最小、默认、最大字节数 |
| `tcp_mtu_probing` | `net.ipv4.tcp_mtu_probing` | `0` 关闭，`1` 检测到 ICMP 黑洞时启用，`2` 始终启用 |
| `tcp_fastopen` | `net.ipv4.tcp_fastopen` | `0` 关闭，`1` 客户端，`2` 服务端，`3` 两端。应用程序仍须支持相应的套接字选项 |

两个缓冲字段各用三个非递减的十进制整数，每项为 4096 至 134217728 字节，使用一个空格分隔。未选择的扩展项保持运行值不变，字符串 `"0"` 表示显式关闭。缺失或无法安全还原的扩展项不能选入方案。当前算法或队列不在白名单内时拒绝写入。

### 启动文件和冲突

勾选「将方案写入启动配置」后，Node 先核验专用文件及其他常见配置源。已有同名文件须与节点本地记录的完整内容和权限一致。插件不会认领外部文件，也不会接受任意路径、键名、命令或脚本。

- 检查 `/etc/sysctl.conf` 及 `/etc`、`/run`、`/usr/local/lib`、`/usr/lib`、`/lib` 下的 `sysctl.d/*.conf`，识别点号、斜杠和通配符赋值。对同一参数的其他定义，即使值相同，也按冲突处理。其他目录的同名文件也会阻止写入，以免被遮蔽。扫描采用保守规则，可能包含系统实际未加载的配置。系统文件优先级参见 [sysctl.d(5)](https://man7.org/linux/man-pages/man5/sysctl.d.5.html) 和 [sysctl(8)](https://man7.org/linux/man-pages/man8/sysctl.8.html)。
- 「其他启动配置已设置」只列出键名。可取消持久化，只修改运行值，或由节点运维人员核对重复定义后重新检查。系统服务、云初始化或其他程序后续动态改写的值无法通过静态扫描预测。
- 专用目录须已存在。相关配置文件和目录须由 root 或 Node 进程用户持有，不允许组或其他用户写入。扫描遇到无法安全读取的配置、无法核验的符号链接或超限文件时拒绝持久化。单个文件最多 256 KiB，单个目录最多 1024 个条目。最多检查 256 个文件、合计 4 MiB。
- 第一次写入只允许新建文件，权限为 `0600`。以后持久化会用**本次方案列出的全部参数**替换该专用文件。未列出的参数不会继续写入启动文件，其当前运行值保持不变。普通运行参数方案始终不改启动文件。
- 插件不运行外部命令，不重新加载全局 sysctl 配置。写入成功仅表示当次运行值和专用文件已经核验。下次启动是否应用还取决于节点的系统服务、内核支持和挂载方式。

## 恢复和失败处理

在撤销本机授权前，先「检查网络参数」，再选「恢复原参数」。核对恢复目标和启动文件操作，输入节点 ID 并完成确认。只有保存在这台节点上的原值可以作为目标。已由插件持久化时，还原会移除本机管理的专用文件，需要两项本机授权。若发现文件被替换、删除或人工修改，请先在节点核对文件和本机恢复记录，插件不会强制覆盖。

- 辅助服务在第一次变更前把原值和未完成标记写入宿主机 `/var/lib/hopaxis-bbr/host.db`。手动直接写入的原生节点使用本机节点数据库。请备份对应的数据目录。后续首次选用某个扩展参数时，记录它当时的原值。重复应用不会覆盖已保存的原值。节点还记录专用文件的变更前后内容，只有记录与文件一致才可替换或删除。请保护并备份节点数据目录，控制器备份不能替代该记录。
- 写入、读回或保存成功回执失败时，执行端会尝试恢复**本次操作前**的状态。检测到第三方修改时不会用补偿覆盖它。补偿未确认或进程中断后保留恢复记录，阻止继续应用。此时先检查，再明确确认恢复到首次记录的原值。
- 还原成功后清除活动恢复记录。清除方案、停用、升级、卸载和 Node 重启都不会自动回写运行值或删除专用文件。需要恢复时请先安装并启用插件，确认原节点身份和本机数据仍在。

## 接口和版本兼容

只允许主管理员会话操作，读写 API 密钥均无权调用。沿用[插件管理接口](plugins.md#管理接口与审计)。快速操作以 `bbr.inspect` 的任务 ID 作为 `observation`。通过 `GET /plugins/bbr/{task}` 查询状态，成功后在预览请求中同时传入 `observation` 和 `quick`，取值为 `runtime` 或 `persist`。确认请求须保留相同的 `quick`，不传 `observation`。以下是保存方案时可选用的 `target` 示例，数值只说明格式。

```json
{
  "algorithm": "bbr",
  "qdisc": "fq",
  "tcp_rmem": "4096 131072 16777216",
  "tcp_wmem": "4096 16384 8388608",
  "tcp_mtu_probing": "1",
  "tcp_fastopen": "0",
  "persist": true
}
```

应用和恢复先请求 `POST /api/v2/plugins/prepare`，再向 `POST /api/v2/plugins/actions` 原样提交预览返回的 `target` 与一次性 `confirmation`，附上 `confirm_node`。当 `target.persist` 为真时必须另附 `"confirm_persist": true`。在恢复操作中，此标识代表还原启动文件到最初不存在的状态。不要为普通运行变更发送该确认。

旧版 1.0.0 只读清单与 1.1.0 运行参数清单继续按原摘要验证。建议先升级节点程序，再升级内置插件，重新保存方案。1.2.0 仅在双方协商 `bbr-tuning-v1` 后使用扩展字段。旧节点可检查基础值，不能确认 1.2.0 的扩展方案。旧控制器与 1.1.0 清单不能管理已保存的扩展恢复记录。外部插件无法获取本机恢复信息、检查持久配置或申请写入权限。

## 隔离验证

下列测试只使用临时模拟 procfs、临时配置目录、SQLite 和回环 HTTPS。浏览器测试需要 Python Playwright 和对应浏览器，使用模拟节点回执，不会启动真实节点。

```sh
go test -p 2 -race ./internal/plugins ./internal/node ./internal/control -run '^TestPluginBBR' -count=1
HOPAXIS_TEST_BBR_UI=webkit go test -p 2 ./internal/control -run '^TestPluginBBRBrowser$' -count=1
HOPAXIS_TEST_BBR_UI=chromium go test -p 2 ./internal/control -run '^TestPluginBBRBrowser$' -count=1
```

### Linux 实机内核与 Xboard 试用

在 Apple Silicon 开发机上，可使用仓库的 Virtualization.framework 测试环境。准备 Go 工具链、Python Playwright、Chromium 或 Chrome，以及已经核验的 Linux arm64 版 Realm 2.9.6 和 GOST 3.3.3。首次准备环境时，测试工具会下载并按锁定的摘要核验 Debian 镜像和 Docker 软件包。后续可以复用本机缓存。

```sh
python3 -B scripts/lab_linux/lab.py prepare --docker
python3 -B scripts/lab_linux/bbr.py --drivers "$DRIVER_DIR" --demo
```

`DRIVER_DIR` 是含有 `realm` 和 `gost` 的目录。试用模式启动临时本机控制器和两台无默认路由的 Debian 虚拟机。浏览器自动进入 Xboard「一键开启 BBR」，分别选择 `native` 或 `docker`。修改只发生在临时 Linux 内核中，关闭试用窗口后清理。请等待终端确认清理完成。

```sh
# 从 Xboard 页面确认变更，并读取两台宿主机的内核值与启动文件进行比对
python3 -B scripts/lab_linux/bbr.py --drivers "$DRIVER_DIR" --ui
# 核对原生、Docker、Compose、关机再启动、独立网络及还原
python3 -B scripts/lab_linux/bbr.py --drivers "$DRIVER_DIR"
```

测试会使用真实内核和容器，不能接入既有主机、节点或 Docker 端点。只测原生时可使用 `--mode native`，不需要驱动和 Docker。测试覆盖主机默认参数与恢复，不用来推断公网吞吐、丢包或现有连接的行为。
