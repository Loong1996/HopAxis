# 更新和回滚

升级前备份数据。从 `/admin` 登录新版面板，在「节点维护 → 升级预检」确认版本、架构、执行权限和空间。旧机器若有 `noexec` 限制，可复制原机检查指令或使用已绑定的 SSH 主机修复。成功切换后会清理本机重复下载，保留上一版、离线源和共享缓存。

安装了新命令的 Linux 主机可先执行 `sudo hopaxis update --check`，再运行 `sudo hopaxis update`。同机两个角色请加 `controller` 或 `node`。受管 Compose 可另行[更新宿主监管服务](../../docs/compose-supervisor.md)。卸载前用 `sudo hopaxis uninstall --check` 查看范围，默认保留数据，只有 `--purge` 会清空所选角色的受管数据。详见[旧版补装和清理](../../docs/manage.md)。

v2.14.0 先核验本机缓存，再经面板按版本和架构取包。面板缺包时按授权补齐，失败后是否直连 GitHub 取决于面板与节点策略。旧节点首次升级仍按原策略下载，Compose 还需新版宿主更新服务。可在「节点维护」查看来源、进度和 SSH 一次性命令。详见[下载顺序与离线策略](../../docs/node-mirrors.md)。

升级入口和 IX 后，在「转发线路」打开「显示白名单」，或点击节点名称，在「入站访问控制」按端口查找。打开「线路诊断 → 一键诊断」，用客户端发起一次实际访问。双协议线路会分开列出 TCP 和 UDP，UDP 落地不回复空包时请核对实际业务回传。可在「通知与日报」分别订阅异常与恢复。详见[线路诊断](../../docs/route-health.md)。

节点默认允许按需测速和经逐次确认的路由诊断，不需要手填环境变量。核对「监控与测速」的实际端口，按需只允许相邻上游访问。已有显式关闭和范围限制继续生效。详见[端口与授权](../../docs/observe.md)。

主管理员可在「更新中心」选择版本和目标。普通在线一键 Docker 新装会在受支持的 Linux root 和 systemd 环境接入专用更新服务。其他控制器需单独授权。升级前核对版本，已接入的节点默认以当前面板版本为升级目标，可手动选择其他兼容的更高正式版。v2.14.0 原生和独立 Docker 节点默认允许程序升级。在 systemd 主机上由向导新装的正式版 Compose 节点可更新整个镜像。先在节点详情核对更新方式，已接入的节点无需重复授权。下方命令只检查环境，不应用变更。

## 首次授权

下载并核对同版 `setup-updates.sh`。官方原生 Linux 控制器可运行以下检查。

```sh
sudo sh setup-updates.sh native controller
```

采用官方单文件 Compose 部署时，核对实际项目和配置文件路径。以下示例仅适用于项目名为 `hopaxis` 的安装。

```sh
sudo sh setup-updates.sh docker controller --project hopaxis --file /opt/hopaxis/compose.yaml
```

核对预检结果并做好备份后，才为所选命令追加 `--apply`。它可能重启服务或重建容器。自定义 Compose 或非 systemd 环境请先看[更新中心](../../docs/update-center.md)。控制器容器无需挂载 Docker 套接字。

## 选择版本

在更新中心检查版本，查看变更摘要和每台机器的能力。先更新控制器，等重新登录并确认节点回连，再选一小批节点。检查流量、错误、订单与监听回执后继续下一批。

受限网络可手动输入版本并使用可信本机目录或 HTTPS 镜像。禁止回源且无索引时，不会自动发现版本。

## 出现异常

先查更新任务与本机监管回执。候选进程未通过就绪检查时，等待自动撤回。需要手动回滚时，核对上一版本是否存在，也可在历史版本中选择兼容目标。

回滚程序会保留当前数据。若兼容性检查提示旧版无法处理现有权限、计量或在途任务，请先在当前版本处理。数据库恢复使用[独立流程](recovery.md)。

## 一键 Docker 面板的旧宿主机

镜像、宿主机命令和监管程序有独立的版本。若已有 `hopaxis` 但没有升级或卸载命令，在面板宿主机核对下载来源后执行一次下方命令。

```sh
curl -fsSL https://github.com/Loong1996/HopAxis/releases/download/v2.14.0/install.sh | sudo sh -s -- --repair-host
sudo hopaxis status
```

安装器验证现有程序及安装记录，刷新独立命令和已接入的标准监管服务，保留数据与镜像。原生服务共用的程序和来源不明的程序保持原样。如提示备用名，改用 `sudo hopaxis-cli status`。若未接入监管服务，先按[更新中心](../../docs/update-center.md)完成授权。

后续在更新中心勾选「同时升级宿主机命令和监管服务」，或运行 `sudo hopaxis update controller --sync-host`。面板通过健康检查后，监管服务核验并安装本机命令，再安排自身独立升级。任务结束后用 `sudo hopaxis status` 核对三个版本。
