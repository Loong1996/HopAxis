# HopAxis 支付与余额充值

管理员在「账户与计费 → 支付渠道」选择收款渠道及单笔限额。登录用户从用户中心 `/portal` 的充值入口访问面板同源路径 `/pay`，按人民币金额创建待支付订单。支付完成后刷新订单，再从余额购买套餐。所有通道默认关闭。余额只记人民币，USDT 报价和收款由商户的 GMPay 网关处理。面板未提供退款、拒付冲正、外币兑换或钱包托管。

## 先准备商户配置

1. 在支付机构申请对应产品，自行确认商户能否收取 CNY。准备公网可达的 HTTPS 域名和受信任证书，保证网关能原样提交回调。代理不得改写请求正文、查询参数或验签头。控制器还承载双向 TLS 节点通信，反向代理部署需保留 Node 直连或 TLS 透传。
2. 将商户配置写入控制器本机的私有 JSON 文件，单独加密备份。敏感值不放命令行、前端、代码仓库和普通配置导出。控制器数据库备份不含这个文件，但包含账户、账务和待支付链接。
3. 设置环境变量 `HOPAXIS_PAYMENT_FILE` 为控制器进程可读的文件路径，重启控制器。配置错误时所有通道停止接单。只配置需要的通道，不要复制下方占位凭据到生产。
4. 在「支付渠道」核对模式和异步通知地址，选择「配置渠道」，保存单笔下限、上限和启用渠道。默认每笔 1 至 1,000 元。文件存在也不会自动开通。更换商户、应用、公开地址、模式等需要再次启用。私钥轮换时先处理完旧订单。
5. 管理员和用户会话独立，管理员登录不能代替用户创建付款订单。先用独立测试环境验证配置。带「测试」标识的订单只记录渠道确认结果，不会增加余额。正式渠道会产生真实的资金交易。

配置示例只展示 Stripe 测试模式。`origin` 必须是完整的 HTTPS 源站，可以包含端口，不带路径、查询参数和结尾斜杠。

```json
{
  "origin": "https://panel.example.org:9810",
  "channels": {
    "stripe": {
      "merchant": "acct_EXAMPLE",
      "secret": "sk_test_REPLACE_ME",
      "webhook": "whsec_REPLACE_ME",
      "live": false
    }
  }
}
```

systemd 部署时可以为 `hopaxis-controller` 配置服务覆盖项，通过 `LoadCredential` 将密钥文件提供给低权限控制器。Docker 部署时请将私有文件只读挂载到控制器，确保容器 UID 能读取该文件，避免挂载到 Node。

```ini
[Service]
LoadCredential=payment.json:/etc/hopaxis/payment.json
Environment=HOPAXIS_PAYMENT_FILE=%d/payment.json
```

```yaml
services:
  controller:
    environment:
      HOPAXIS_PAYMENT_FILE: /run/secrets/payment.json
    volumes:
      - /secure/hopaxis/payment.json:/run/secrets/payment.json:ro
```

## 各支付通道

键名填写在 `channels` 下。每项都要填写 `merchant` 和 `live`。`private_pem` 指本地商户 RSA 私钥的 PEM 内容，支持未加密的 PKCS#1 或 PKCS#8。`public_pem` 指支付平台的 RSA 验签公钥 PEM 内容，使用 PKIX 格式。两者须为不同的密钥，至少 2048 位。请用本地 JSON 序列化工具写入 PEM 字符串，换行由 JSON 的 `\n` 表示。

