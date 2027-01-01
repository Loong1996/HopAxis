# 单独更新 Compose 宿主监管程序

一键安装的 Docker 面板或 Compose 节点可在 Linux 宿主机运行独立更新服务，负责验证镜像、执行回滚和核对健康回执。v2.14.0 起，标准一键面板还可按需发布管理端口，并在升级时选择同步更新宿主组件。旧面板首次接入新版功能可用[一次性修复命令](manage.md)。仅升级业务镜像时监管程序保持原版本。

从 v2.10.0 升级的部署，请在需要更新监管服务的**每一台宿主机**操作。建议在下一次升级业务镜像之前完成。例如要使用新版节点镜像下载缓存清理功能，先更新节点宿主机的监管服务。该命令不会追溯删除历史缓存。

## 1. 确认适用范围

仅支持标准安装器创建的下列独立 systemd 服务，且要求服务正在正常运行并处于空闲状态。

| 角色 | Compose 目录 | systemd 单元 |
| --- | --- | --- |
| `node` | `/etc/hopaxis/compose-node` | `hopaxis-update-hopaxis-node-node.service` |
| `controller` | `/opt/hopaxis` | `hopaxis-update-hopaxis-panel-controller.service` |

原生安装、独立 `docker run`、手工 Compose、自定义目录、覆盖单元以及与原生角色共用可执行文件的旧配置不适用。尚未接入宿主更新服务时，先阅读[更新中心](update-center.md)。普通业务升级与卸载见[本机维护命令](manage.md)。

## 2. 准备同架构的维护命令

若宿主机已有目标版本的受管 `hopaxis` 或 `hopaxis-cli`，直接进行预检。若命令缺失或版本较旧，可在已核实来源的新版离线发行目录中执行下列命令。

```sh
sudo sh ./install.sh --offline . --commands-only
```

也可在可信的 root 终端按[旧版补装命令](manage.md#旧版补装命令)在线补装。安装器先尝试 `/usr/local/bin/hopaxis`，原命令被占用时尝试 `/usr/local/bin/hopaxis-cli`，打印实际安装的命令。两处都有其他版本或本地程序时会停止，避免替换共用的原生引导程序。

## 3. 预检并更新

以下以补装命令 `hopaxis-cli` 为例。若安装器打印的是 `hopaxis`，将命令名换成 `hopaxis`。同机有两种角色时分开执行，先确认无升级、恢复或卸载任务。

```sh
sudo hopaxis-cli update node --supervisor --check
sudo hopaxis-cli update node --supervisor
```

只更新面板宿主机的监管服务时使用下面的命令。

```sh
sudo hopaxis-cli update controller --supervisor --check
sudo hopaxis-cli update controller --supervisor
```

`--check` 只读取本机记录并核验。正式操作会列出监管服务当前版本、目标版本和将保留的业务镜像版本。核对服务名后输入 `yes` 继续，直接回车取消。自动化可使用 `--yes`。`--version v2.14.0` 用于核对正在执行的维护命令版本，目标程序直接来自该命令，不发起下载。命令无需面板密码、节点令牌或 Docker 镜像仓库凭据。

只会重启表中指定的监管服务，期间更新中心会暂时显示未连接。业务容器、数据卷、业务网络、镜像和更新源配置保持不变。完成后应显示新监管程序版本及原业务镜像版本。若还需要更新业务镜像，另行使用 `hopaxis update node`、`hopaxis update controller` 或网页更新中心。

## 4. 拒绝操作或启动失败

命令会检查安装记录、项目及角色、配置摘要、目录所有者、程序架构与版本、当前活动进程、空闲心跳、待处理请求和监管锁。若有任务正在执行，先等原任务完成。服务有定制配置或检测到同版本不同摘要时，请保留现场并核对来源。

更换前会在原程序目录中试运行候选程序的 `version` 命令。更换后需要收到新进程的空闲心跳。若启动或回执失败，命令尝试恢复原程序及摘要并重启原监管服务。文件在操作中被替换、机器断电或无法确认新服务已停止时，可能留下 `.before-supervisor` 后缀的原副本。请先核实版本、记录和服务状态，避免直接删除副本或重复执行。

可在对应宿主机查看状态。只需执行本机已安装角色的那一行。

```sh
systemctl status hopaxis-update-hopaxis-node-node.service
systemctl status hopaxis-update-hopaxis-panel-controller.service
```
