# 工单与跟进

在「应用中心」启用「用户与套餐」和「工单支持」，再到「用户与套餐 → 设置」勾选「开放工单」。新控制器默认使用轻量模式。用户在 `/portal` 的「工单」中提交主题、内容、分类和优先级，可关联本账户已有的订阅。

## 检索与处理

- 按主题或工单编号输入关键词并点「搜索」，也可按回车。管理员还可输入账户邮箱。可叠加状态、未读、分类、优先级和管理员专用的负责人筛选。服务器先筛选再分页，每页默认显示 20 张，可切换为 5 张或 10 张，按更新时间和编号倒序排列。打开工单后本方标记为已读。
- 管理员可修改分类、优先级，指派给 admin 或在用管理账号。指派只用于记录负责人，不授予额外权限。管理接口沿用超级管理员授权。
- 公开回复沿用原有会话记录，每张工单最多 100 条，每条最多 4000 字。内部备注仅管理员可见，最多 32 条，每条最多 1000 字，不触发用户回复提醒。
- 在「管理快捷回复」中添加或编辑共享模板，清空一条后保存即删除。最多保存 20 条互不重复的回复，每条最多 500 字。点击模板只填入草稿，核对并发送后用户才能看到。
- 双方均可关闭工单。管理员可在当前页勾选 1–20 张未关闭工单，点「批量关闭」并确认。任一工单的版本失效、已关闭、重复或不存在，整批都不会关闭。
- 关闭后暂停回复，工单本人可提交一次 1–5 分评价并选填最多 500 字的说明。双方均可重开未满 100 条公开消息的工单，状态恢复为「待回复」。既有评价和消息保留，重开不会增加评价次数。已满的工单请新建跟进。

## 附件

附件默认关闭。管理员在工单列表点「开启附件」并确认，双方即可在新工单或公开回复中多选文件。上传前请去除口令、令牌和支付凭据。任一附件不合规，整次提交回滚，可移除附件后发送纯文字。

| 范围 | 限额 |
| --- | --- |
| 单个文件 | 非空，最多 2 MiB |
| 一次提交 | 最多 3 个，合计最多 4 MiB |
| 一张工单 | 最多 6 个，累计最多 8 MiB |
| 工单所属账户 | 累计最多 16 MiB，含管理员回复所附文件 |
| 控制器 | 全部账户合计最多 32 MiB |

按原始字节计量。旧版文本附件与容量记录继续有效。关闭或重开工单均不释放容量。关闭附件功能会暂停上传和下载，重新开启后可以继续下载原文件。

文件名含扩展名最多 96 字节，主体仅限文字、数字、空格、短横线、下划线，首尾不允许空白。禁止路径、双扩展名和保留设备名。扩展名不区分大小写。

| 类型 | 校验与兼容范围 |
| --- | --- |
| `.txt`、`.log` | UTF-8 纯文本，仅允许换行、回车、制表符这三种控制字符，拒绝可识别的网页和二进制内容 |
| `.png`、`.jpg`、`.jpeg` | 按扩展名解码，单边最多 8192 像素，总计最多 4,194,304 像素。拒绝尾随数据，JPEG 扫描标记最多 32 个 |
| `.pdf` | 仅支持传统交叉引用表的普通 PDF。校验文件头、目录、索引位置、尾部和根引用，拒绝加密、对象流及可识别的脚本、自动动作和嵌入文件等标记。部分合法 PDF 也会被拒绝，可尝试导出为普通 PDF |

文件单独保存在控制器数据库，随数据库备份。下载时逐次核验会话、所属工单、附件编号和开关。浏览器只提供二进制下载，不渲染、执行或在线预览。没有公开下载地址。格式检查不能替代恶意文件扫描，请勿打开来源不可信的文件。旧版公开回复接口不会返回附件内容、内部备注、负责人或共享模板。

## 接口

门户使用 `/api/v2/portal/tickets`，管理员使用 `/api/v2/commerce/tickets`，均沿用同源 HTTPS 会话。门户 GET 查询及 POST JSON 均须携带当前账户的 `account`。POST 仅接受 `application/json`，整个请求最多 6 MiB。控制器限制大请求的并发数，繁忙时返回 429。

| 方法或 POST 的 action | 输入与返回 |
| --- | --- |
| GET | 可传 `q`（最多 100 字）、`state`、`category`、`priority`、`page`（从 1 开始）、`limit`（1–50，默认 20）。管理员可传 `assignee`，用 `-` 查未指派 |
| GET 返回 | `items`（每项含 `id`、`version`）、`page`、`limit`、`has_more`、`attachments`。管理员另有 `staff`、`snippets` 和 `snippets_version` |
| create | `subject`、`text`、`category`、`priority`，可选当前账户订阅 `plan` 和附件数组 `files` |
| open | `id`，标记已读，返回 `messages`、`state`、`version`、`rating`、`comment` 和可见的附件信息，仅管理员收到 `notes`、`assignee` |
| reply、close、reopen | `id` 与 `version`，回复另传 `text`，可选 `files` |
| bulk_close | 仅管理员，`tickets` 为包含 `id`、`version` 的对象数组，成功返回 `closed` 数量 |
| snippets | 仅管理员，将列表的 `snippets_version` 作为 `version`，用字符串数组 `snippets` 替换模板，空数组表示清空 |
| assign、note | 仅管理员，传 `id` 与 `version`。指派传 `assignee`、`category`、`priority`，备注传 `text` |
| rate | 工单本人传 `id`、`version`、整数 `rating`，可选 `comment` |
| attachments | 仅管理员，传布尔值 `enabled` |
| download | `id`、`file_id`，返回文件名 `name` 与 Base64 编码的 `data` |

分类可选 `general`、`service`、`billing`、`account`，优先级可选 `low`、`normal`、`high`，状态筛选可选 `open`、`answered`、`closed`、`unread`。每个附件使用 `name` 和 Base64 编码的 `data`。兼容旧单文件字段 `file`，不要与 `files` 混用。版本冲突返回 409，请刷新并重新核对。

## 本机验证

以下命令使用独立二进制和临时数据。浏览器脚本只访问本机回环 HTTPS，需要 Playwright、Chromium 和 WebKit。

```sh
HOPAXIS_PROFILE=full go test -p 2 ./internal/control -run '^TestTicket' -count=1
mkdir -p bin/wave-tests/11
go build -p 2 -o bin/wave-tests/11/hopaxis ./cmd/hopaxis
HOPAXIS_PROFILE=full python3 -B internal/commerce/testdata/tickets.py bin/wave-tests/11/hopaxis
```
