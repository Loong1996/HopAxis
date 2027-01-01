# HopAxis 开发版离线试用

本目录由当前源码在本机生成，程序版本为 `dev`。正式版安装脚本和默认下载地址对应 v2.4.0。请在独立测试主机或独立目录使用开发版，保留生产控制器和 Node 的数据、证书及卷。不要将本地开发包作为正式升级源。

- `hopaxis-dev-linux.tar.gz` 包含 Linux 三架构程序、可选的 Realm 和 GOST、文档、SDK、独立模块、主题与插件示例、服务模板与许可。
- 三个 `hopaxis-docker-linux-*.tar.gz` 是 Docker 整镜像，各自同时包含控制器和 Node 两个运行角色。按 Docker 服务端架构选择一个。使用本目录的 `compose.yaml`，项目名 `hopaxis-dev`，镜像标签 `hopaxis:dev`。
- `hopaxis-manage.sh` 用于在 Linux 宿主机管理已存在的本机服务。Android 的 `HopAxis-debug.apk` 仅供开发试用，使用一次性签名，后续安装可能需要先卸载。未签名 APK 和 IPA 需自行签名。OpenWrt ipk 仅用于架构与包管理器匹配的设备。

## 一键启动集成版面板

若已收到单文件安装包，请先独立核对整个包的摘要。Linux x86_64 在放置该文件的目录执行 `bash HopAxis-panel-linux-amd64.run install --language zh-CN --profile full`，ARM64 或 ARMv7 改用对应文件。它包含启动面板必需的镜像，目标机仍需已有 Docker 与 Compose。使用完整交付目录时，先核对该批次清单的独立摘要，再在目录内执行

```bash
bash install-panel-docker.sh install --language zh-CN --profile full --version dev --offline "$PWD" --sha256 "$TRUSTED_SUMS_SHA256"
```

仅执行其中一种安装方式。默认管理入口为目标机的 `https://127.0.0.1:9800/admin`，使用 SSH 本地转发访问，首次密码存入安装目录的私有文件。仅转发场景可改 `--profile light`。详情见离线归档中的 `docs/install-panel.md`。

## 从这批文件接入新机

先独立核对外层 `SHA256SUMS` 的摘要。控制器可用 `hopaxis mirror prepare` 生成公开目录，也可启用专用缓存后在「节点运维 → 节点安装包 → 离线导入」导入此目录中的文件。请参阅归档内 `docs/node-packages.md`。向导默认生成 Linux 原生 systemd 完整命令，等服务提示登记后再领取令牌。参阅 `docs/onboarding.md` 与 `docs/ssh-install.md`。控制器、程序和安装脚本请使用同一套开发包，多个 `dev` 构建要按清单摘要区分。

## 首次启动

开发版全新控制器只启用核心功能。打开「应用中心」选择需要的应用。开启「用户与套餐」后可从根地址 `/` 或 `/portal` 访问用户前台。开发版可以查看更新中心，正式版本切换需要受管的 Linux 正式发行程序。要亲手试用升级和回滚，请在源码目录运行 `python3 -B scripts/demo_update_center.py --mode docker` 或选用 `--mode native`，准备条件见归档中的 `docs/update-center.md`。演练独立于常驻实例。只做转发可以保持轻量模式。使用国内服务器时，可在得到可信文件后完全离线部署。安装开发包必须显式选择 dev。完整部署与恢复步骤见归档内的 `docs/deployment-cn.md`。

在已验证的完整开发包目录中，可在专用 Linux 机器上执行以下任一命令。安装原生服务只准备文件，尚需配置地址、信任和登记令牌。

```sh
# 安装 Linux 节点和两个配套驱动
sudo env HOPAXIS_VERSION=dev sh install.sh node --drivers --offline "$PWD"
# 或根据架构自动导入 Docker 镜像
HOPAXIS_VERSION=dev sh load-image.sh --offline "$PWD"
```

## 在 Linux 上试用 Docker

下面的校验命令假定已复制整个目录。在可信管理网络上操作，保护首次凭据。已有同名开发版项目时请使用新的项目名和未占用的端口。

```sh
set -eu
umask 077
sha256sum -c SHA256SUMS
case "$(docker info --format '{{.Architecture}}')" in
  x86_64|amd64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  armv7l|armv7) arch=armv7 ;;
  *) echo '不支持的 Docker 架构' >&2; exit 1 ;;
esac
docker load -i "hopaxis-docker-linux-$arch.tar.gz"
export HOPAXIS_IMAGE=hopaxis:dev
export HOPAXIS_PUBLISH=127.0.0.1:19810
docker compose -p hopaxis-dev up -d --pull never controller
docker compose -p hopaxis-dev logs controller
```

等日志显示控制器已启动，再执行以下命令。将初始密码文件存放在私有目录中。

```sh
umask 077
docker compose -p hopaxis-dev cp controller:/data/admin-password ./dev-admin-password
docker compose -p hopaxis-dev cp controller:/data/controller-ca.pem ./dev-controller-ca.pem
chmod 600 ./dev-admin-password
```

用可信渠道核对证书和日志指纹。管理电脑通过 SSH 转发本机 TCP 19810 后访问 `https://127.0.0.1:19810/admin`。测试完成可用 `docker compose -p hopaxis-dev stop controller` 停止控制器，保留卷。不要在生产环境关闭证书校验。

## 原生运行

Linux amd64 示例使用未占用的回环端口和独立目录，不安装系统服务。

```sh
tar -xzf hopaxis-dev-linux.tar.gz
cd hopaxis
./hopaxis-linux-amd64 version
./hopaxis-linux-amd64 controller --listen 127.0.0.1:19810 --data ./demo-controller
```

控制器只管理。需要转发时，另开一个 Node 并使用独立数据目录。请先读归档内 `docs/capabilities.md`、`docs/automation.md` 与 `docs/ix.md`。未配置真实支付、通知、DNS 或其他外部服务。
