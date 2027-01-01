# HopAxis

[English](README.md) · **简体中文** · [在线手册](https://loong1996.github.io/HopAxis/) · [正式版 v2.11.0](https://github.com/Loong1996/HopAxis/releases/tag/v2.11.0) · [离线手册](https://github.com/Loong1996/HopAxis/releases/download/v2.11.0/HopAxis-docs.zip)

HopAxis 让你用一个面板管理多台 Linux 主机的 **TCP 和 UDP 转发**。在模板中配置入口端口池、固定 IX 中转和访问规则。新建线路时选择落地，预览完整路径，提交后逐台核对节点回执。

<p align="center">
  <img src="docs/images/qinglan-desktop-zh-CN.png" width="73%" alt="桌面控制台显示五条示例线路、入口端口和已上报用量">
  <img src="docs/images/qinglan-mobile-zh-CN.png" width="21%" alt="手机控制台中的同一组线路">
</p>

截图来自 `main` 分支的青岚渡主题，使用本机测试节点。Docker 安装脚本当前选用 **v2.11.0**，正式版的默认主题和设置入口可能与 `main` 有差异。

## 一键安装 Docker 面板

在已安装 Docker Engine 和 Compose v2 的 Linux 新机上，以 root 身份执行。命令会直接运行[安装脚本](https://github.com/Loong1996/HopAxis/blob/main/scripts/install-panel-docker.sh)。有远端节点时，请先[规划可达的管理地址](docs/install-panel.md)。

```bash
curl -fsSL https://raw.githubusercontent.com/Loong1996/HopAxis/main/scripts/install-panel-docker.sh | bash -s -- install --language zh-CN
```

面板默认仅监听本机 `127.0.0.1:9800`。如果面板在远程服务器，请在自己的电脑上建立 SSH 隧道，保持该终端打开。

```sh
ssh -N -L 127.0.0.1:9800:127.0.0.1:9800 user@server
```

1. 按安装器打印的路径核对证书、读取初始密码，打开[首次设置](https://127.0.0.1:9800/setup)并改密。
2. 登录[管理台](https://127.0.0.1:9800/admin)，进入「节点管理 → 接入节点」，保存后复制一键接入命令，在转发主机上粘贴一次。命令含临时凭据，请勿转发。
3. [建立第一条线路](https://loong1996.github.io/HopAxis/route.html)，用实际应用验证收发。客户可以从[根地址](https://127.0.0.1:9800/)或 `/portal` 进入用户中心。

控制器负责管理配置，Node 承载转发流量。管理机也要转发时，请单独接入一个 Node。远端节点需要能直接访问管理地址或使用[管理中继](docs/management-relay.md)。

## 常用指南

- [原生 Linux 部署](docs/linux.md) · [国内镜像与离线安装](docs/china-install.md) · [升级与回滚](docs/update-center.md) · [排障](https://loong1996.github.io/HopAxis/diagnose.html)
- [统一访问控制](docs/access-control.md) · [自助转发套餐](docs/selfservice.md) · [应用中心与主题](https://loong1996.github.io/HopAxis/extensions.html)
- [功能开关](docs/console-settings.md) · [API 与 SDK](sdk/README.md) · [从 realmctl 迁移](docs/migration.md) · [第三方许可](licenses/)

## 从源码构建

仓库已包含构建好的面板资源，可以用 Go 1.26.12 直接编译。

```sh
go build -trimpath -o bin/hopaxis ./cmd/hopaxis
```

修改 [React 前端](https://github.com/Loong1996/HopAxis/blob/main/frontend/README.md) 后，先重新生成并核对产物，再回到仓库根目录运行上面的 Go 命令。

```sh
cd frontend && npm ci --ignore-scripts && npm run build && npm run check
```
