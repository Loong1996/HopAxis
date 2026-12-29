# 安装、镜像与 Node 升级验收

在源码根目录以普通用户执行。准备好本项目要求的 Go 工具链及本地模块缓存、Python 3.9 以上、OpenSSL、curl 和常用的 POSIX 打包工具。临时目录需允许执行脚本，主机需允许绑定 IPv4 回环端口。无需 sudo、Docker 守护进程、systemd 或公网。

```sh
python3 -B scripts/test_dist.py
```

脚本用临时项目运行实际的 `scripts/package.sh`，按架构生成有不同标记的程序和驱动，并用模拟的 Buildx 记录目标平台与镜像标签。随后在临时目录构建当前源码的 HopAxis，执行 `mirror keygen`、`mirror prepare`、`mirror serve`。所有客户端使用同一份签名发布目录。证书和密钥仅用于这次测试，不加入系统信任库。程序不读取工作区的 `dist/` 制品，也不覆盖 `bin/hopaxis`。

## 通过标准

应看到 5 组测试全部通过并以 `OK` 结束。测试夹具沿用 [安装测试](../scripts/test_china_install.py) 的版本号和临时根目录。下表列出每组实际检查的内容。

| 测试 | 预期结果 |
| --- | --- |
| `test_prepare_is_atomic` | 清单摘要错误、单个制品损坏或目标版本已存在时，拒绝发布，既有文件保持不变，无暂存目录残留。 |
| `test_read_only_mirror` | 回环 HTTPS 支持 GET、HEAD、Range 和签名下载。目录、目录外文件及未列入制品名单的文件不可读，PUT 返回 405。 |
| `test_install_and_docker` | 每种架构分别执行严格镜像下载与离线安装。核对原生程序、两个服务、Realm、GOST、许可文件、模拟 Docker 导入的内容及标签。离线模式没有 curl 调用。 |
| `test_reject_corruption_and_origin` | 严格模式配置 GitHub 或缺少可信摘要时，在下载前拒绝。在线和离线遇到损坏文件均退出，保留已安装程序，不调用 Docker 导入。 |
| `test_node_updater` | 三种架构分别校验清单摘要、Ed25519 签名、程序摘要及版本。缓存命中免下载，损坏缓存重新下载。离线包缺失、损坏、摘要正确但版本不同均拒绝且不联网。错误公钥或严格模式配置 GitHub 时拒绝在线升级，保留原候选程序。 |

| 模拟 Linux 与 Docker 架构 | 原生程序和 Node 制品 | Docker 构建平台 | Docker 导入文件 |
| --- | --- | --- | --- |
| x86_64 | `hopaxis-linux-amd64` | `linux/amd64` | `hopaxis-docker-linux-amd64.tar.gz` |
| aarch64 | `hopaxis-linux-arm64` | `linux/arm64` | `hopaxis-docker-linux-arm64.tar.gz` |
| armv7l | `hopaxis-linux-armv7` | `linux/arm/v7` | `hopaxis-docker-linux-armv7.tar.gz` |

## 隔离与范围

安装脚本在副本中重定向系统路径，模拟 root、系统版本、systemd 和 Docker 命令。curl 包装器记录每次调用，只向本次测试的 `127.0.0.1` 端口发送 HTTPS 请求，禁止重定向。Node 测试使用临时 Go overlay 增加包内测试，调用真实的升级下载函数，拨号前检查目标地址。Go 构建和测试关闭模块代理下载，缺少本地依赖时会直接失败。

本验收验证文件选择、信任校验、下载、缓存和暂存。模拟程序只实现 `version`，模拟 Docker 文件只记录平台与标签。它不证明真实 Linux 二进制可在各 CPU 运行、镜像可启动、外部 CDN 可用或 Node 完成真实重启回连。测试用的版本号不表示正式发行包包含当前源码功能。

以下补充检查覆盖多镜像重试、驱动压缩包校验、重定向策略、缓存及维护回执。最后一项中的受管升级回退测试只在 Linux 运行，其他系统会显示 `SKIP`。

```sh
python3 -B scripts/test_china_install.py
GOPROXY=off GONOPROXY=none go test -p 2 -mod=readonly -count=1 ./internal/distribution ./internal/updater
GOPROXY=off GONOPROXY=none go test -p 2 -mod=readonly -count=1 -v \
  -run '^(TestUpdateMirrorsCapability|TestManagedMirrorUpgradeAndRollback)$' ./internal/node
```

部署时请参考[国内安装](china-install.md)、[制作只读镜像](distribution.md)与[节点升级](node-mirrors.md)，从独立可信渠道核对清单摘要或签名公钥。
