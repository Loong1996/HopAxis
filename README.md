# realmctl

用面板或命令行管理 [Realm](https://github.com/zhboner/realm) 端口转发。一台机器可以独立运行，也可以管理多台已授权服务器。

[下载正式版](https://github.com/Loong1996/realmctl/releases/latest) · [v0.12.0 发布说明](docs/releases/v0.12.0.md) · [安装与升级](docs/setup.md) · [运维与恢复](docs/operations.md) · [第三方 API](docs/open-api.md) · [SDK](sdk/README.md)

## 一键安装

适用于 Linux amd64、ARM64 和 ARMv7。新机器使用 systemd 时，依次安装程序、启动核心服务并打开临时面板。

```sh
curl -fsSL https://github.com/Loong1996/realmctl/releases/latest/download/install.sh | sh
cd ~/realmctl
sudo ./realmctl service install
sudo ./realmctl panel
```

已有安装请先[备份并升级](docs/setup.md#一键安装)。下图和简写命令适用于 v0.12.0 及以上版本。

## 使用面板

在自己的电脑上另开终端，把 `user@server` 换成服务器的 SSH 登录地址。

```sh
ssh -N -L 127.0.0.1:8686:127.0.0.1:8686 user@server
```

打开 [127.0.0.1:8686](http://127.0.0.1:8686)，输入服务器终端显示的临时口令。关闭临时面板不会停止常驻转发。需要固定账号或面板自启时，参阅[面板配置](docs/console.md)。

1. 在「白名单」添加来源 IP、网段或域名。默认防火墙生效时，空白名单会拒绝外部新连接。
2. 在「转发规则 → 添加转发」填监听端口和下一跳主机。端口相同时，下一跳端口留空即可。
3. 要复制访问地址或复用下一跳，点「服务器」里对应机器旁的地球图标，填一次[公网 IP 或域名](docs/servers.md#对外访问地址)。

![转发规则，隔离环境示例](docs/images/simple-home.webp)

[手机版](docs/images/simple-mobile.webp) · [地址设置](docs/images/simple-entry.webp) · [多端口配置](docs/servers.md#同一台目标机器配置多个端口) · [批量迁移](docs/fleet.md#批量操作复制与迁移)

## 在服务器上

也可以直接用命令行。示例只放行一个来源，将这台机器所有 IPv4 接口的 443 端口转发到 `10.0.0.8:8443`，默认使用 TCP 和 UDP。请替换示例地址。

```sh
sudo ./realmctl allow add 203.0.113.10
sudo ./realmctl rule add 443 10.0.0.8:8443
sudo ./realmctl status
```

`./realmctl help` 查看常用命令，`./realmctl help all` 查看完整参数。原有的 `allow add ip` 和 `rule add --listen … --remote …` 仍可使用。

## 串两台

在「服务器 → 添加服务器」通过 [SSH](docs/console.md#在面板中) 或[配对码](docs/servers.md#第一次配对)接入两台机器。入口放行客户端，中转放行入口的实际来源地址。在「更多 → 线路管理」选择入口和中转，填写落地地址，预览后确认。[查看双跳示例](docs/paths.md)

| 操作 | 入口 |
| --- | --- |
| 服务器接管、升级和回滚 | [更多 → 全局总览](docs/adoption.md) |
| 跨机搜索、拓扑和告警 | [更多 → 全部规则、网络拓扑或告警](docs/fleet.md#全局视图) |
| 计量与配额 | [更多 → 流量统计](docs/traffic.md) |
| 导入、导出或回退配置 | [更多 → 事件记录 → 配置历史](docs/fleet.md#历史导入与恢复) |
| API 监听与证书 | [更多 → 服务与登录 → 第三方 API](docs/console.md#第三方-api) |
| 第三方应用授权 | [更多 → 应用接入](docs/open-api.md) · [OpenAPI](internal/web/openapi.yaml) · [NodeInject](docs/xboard-integration.md) |

## 自己编译

使用 Go 1.26.12，在项目根目录运行 `make build` 生成 `bin/realmctl`。Linux 交叉编译可用 `make linux-amd64`、`make linux-arm64` 或 `make linux-armv7`。面板随程序打包。[Go 依赖许可](docs/LICENSE-Go.txt) · [发版流程](docs/setup.md#发版)
