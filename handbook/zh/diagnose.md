# 故障排查

按出现问题的环节检查配置。先记录发生时间、版本、任务号和最后一次成功回执。请勿在共享终端或工单中输出环境变量值、密钥、会话、令牌或原始备份。

## 面板访问失败

使用安装器打印的地址，核对默认回环端口、容器映射和 SSH 隧道。下例假定在默认 Docker 部署主机上执行，且已独立核对公开 CA。

```sh
curl --cacert /opt/hopaxis/controller-ca.pem https://127.0.0.1:9800/healthz
```

`HOPAXIS_LISTEN` 是进程绑定。`HOPAXIS_ADVERTISE` 是 Node 需要访问的完整 HTTPS 地址。`HOPAXIS_TLS_CERT` 与 `HOPAXIS_TLS_KEY` 应成对配置。端口映射、反向代理与 DNS 要同步核对。试用地址未能访问时，等待 180 秒回退后检查[管理 HTTPS](../../docs/panel-setup.md)。

## 节点不能登记或断连

检查 `HOPAXIS_CONTROLLER`、`HOPAXIS_NODE_ID`、`HOPAXIS_FINGERPRINT`、系统时间和证书。管理代理通过 `HOPAXIS_PROXY_FILE` 首次配置。普通网页代理终止 TLS 会影响 Node 客户端证书，应保留直接管理地址或 TLS 透传。管理代理不会代替安装下载镜像。

## 初始化失败或数据库只读

检查 `HOPAXIS_DATA`、`HOPAXIS_DB_DRIVER` 和 `HOPAXIS_DB_DSN_FILE`。控制器与节点的持久目录必须独立。检查外库账号、TLS 主机名、存储空间、连接文件权限和单写锁。在「数据库与备份」复制脱敏状态。切换中断时保留原文件，先按[恢复流程](recovery.md)确认唯一写入端。

## 下载或更新失败

核对架构、版本目录、`SHA256SUMS`、`HOPAXIS_MIRRORS` 和 `HOPAXIS_MIRROR_ONLY`。更新索引为 `HOPAXIS_UPDATE_INDEX`，离线版本目录为 `HOPAXIS_PACKAGE_DIR`。摘要或版本不符时，重新核对可信来源。不要关闭验证。

## 门户或回调失败

| 现象 | 优先检查 |
| --- | --- |
| `/portal` 返回 404 | 是否启用用户与套餐，反向代理是否透传 `X-HopAxis-Portal` |
| 收到付款但未发放 | 核对 `/api/v2/pay/hook/{provider}`、订单号、金额与币种，使用管理端查单和补偿 |
| 登录回跳错误 | 核对 `/api/v2/portal/federation/callback/google` 或对应平台路径及协议、域名、端口 |
| 机器人无响应 | 核对 `/api/v2/bots/telegram` 或 `/api/v2/bots/discord`、接收方式及签名头 |

回调必须保留原始请求体、方法、参数和验签头。查看[支付](../../docs/payments.md)、[登录](../../docs/federation.md)和[监控日志](../../docs/monitoring-v24.md)。
