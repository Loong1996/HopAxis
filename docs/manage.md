# 通过 SSH 管理本机服务

登录已部署 HopAxis 的 Linux 主机，进入源码目录，运行 `sh scripts/hopaxis-manage.sh` 查看帮助。离线包根目录中如有同名文件，可将路径换成 `./hopaxis-manage.sh`。执行前先核对来源和校验值。脚本只管理登录主机上的一个现有角色，不连接面板或其他服务器。

| 操作 | 说明 |
| --- | --- |
| `status` | 默认操作，显示目标和当前状态。读取成功即可返回 0，停机时也能查询 |
| `logs [行数]` | 最近 30 行的事件摘要，可传 1 到 200 |
| `version` | 查看已安装程序的版本或已有容器的镜像版本标签 |
| `start` | 启动当前已停止的服务 |
| `stop` | 停止正在运行的服务 |
| `restart` | 重启正在运行的服务。已停止时需明确使用 `start` |

## systemd

适用于[原生安装](linux.md)的 `hopaxis-controller.service` 与 `hopaxis-node.service`。本机同时承担两种角色时分别管理。使用有权限的账号执行，脚本不会自动提权。

```sh
sh scripts/hopaxis-manage.sh controller
sh scripts/hopaxis-manage.sh node version
sudo sh scripts/hopaxis-manage.sh node logs 50
sudo sh scripts/hopaxis-manage.sh node restart
```

最后一条命令会显示目标状态和确认提示。核对后输入 `restart hopaxis-node.service` 并回车，输入其他内容或直接回车取消。需要交互式 SSH 终端。启动、停止和重启均不修改开机自启设置。

## Docker Compose

使用[部署时](docker.md)的项目工作目录与项目名。仓库自带 Compose 文件默认项目名为 `hopaxis`。如果部署时用了 `-p`，这里填写当时指定的值。目录可含空格，请正确引用路径。

```sh
sh scripts/hopaxis-manage.sh --compose /srv/hopaxis --project hopaxis controller status
sh scripts/hopaxis-manage.sh --compose /srv/hopaxis --project hopaxis controller logs 20
sh scripts/hopaxis-manage.sh --compose /srv/hopaxis --project hopaxis node version
sh scripts/hopaxis-manage.sh --compose /srv/hopaxis --project hopaxis node restart
```

重启示例的确认语为 `restart hopaxis/node`。先核对显示的目录、完整容器 ID、项目和角色。只读取本机 `/var/run/docker.sock`，使用 Compose 项目、工作目录、角色和常规服务容器标签定位目标，核对标准镜像入口和角色参数。没有匹配项、存在多个副本、使用自定义入口或确认期间目标发生变化时，脚本会停止操作。容器尚未创建时请按部署文档单独初始化。此脚本不会加载 `.env`、下载镜像、重建容器、创建卷或应用新的 Compose 设置。仅支持标准本机 Docker 套接字。

## 查看结果

- 停止或重启 Node 会中断该机的转发连接。控制器停机期间管理功能不可用，仍在运行的 Node 继续执行已确认的版本。操作后脚本会再次检查进程或容器状态，还需在面板上核实节点在线和业务可达性。
- 日志仅输出识别出的启动、配置生效、连接异常、证书续期、采样失败等事件及时间，其他内容隐藏并计数。系统日志沿用主机时间，容器日志取 Docker 的时间戳。脚本不展示命令行、环境变量、原始错误和连接串。排障需要原文时，在受控终端单独查看，分享前请脱敏。
- 版本命令识别正式版本号与 `dev`。若已替换磁盘程序但尚未重启，或使用 Node 自升级，实际运行版本请在面板「节点维护」核实。
- 在源码目录执行 `python3 -B scripts/test_manage.py` 可检查参数、命令范围、日志隐藏、交互确认与目标变化保护。此测试使用临时模拟命令和伪终端，不调用真实 systemd 或 Docker。