| 通道 | 其余配置及商户身份 | 通知与结算 |
| --- | --- | --- |
| `stripe` | `merchant` 为 `acct_` 开头的商户 ID。`secret` 填匹配模式的服务端密钥。`webhook` 填该端点的签名密钥。支持 `live: false` | [Stripe Checkout](https://docs.stripe.com/api/checkout/sessions/create) 使用托管收银台，开通 `checkout.session.completed` 和 `checkout.session.async_payment_succeeded` 两类完整事件。通过[回调验签](https://docs.stripe.com/webhooks/signature)后向商户账户重新查询会话，检查已付款、金额、币种及 PaymentIntent。暂不支持 Connect 或自定义收银台域名 |
| `alipay` | `merchant` 为卖家 PID，`app` 为 APPID，另填 `private_pem` 和 `public_pem`。使用公钥模式，支持 `live: false` | [电脑网站支付](https://developer.alibaba.com/docs/doc.htm?articleId=105901&docType=1&treeId=237)，RSA2 签名跳转与异步通知，核对应用、卖家、商户订单号、渠道交易号、金额与终态 |
| `wechat` | `merchant` 为直连商户号，`app` 为关联 AppID，`merchant_serial` 为商户证书序列号，另填 `platform_key_id`、`private_pem`、`public_pem` 与 32 字节 API v3 密钥 `secret`。仅 `live: true` | [微信 Native](https://pay.wechatpay.cn/doc/v3/merchant/4012791877) 由控制器本地生成二维码，核对[微信支付公钥签名](https://pay.wechatpay.cn/doc/v3/merchant/4013053249)，解密成功交易通知并核对订单 |
| `paypal` | `merchant` 为收款商户 ID，`app` 为 Client ID，`secret` 为 Client Secret，`webhook` 为 Webhook ID。支持 `live: false` | [Orders v2](https://developer.paypal.com/api/orders/v2/) 收银台授权后回到充值页，用户明确点击确认扣款才申请捕获。订阅 `PAYMENT.CAPTURE.COMPLETED`，使用 [PayPal 回调核验](https://developer.paypal.com/api/rest/webhooks/rest/)并重查实际订单。仅适用于[支持 CNY 的境内账户](https://developer.paypal.com/api/codes/currency) |
| `epay` | `merchant` 为 PID，`endpoint` 为信任的 HTTPS 网关源站，`method` 选 `alipay` 或 `wxpay`，另填 `private_pem` 和 `public_pem`。仅 `live: true` | 仅支持与[易支付 v2 跳转规范](https://pay.lanfucai.com/doc/pay_submit.html)及[结果通知](https://pay.lanfucai.com/doc/pay_notify.html)兼容的 RSA SHA-256 通道。需向商户平台确认 CNY 结算、签名算法和字段。未提供旧版 MD5 接口 |
| `usdt_网络名` | `merchant` 为 GMPay 商户 PID，`endpoint` 为商户 HTTPS 网关源站，`secret` 为商户 API 签名密钥，`callback_version: 2` 且 `live: true` | 只接入下文的 Epusdt GMPay 托管收银台。逐网络启用，使用 HMAC-SHA256 签名，按订单的人民币金额入账 |

所有通道的异步通知地址拼接规则为 `origin` 加 `/api/v2/pay/hook/通道键名`，例如 `https://panel.example.org:9810/api/v2/pay/hook/stripe`。易支付兼容 GET 异步通知，其他渠道使用 POST。微信、易支付 v2 和 Stripe 需保持服务器时间同步。支付宝、微信、易支付由下单请求提供通知地址，Stripe 和 PayPal 请在商户后台添加端点。

## USDT 托管收银台

[ForwardX v2.3.312 支付指南](https://github.com/poouo/Forwardx/blob/v2.3.312/docs/guide/payments.md)列出 GM Pay / Epusdt。HopAxis 采用 [Epusdt 商户 API](https://github.com/GMWalletApp/epusdt/blob/master/wiki/API.md#callbacks) 的 **GMPay 签名回调 v2**，签名格式参照[官方 Python SDK 示例](https://github.com/GMWalletApp/epusdt/blob/master/sdk/python/gmpay_create_order.py)。网关软件版本号与回调版本号不同。仅支持 HMAC-SHA256 的网关也可能缺少签名字段 `network`。部署前请确认[网关构建](https://github.com/GMWalletApp/epusdt/blob/master/src/model/request/order_request.go)支持 `callback_version=2`，且实际回调包含已签名的网络。旧版回调、MD5、EPay 兼容入口均不能用于此通道。

1. 仅在所在地、业务及商户协议允许时启用。先在可信网关核对 PID、CNY 报价、网络上的 USDT 资产、收款地址和[严格到账核验](https://epusdt.com/zh/guide/intro)。网关负责链上确认和复核。HopAxis 不接收钱包密钥，不发起链上交易，也不独立扫描区块。
2. 将以下示例项加入商户文件的 `channels` 对象。示例使用不可解析的域名和空密钥，不能直接启用。`endpoint` 必须为收银台同源的 HTTPS 源站，不带末尾斜杠、路径或参数。`secret` 使用网关分配的专用密钥，至少 16 字节。切勿填写钱包私钥或助记词。

```json
{
  "usdt_tron": {
    "merchant": "1000",
    "endpoint": "https://cashier.invalid",
    "secret": "",
    "callback_version": 2,
    "live": true
  }
}
```

3. 每个网络单独配置一个键，可选 `usdt_tron`、`usdt_ethereum`、`usdt_binance`（BNB Smart Chain）、`usdt_polygon`、`usdt_solana`、`usdt_aptos`、`usdt_plasma`。重启后在管理页按网络逐项启用。示例回调路径为 `/api/v2/pay/hook/usdt_tron`。通道没有内置沙盒。配置中的 `callback_version` 是商户显式确认，面板无法自动识别忽略此参数的旧网关，请勿在不确定兼容性时开放收款。
4. 用户选择网络后，服务端按整数分提交 CNY 订单，金额需大于 0.01 元。下单接口和收银台初始化接口返回的订单、币种、报价、地址、有效期必须一致，收银台网络必须与选择相同。默认使用托管跳转，用户仅在自己的订单中看到精确 USDT 数量、入口截止时间及网关链接。链接到期或停用后刷新即隐藏，已复制的链接以网关状态为准。
5. **不要在收银台换链、换币或更改报价。** 若网络、代币或数量不符，请停止操作。已付款但尚未入账时请保留订单号，由管理员在原网关核对，避免重复支付。网关确认中或待复核时不会入账。

仅接受网关 POST 的签名 JSON 成功通知。控制器核对 PID、网络、USDT、商户订单号、网关交易号、人民币分值、精确代币数量和收款地址，并要求 `status=2` 与有效格式的链上交易哈希。交易哈希在该网络通道内去重。报价核验摘要保存在已有订单的 `reference` 字段。回调未携带法币币种，建单和收银台两处必须确认 CNY。签名不匹配或缺少网络时拒绝入账，不能用页面回跳、截图、手输哈希或公开查单结果补单。数据库临时故障会返回 503，允许网关重送。更换密钥前应处理完旧订单，面板只加载当前密钥。

## 站内展示 USDT 报价

站内收银默认关闭。管理员在「配置支付渠道」勾选已核验商户的网络和对应的「站内收银」，保存后对新订单生效。旧配置及已有托管订单仍走原有链接。切换商户身份须重新启用。停用网络或取消站内收银后，刷新订单会隐藏对应站内报价，已复制的内容无法撤回。

- 仅开放 `usdt_tron`、`usdt_ethereum`、`usdt_binance`、`usdt_polygon`、`usdt_plasma`。TRON 地址核对前缀及 Base58Check，EVM 地址要求 `0x` 加 40 位十六进制字符，均排除零地址。格式检查无法证明地址归属，务必先核对网关。Solana 和 Aptos 仍使用托管跳转。
- 配置和下单请求均须指定整数 `callback_version=2`。建单及收银台响应的 `data` 如回传该字段，必须为数字 2。部分网关不回显版本，不能通过响应推断其支持 v2。无论是否回显，结算仍要求原有严格签名字段及网络校验。
- 两次同源 HTTPS 查询均须确认报价。地址、网络、币种、金额、交易号或有效期核对失败则拒绝建单。精确数量按十进制字符串保存，最多 6 位小数，Binance 最多 18 位，超出有效精度直接拒绝。站内模式不要求商户提供跳转链接，如提供则仍须校验同源路径。
- 仅订单所属用户可在 `/pay` 看到待确认订单的 `address`、`usdt`、网络和截止时间。分别点击「复制地址」「复制数量」，粘贴后逐位核对。浏览器禁用剪贴板时手动复制。页面不会给出外跳链接或手动到账按钮。报价最多显示 30 分钟，到期自动移除。支付后刷新订单查询，勿重复付款。

## 全局支付告警

在「配置支付渠道」中分别启用「收款告警」和「失败告警」，两个开关默认关闭。请先配置通知接收渠道。告警由通知模块钩子异步处理，未接入钩子时不会发送。仅正式渠道产生告警，告警不是对账凭证。

- 收款告警只在入账事务首次成功提交后触发，每分钟最多 10 条。重复通知、回滚和测试模式均不会产生收款告警。
- 失败告警覆盖建单失败、扣款确认异常、回调核验或处理失败。核验失败可能源于无效请求，不能据此判定用户付款失败。每渠道每类异常 5 分钟内仅提醒一次，全局每分钟最多 5 条。
- 消息仅含渠道、事件类别及可用的本地订单尾号，不含账户、金额、收款地址、流水、凭据或原始报文。限频在当前进程内生效，最多同时处理 4 条，超限跳过，支付模块不补发。告警不会改变结算结果。
- 管理接口 `POST /api/v2/payments/settings` 在原有字段之外支持 `inline`（已启用渠道键名数组）、`alert_paid` 和 `alert_failed`（布尔值）。老客户端省略字段时保留同一商户仍启用的站内设置及原告警开关。显式传 `inline: []` 关闭全部站内展示。管理端 `GET /api/v2/payments` 返回全局开关及各渠道的 `can_inline`、`inline`，缺省即关闭。

## 账户确认与换号

用户中心和充值页共用用户会话。多个标签页可能同时打开，充值页只接受打开表单时的账户。退出、改密或换号后，请从当前用户中心重新打开充值页。若切换账户前已经付款，请在原账户核对订单，避免重复支付。

1. 使用用户会话请求 `GET /api/v2/pay`。响应顶层的 `account` 是当前账户 ID。将其与表单一起保留，切勿在提交时用新会话的数据替换它。
2. `POST /api/v2/pay` 提交 JSON，必须原样带回 `account`。以下为请求格式示例。

```json
{
  "account": "ACCOUNT_ID_FROM_GET_PAY",
  "provider": "paypal",
  "cents": 505,
  "request_id": "pay_example_0001"
}
```

3. 缺少或留空 `account` 返回 400。账户与会话不符或会话失效返回 401，不建单、不联系支付渠道。账户字段仅用于核对用户意图。服务端在创建订单的事务内重新验证会话，并按会话确定订单归属。旧版调用方须同步更新。
4. PayPal 授权后，只有订单所有者明确确认时才能向 `POST /api/v2/pay/orders/{id}/confirm` 提交 `{}`。其他用户、非 PayPal 订单或不存在的订单均返回 404。已经完成的同一笔订单重复确认不会再次申请扣款。

充值页收到用户中心的会话变更通知、重新获得焦点或从浏览器缓存恢复时，会重新核对账户。页面隐藏时移除订单和收银台入口，核对通过后才恢复显示。收到 401、发现账户已变更或确认的订单不可见时，清除表单、付款链接、二维码和订单记录。旧请求随后返回也不能恢复旧账户的内容。已在其他页面打开的第三方收银台仍以网关状态为准。

## 数据和异常处理

- 单笔金额以整数分存储。服务端只接受已登录用户，用户 ID 取自当前会话。前端请求以 `request_id` 去重。相同用户每分钟最多创建六笔订单。
- 已验证的通知需匹配本地商户身份、渠道、订单和金额。渠道交易号有唯一约束。订单结算和账本入账在同一事务内提交。并发重送只增加一次余额，数据库失败会回滚并返回失败，允许渠道重试。
- 回到页面、查看订单或刷新状态均不会增加余额。关闭渠道后停止新单，已有可信回调继续处理。订单链接最多展示 30 分钟，隐藏链接不表示渠道已撤销订单。创建失败或回调延迟时，先查商户后台和面板订单，避免重复付款。用户与管理员页面分别展示最近 100 笔订单。若商户要求退款或出现争议，请人工对账处理。
- 使用 `HOPAXIS_PROFILE=full go test -p 2 -race ./internal/payments ./internal/control -run 'Test(GMPay|Payments|Money|Stripe|RedirectProviders|WeChat|PayPal)'` 验证。测试使用临时密钥、本地 HTTPS 控制器及模拟网关。USDT 用例校验官方签名样例、报价和网络绑定、错单拒收、并发回调及实际账本变动，不会请求真实支付网关或发送资金。真实商户资质、部署版本和公网通知可达性需要部署方单独验收。
- 使用 `python3 scripts/test_payments.py --browser both` 做离线页面回归，需本机已有 Playwright、Chromium 或 Chrome 及 WebKit。脚本在内存中模拟页面请求，覆盖会话过期、跨标签换号、旧请求延迟返回和页面缓存恢复。

