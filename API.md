# Kinpage Hosting 接口文档

接口版本为 `/api/v1`。Kinpin 追踪已登记的 ENS 或 IPNS 名称，递归固定整站并核验快照。Kinpage 等客户端可以查询托管进度、保存公共网关设置，以及分享长期托管或指定版本的网址。

## API 地址和认证

管理接口使用部署时设置的 `KINPAGE_HOSTING_BASE_URL`，本机默认是 `http://localhost:8790`。下文以这个地址为例，远程对接请使用部署者提供的 HTTPS 地址。

ethna.me 的生产实例使用 `https://pin.ethna.me`。站点的托管和快照地址以接口返回的 `url` 为准。

生产实例用 Cloudflare Configuration Rule 为 `pin.ethna.me` 的 `/healthz`、`/api/v1/sites` 和 `/api/v1/sites/` 下的请求关闭 Browser Integrity Check，方便程序访问。API 在 Kinpin 服务端验证令牌。[Cloudflare 按路径配置 Browser Integrity Check](https://developers.cloudflare.com/waf/tools/browser-integrity-check/#disable-selectively)

发布客户端使用 `Authorization: Bearer <token>` 访问管理接口。钱包挑战和验签接口用于取得客户会话令牌。Kinpin 网页支持 Google 和 GitHub 登录，使用浏览器会话。公开评论读写接口接受匿名请求。JSON 请求使用 `Content-Type: application/json`，响应使用 UTF-8。

- 服务端的 `KINPAGE_HOSTING_TOKEN` 是管理员令牌，允许登记站点、管理全部站点、签发开通码和发放客户令牌。
- 客户令牌只允许读取、同步和配置获授权的一个站点。浏览器设置页和 Kinpage 都可以使用该令牌。
- 钱包会话可以管理该账号关联的站点。登记新站点使用账号自助额度或有效开通码。

## 文章评论

公开评论与管理端共用 Kinpin 的服务地址。评论归属由已登记的站点标识、固定来源和文章 ID 确定。管理端沿用站点的现有授权范围。

| 方法与路径 | 用途 |
| --- | --- |
| `GET /comments.js` | 加载文章评论组件，提供 `data-slug` 和 `data-site` |
| `GET /api/v1/comments/{slug}/{source}/{article}` | 获取已公开评论，最新提交在前 |
| `POST /api/v1/comments/{slug}/{source}/{article}` | 接收匿名留言并返回 HTTP 202 |
| `OPTIONS /api/v1/comments/{slug}/{source}/{article}` | 浏览器跨域预检 |
| `PUT /api/v1/sites/{slug}/comments/settings` | 通过 JSON 字段 `enabled` 开启或关闭评论 |
| `GET /api/v1/sites/{slug}/comments` | 通过 `status` 筛选待审、公开或隐藏的留言 |
| `PUT /api/v1/sites/{slug}/comments/{id}` | 通过 JSON 字段 `status` 批准公开或隐藏留言 |

投稿使用 JSON，提供 UUID 格式的 `id`、可选 `name` 和正文 `body`。昵称最多 40 个字符，正文最多 800 个字符。同一个投稿 ID 可用相同的内容安全重试。管理端的查询状态为 `pending`、`approved` 或 `hidden`，审核操作接收 `approved` 或 `hidden`。列表每页最多返回 50 条，响应包括 `comments` 数组和可选的 `before` 游标。每个站点每分钟可接收 20 条新留言，待审核队列上限为 250 条。

审核请求可带 `expectedStatus`。当当前状态与预期不符且还未达到目标状态时，返回 HTTP 409，附带错误码 `comment_status_changed` 和当前 `status`。

站点响应的 `telegramReviewAvailable` 表示可打开 Telegram 设置。下列接口使用现有站点授权。设置接口返回 `canConfigureBot`、可选的 `botUsername`、`sharedBot`、`channel` 和 `pairing`，以及 `failedDeliveries`。Bot 令牌是写入字段。

| 方法与路径 | 用途 |
| --- | --- |
| `GET /api/v1/sites/{slug}/comments/telegram` | 查看 Bot、频道、审核人、配对和失败通知 |
| `PUT /api/v1/sites/{slug}/comments/telegram/bot` | 用 JSON 中的 `token` 保存本站 Bot 并注册独立 Webhook |
| `DELETE /api/v1/sites/{slug}/comments/telegram/bot` | 移除本站 Bot 和频道绑定 |
| `POST /api/v1/sites/{slug}/comments/telegram/pair` | 生成限时绑定命令，返回在 `pairing.command`。绑定公开频道时传 `{"publicChannel":"@频道用户名"}` |
| `PUT /api/v1/sites/{slug}/comments/telegram/reviewers` | 保存 `reviewerIds`，每个值为十进制字符串 |
| `POST /api/v1/sites/{slug}/comments/telegram/retry` | 重新排队处理失败的频道发送或更新 |
| `DELETE /api/v1/sites/{slug}/comments/telegram` | 清除绑定及待投递任务，使频道里的旧按钮失效 |

Telegram 向 `POST /api/v1/integrations/telegram/webhook/{slug}/{botId}` 投递本站的 `channel_post` 和 `callback_query`。入口验证该 Bot 的 `X-Telegram-Bot-Api-Secret-Token`。实例级共享 Bot 使用原有的 `POST /api/v1/integrations/telegram/webhook`。 [Telegram Bot API](https://core.telegram.org/bots/api#setwebhook)

## 接口一览

| 方法和路径 | 成功响应 | 功能 |
| --- | --- | --- |
| `GET /healthz` | `200`，`{"status":"ok"}` | 确认 HTTP 服务可达，无需令牌 |
| `POST /api/v1/sites` | `201` 或 `200`，站点对象 | 管理员、获准自助的账号或持有效开通码的已登录账号登记站点 |
| `POST /api/v1/sites/activation-codes` | `201`，开通码和有效期 | 管理员签发一个开通码 |
| `POST /api/v1/sites/wallet/challenge` | `200`，消息和验签凭据 | 获取一次性钱包登录挑战 |
| `POST /api/v1/sites/wallet/verify` | `200`，地址和会话令牌 | 提交钱包签名 |
| `GET /api/v1/sites` | `200`，站点对象数组 | 列出当前登录可查看的站点，按 `slug` 排序 |
| `GET /api/v1/sites/{slug}` | `200`，站点对象 | 查看状态、当前快照和历史快照 |
| `POST /api/v1/sites/{slug}/sync` | `202`，站点对象 | 把一次版本检查加入队列 |
| `PUT /api/v1/sites/{slug}/settings` | `200`，站点对象 | 更改显示名称、发布来源或公共网关设置 |
| `DELETE /api/v1/sites/{slug}` | `204` | 管理员或已关联的账号删除站点登记 |
| `PUT /api/v1/sites/{slug}/access` | `204` | 管理员或已关联的账号为站点设置或撤销客户令牌 |
| `PUT /api/v1/sites/{slug}/wallet` | `200`，站点对象 | 兼容旧客户端，把此站点授权给经钱包验证的账号 |
| `GET /api/v1/admin/brand` | `200`，品牌设置 | 用管理员令牌读取当前名称、主色、标志和图标地址 |
| `PUT /api/v1/admin/brand` | `200`，品牌设置 | 用管理员令牌保存品牌 |

所有管理请求发往 API 地址的主机名。托管与快照网址使用独立的子域名，可直接用浏览器打开，无需附带令牌。

## 登记站点

```http
POST /api/v1/sites HTTP/1.1
Host: localhost:8790
Authorization: Bearer <token>
Content-Type: application/json

{"slug":"example","source":"example.eth"}
```

| 字段 | 类型 | 规则 |
| --- | --- | --- |
| `slug` | 必填字符串 | 1–40 个小写英文字母、数字或连字符。首尾必须是字母或数字，禁止连续两个连字符。它是站点在该服务中的标识，也用于托管网址。 |
| `source` | 必填字符串 | 接受 `example.eth` 这类由 ASCII 标签组成的 ENS 名称、原生 IPNS 公钥名称、`/ipns/<名称>` 或 `ipns://<名称>`。IPNS 公钥名称也支持兼容的旧式 Peer ID。 |

管理员登记请求体为单个 JSON 对象，最多 4 KiB，字段为 `slug` 和 `source`。服务端会把 ENS 名称转成小写，并把原生 IPNS 名称统一成规范编码。

新站点使用系统保留标识时返回 `400 Bad Request` 和错误码 `slug_reserved`。保留标识包括 `access`、`activate`、`activation-codes`、`admin`、`api`、`assets`、`auth`、`brand`、`claim`、`comments`、`console`、`dns`、`healthz`、`ipfs`、`ipns`、`pin`、`settings`、`sites`、`telegram`、`wallet`。使用开通码登记时可换一个标识后继续使用原码。

- 首次登记返回 `201 Created`，带有 `Location: /api/v1/sites/example`，同时排队检查首个快照。
- 同一 `slug` 和同一规范化 `source` 重复提交返回 `200 OK`，包含现有记录。遇到网络超时，可以用相同参数重试。
- 同一 `slug` 已绑定另一个来源时返回 `409 Conflict`。请选择其他 `slug`，或使用原先登记的来源。

典型缩略响应如下。首个快照通过核验前，`current` 字段省略。

```json
{
  "slug": "example",
  "source": "example.eth",
  "status": "syncing",
  "url": "http://example.localhost:8790/",
  "snapshots": []
}
```

### 客户自助登记

管理员可以在 `/admin` 签发开通码，也可以用管理员令牌调用 `POST /api/v1/sites/activation-codes`。请求体留空。成功响应包含 `code` 和 `expiresAt`。每个码可以登记一个站点，签发后 7 天内有效。服务端更换管理员令牌后，需要重新签发尚未使用的开通码。

客户在开通页用钱包或社交账号登录，填入开通码并登记。开通页会使用浏览器生成的安全随机数创建站点令牌。其他客户端也可自行生成令牌并提交。[打开开通页](https://pin.ethna.me/activate)

```http
POST /api/v1/sites HTTP/1.1
Host: pin.ethna.me
Authorization: Bearer <钱包会话令牌>
Content-Type: application/json

{"slug":"my-site","source":"example.eth","activationCode":"ka_<开通码>","token":"kp_<base64url>"}
```

`token` 用 32 个密码学随机字节生成，编码为无填充的 base64url，并加前缀 `kp_`。保存客户提交的令牌，之后使用 `Authorization: Bearer <token>`。API 返回站点对象，令牌摘要和开通记录留在服务端。

首次成功登记会关联当前账号、返回 `201` 并消耗该码。在有效期内使用关联账号、相同的 `slug`、规范化来源和站点令牌重试会返回 `200`。已使用的码提交其他资料时返回 `409`，错误 `code` 为 `activation_used`。标识冲突返回 `slug_taken`，客户可以换一个标识重试。开通码无效或过期返回 `400` 和 `invalid_activation`。

### 钱包登录与关联

1. 调用 `POST /api/v1/sites/wallet/challenge`，提交 `address` 和十进制字符串 `chainId`。响应包含 Sign-In with Ethereum `message` 和 `ticket`。
2. 通过钱包对原样消息执行 `personal_sign`，调用 `POST /api/v1/sites/wallet/verify` 提交 `ticket` 和 `signature`。链下挑战在 5 分钟内有效，且每个挑战仅可验签一次。成功响应中的 `token` 是有效期 8 小时的钱包会话。
3. 用 `Authorization: Bearer <钱包会话令牌>` 查看该账号管理的站点，或自助登记。兼容接口 `PUT /api/v1/sites/{slug}/wallet` 接受 `{"walletSession":"<钱包会话令牌>"}`，由该站点的令牌或管理员会话授权。

当前验签支持普通 Ethereum 账户的签名恢复。[Sign-In with Ethereum 标准](https://eips.ethereum.org/EIPS/eip-4361)

### 社交账号登录与关联

| 方法和路径 | 功能 |
| --- | --- |
| `GET /api/v1/auth/session` | 返回启用的平台。社交账号已登录时附带 `session.provider` 和 `session.ref` |
| `GET /auth/social/{provider}/start` | 发起浏览器授权，使用 `next` 返回工作台或开通页 |
| `GET /auth/social/{provider}/callback` | 完成平台回调并写入 HttpOnly 会话 Cookie |
| `POST /api/v1/auth/logout` | 退出并撤销当前社交会话，成功返回 `204` |
| `POST /api/v1/sites/claim` | 登录后提交 `{"token":"<站点令牌>"}`，将该站点授权给当前账号 |
| `DELETE /api/v1/sites/{slug}/social/{provider}` | 兼容旧客户端，用于撤销一个独立社交账号在此站点的授权。账号有多种登录方式时返回 `409 account_identity_linked` |

浏览器会话有效期为 8 小时。使用会话的写请求须来自 Kinpin 的相同 Origin，并通过 `X-Kinpin-Session` 提供当前会话的 `ref`。

### 账号设置

钱包和社交平台绑定到 Kinpin 账号。站点按账号授权。登录方式通过账号接口读取，使用社交会话时须同时提供 `X-Kinpin-Session`。

| 方法和路径 | 功能 |
| --- | --- |
| `GET /api/v1/account` | 返回可选的钱包地址 `wallet`、`socialProviders` 和当前登录方式 `currentProvider` |
| `POST /api/v1/account/wallet/challenge` | 提交 `address`、十进制 `chainId` 及可选的 `merge`，取得当前账号专用的关联签名挑战 |
| `POST /api/v1/account/wallet` | 提交 `ticket` 和 `signature`，验证后关联钱包并返回账号对象 |
| `POST /api/v1/account/social/{provider}` | 提交 `{"merge":false}`，取得授权 `url`，并写入本次关联的浏览器 Cookie。完成 OAuth 后返回账号设置 |
| `DELETE /api/v1/account/identities/{provider}` | 解除 `wallet`、`github` 或 `google` 登录方式，成功返回 `204` |

当另一种登录方式已有 Kinpin 账号时，须在发起签名或授权前确认合并，并传入 `merge: true`。验证成功后，双方原有的站点权限合并。每个账号可关联一个钱包和每个平台的一个身份。已有账号或同类身份发生冲突时，返回 `account_merge_required` 或 `account_provider_conflict`。解除关联后，站点授权留在原账号。删除最后一种方式时返回 `409 last_login_method`。

## 自助登记与存储额度

### 站主

`GET /api/v1/account` 同时返回 `accountId` 和 `activation`。账号编号可交给管理员加入试点名单。浏览器沿用现有登录和请求头。

```json
{
  "accountId": "EXAMPLEACCOUNTID",
  "activation": {
    "eligible": true,
    "canRegister": true,
    "siteLimit": 1,
    "usedSites": 0,
    "remainingSites": 1,
    "storage": {
      "limitBytes": 1073741824,
      "usedBytes": 0,
      "reservedBytes": 0,
      "remainingBytes": 1073741824,
      "accountingPending": false
    }
  }
}
```

`canRegister` 为 false 时，`reason` 可为 `self_service_disabled`、`activation_not_eligible` 或 `site_quota_exceeded`。首次获准后使用现有 `POST /api/v1/sites`，请求体包含 `slug`、`source` 和由表单生成的 `token`。自助请求省略 `activationCode`。首次登记成功返回 `201`，重复提交同一账号、规范化来源、标识及令牌返回 `200`。重试应复用原令牌。登记后进入站点详情，站点令牌仍从 `GET /api/v1/sites/{slug}/access` 获取。

`limitBytes: null` 表示账号尚未配置存储上限。历史快照待计量时，`accountingPending` 为 true，`usedBytes` 为已经完成计量的用量，`remainingBytes` 为 null。账号用量在各站点和保留快照之间按块去重，包含删站后仍保留的内容。

`GET /api/v1/sites/{slug}/storage` 返回该站点的 `usedBytes`、`accountingPending` 和 `snapshots`。每个快照包含 `id`、`cid` 和 `bytes`。待计量的快照返回 `bytes: null`。站点用量以该站点历史快照所使用的唯一块计算。跨站点共享的块在账号总量中只记一次。

同步由原有后台任务执行。同步结果可通过 `GET /api/v1/sites/{slug}` 读取。 `lastErrorCode` 的容量相关取值如下。

| 错误码 | 界面提示 |
| --- | --- |
| `storage_quota_exceeded` | 账号存储容量不足 |
| `storage_transfer_limit` | 此版本超过单次拉取限制 |
| `storage_node_capacity` | 托管节点剩余容量不足 |
| `storage_quota_unavailable` | 限额同步暂不可用，请联系管理员 |
| `storage_accounting_pending` | 既有快照正在等待完整的用量核算 |

容量不足时，已核验版本继续访问。同步请求仍返回 `202` 表示已排队，随后读取站点详情查看结果。删站点立即返还站点名额，保留的固定内容仍计入存储。

### 超级管理员

| 接口 | 请求与响应 |
| --- | --- |
| `GET /api/v1/admin/activation` | 返回 `selfServiceEnabled`、`legacyCodeIssuanceEnabled`、`defaultSiteLimit`、`defaultStorageLimitBytes` 和只读的 `storageEnforcementConfigured` |
| `PUT /api/v1/admin/activation` | 提交上述四个可写字段并返回更新后的设置。默认自助开启、旧码签发开启、1 个站点、存储上限暂为空。自助资格按试点名单判断，后台保存的开关优先 |
| `GET /api/v1/admin/activation/accounts/{accountId}` | 返回 `accountId`、`overrides` 和计算后的 `activation` |
| `PUT /api/v1/admin/activation/accounts/{accountId}` | 提交 `eligible`、`siteLimit`、`storageLimitBytes`。两个限额字段为 null 时继承全站默认值 |
| `PUT /api/v1/admin/activation/sites/{slug}` | 提交 `{"accountId":"..."}`，为待归属站点指定计费账号。已有归属冲突时返回 `409 quota_owner_conflict` |

站点额度和容量均可设为 0。容量输入单位为字节。表单应把读取时得到的 `storageEnforcementConfigured` 用于提示配置状态。关闭 `legacyCodeIssuanceEnabled` 后，签发接口返回 `410 activation_code_issuance_disabled`。已签发的有效开通码继续按原规则兑换。

账号存储限制使用单独的私有 Kubo 暂存节点。服务配置提供 `KINPIN_STORAGE_STAGE_RPC`、`KINPIN_STORAGE_MAX_REPO_BYTES`、可选的 `KINPIN_STORAGE_MAX_TRANSFER_BYTES`（默认 64 MiB）及 `KINPIN_STORAGE_SCRATCH_DIR`。暂存节点需能读取发布源，并使用自身受限的存储卷。配置完成后，所有站点的同步都会检查主节点的实际仓库大小和预计导入空间。设置账号上限的站点同时检查账号容量。配置缺失时，受容量管理的账号会收到 `storage_quota_unavailable`。[Kubo RPC](https://docs.ipfs.tech/reference/kubo/rpc/#api-v0-dag-import)

当前管理页面可围绕试点名单、额度、用量和同步结果接入。额度模板与快照清理在方案的后续功能中。

## 检查更新与读取状态

调用 `POST /api/v1/sites/example/sync` 时，请求体留空。返回 `202 Accepted` 表示已将站点加入检查队列。用 `GET /api/v1/sites/example` 读取检查结果。

服务也会定期检查各站点，默认间隔约一分钟，可用 `KINPAGE_HOSTING_CHECK_INTERVAL` 调整。单次检查默认最长三分钟，由 `KINPAGE_HOSTING_SYNC_TIMEOUT` 配置，排队时间另计。

以下是 `GET /api/v1/sites/example` 的示例响应。

```json
{
  "slug": "example",
  "source": "example.eth",
  "status": "ready",
  "url": "http://example.localhost:8790/",
  "lastChecked": "2026-12-02T02:00:01Z",
  "observed": "/ipfs/QmRzyJsLxEaNfnQxH1iSFmE67L4JjW3HnABTeJ8KYC4WPE",
  "current": {
    "id": "b5bf05abb5238140",
    "cid": "QmRzyJsLxEaNfnQxH1iSFmE67L4JjW3HnABTeJ8KYC4WPE",
    "path": "/ipfs/QmRzyJsLxEaNfnQxH1iSFmE67L4JjW3HnABTeJ8KYC4WPE",
    "verifiedAt": "2026-12-02T02:00:01Z",
    "url": "http://example--b5bf05abb5238140.localhost:8790/"
  },
  "snapshots": [
    {
      "id": "b5bf05abb5238140",
      "cid": "QmRzyJsLxEaNfnQxH1iSFmE67L4JjW3HnABTeJ8KYC4WPE",
      "path": "/ipfs/QmRzyJsLxEaNfnQxH1iSFmE67L4JjW3HnABTeJ8KYC4WPE",
      "verifiedAt": "2026-12-02T02:00:01Z",
      "url": "http://example--b5bf05abb5238140.localhost:8790/"
    }
  ]
}
```

### 站点对象

| 字段 | 类型 | 含义 |
| --- | --- | --- |
| `slug` | string | 登记的站点标识 |
| `displayName` | string，可省略 | 站点的显示名称，空白时界面使用站点标识 |
| `source` | string | 规范化后的 ENS 或 IPNS 名称 |
| `revision` | string，可省略 | 登记或发布来源的版本，用于确认删除时对应的是同一份登记 |
| `status` | string | 当前同步状态，见下表 |
| `swarmPeerId` | string，可省略 | Kinpin 的 IPFS 节点 ID。返回此字段时，发布端可通过同一 HTTPS 服务地址的 WebSocket 与该节点建立直连。 |
| `url` | string | 长期托管网址，内容随当前快照更新 |
| `lastChecked` | string，可省略 | 最近一次检查完成的 UTC 时间，使用 RFC 3339 |
| `observed` | string，可省略 | 最近一次检查解析出的 `/ipfs/<CID>[/子目录]`。解析失败时省略。 |
| `lastError` | string，可省略 | 最近一次检查失败的技术信息，可用于排查 |
| `current` | 对象，可省略 | 正在提供的已核验快照。首个快照完成前省略。 |
| `snapshots` | 对象数组 | 所有已核验快照，按首次收录顺序排列，首次核验前为 `[]` |

快照对象含 `id`、`cid`、`path`、`verifiedAt` 和 `url`，类型均为字符串。`cid` 是 IPFS 根 CID，`path` 还可能包含子目录。`verifiedAt` 是该快照首次通过核验的 UTC 时间，使用 RFC 3339。`id` 由服务端生成，打开指定版本时直接使用返回的快照 `url`。

### 同步状态

| `status` | 含义 | Kinpage 可显示 |
| --- | --- | --- |
| `pending` | 尚无首轮检查结果 | 等待同步 |
| `syncing` | 正在排队或检查 | 正在同步 |
| `ready` | 最近一次检查成功，已有快照 | 托管可访问 |
| `degraded` | 最近一次检查失败，保留了已核验的快照 | 旧版可访问，更新待处理 |
| `error` | 最近一次检查失败，还没有可供访问的快照 | 同步失败，可重试 |

是否显示可打开的托管链接，以响应中是否有 `current` 为准。`syncing` 和 `degraded` 也可能带有可用的 `current`。确认**本次发布**已固定时，将 `current.path` 与本次发布的目标路径比较。`observed` 可用来显示服务已经看到的待核验目标。

### 站点信息和公共网关

`PUT /api/v1/sites/{slug}/settings` 可以提交 `displayName`、`source`、`gatewayEnabled` 中一个或多个字段。显示名称最多 80 个字符，传空字符串可以清除。发布来源使用 ENS 或 IPNS 名称。更改来源会自动排队核验，期间继续提供上一次通过核验的快照。历史快照仍使用原来的链接。文章评论的嵌入代码会跟随新来源更新。

```http
PUT /api/v1/sites/example/settings HTTP/1.1
Host: pin.ethna.me
Authorization: Bearer <token>
Content-Type: application/json

{"gatewayEnabled":true}
```

使用 `false` 关闭。相同请求可以重试。服务已接入公共网关，且站点来源是可用的单级 `.eth` 名称时，返回的站点对象会包含 `gateway`。例如 `{"url":"https://example.gateway.example/","enabled":true}`。同一个 ENS 名称可以在一个托管站点启用。

`enabled` 表示设置已保存。原地址在 ENS 的内容记录与已核验版本的来源一致时由 Kinpin 提供快照，响应头 `X-Kinpin-Snapshot` 包含快照 ID。开关关闭、尚无匹配的已核验版本或服务暂时不可达时，公共网关继续按当前 ENS 记录解析。托管网址和快照网址可以独立使用。

### 删除站点

管理员、关联钱包或关联社交账号可以调用 `DELETE /api/v1/sites/{slug}`。此操作会清除站点登记、历史快照记录、评论和本站绑定，并保留 Kubo 中的固定内容。客户令牌无权删除登记。可以把站点对象中的 `revision` 作为同名查询参数传入，旧站点省略该字段时传空字符串。如果登记或来源已经变更，带版本的删除请求会返回 `409`。删除后，已使用的客户开通码仍标记为已用。

### 客户令牌

管理员、关联钱包或关联社交账号可以调用 `PUT /api/v1/sites/{slug}/access`，请求为 `{"token":"kp_<base64url>"}`。使用 32 个密码学随机字节，以无填充的 base64url 编码并加前缀 `kp_`。每个站点有一个客户令牌，可以用相同请求重试。更换令牌后旧令牌失效，传 `{"token":""}` 撤销。Kinpin 使用 SHA-256 摘要验证客户端令牌，并加密保存可供查看的副本。

同一授权范围内可以调用 `GET /api/v1/sites/{slug}/access` 读取 `{"token":"kp_…"}`。使用浏览器会话时须提供当前的 `X-Kinpin-Session`。响应禁止缓存。旧版只有摘要的令牌在客户端下次成功使用后自动补存。未配置令牌时返回 `404 site_token_not_configured`，旧令牌尚未补存时返回 `404 site_token_not_saved`。

可以在 PowerShell 中按下列方式为已登记的站点生成并设置令牌。将 `$siteToken` 安全交给客户。

```powershell
$bytes = New-Object byte[] 32
$rng = [Security.Cryptography.RandomNumberGenerator]::Create()
try { $rng.GetBytes($bytes) } finally { $rng.Dispose() }
$siteToken = 'kp_' + [Convert]::ToBase64String($bytes).TrimEnd('=').Replace('+', '-').Replace('/', '_')
$accessUri = 'https://pin.ethna.me/api/v1/sites/example/access'
Invoke-RestMethod -Method Put -Uri $accessUri -Headers @{ Authorization = "Bearer $adminToken" } `
    -ContentType 'application/json' -Body (@{ token = $siteToken } | ConvertTo-Json -Compress)
```

### HTTP 错误

| 状态码 | 场景 | 客户端处理 |
| --- | --- | --- |
| `400` | 登记 JSON 或字段校验失败 | 检查 `slug`、`source` 和请求体 |
| `401` | 令牌缺失或无效 | 核对 API 地址和令牌 |
| `403` | 客户令牌请求管理员操作 | 使用管理员令牌登记站点或发放令牌 |
| `404` | 站点未登记或当前令牌无权访问 | 确认 `slug` 和令牌权限 |
| `409` | 站点标识、公共网关设置或客户令牌冲突 | 查看响应中的冲突信息 |
| `500` | 服务端无法保存登记 | 在部署端检查站点数据库和日志，之后可重试相同请求 |

这些接口错误返回 JSON，例如 `{"error":"site not found"}`。客户端可按状态码决定处理方式，`error` 和 `lastError` 用于展示排查信息。托管网址在首个已核验快照出现前返回 `503`，并带有 `Retry-After: 30`。

## Kinpage 接入顺序

1. **配置服务。** 保存 API 地址、站点 `slug` 和令牌。用 `GET /healthz` 检查连通性，用带令牌的管理请求验证权限。
2. **接入已登记站点。** 使用客户令牌时，由服务管理员登记站点。自托管时，客户端可以使用管理员令牌自动登记。Windows 端的 `Library.PublishSiteContext` 在发布并保存本地记录后已有 `publisher.Result.IPNS` 和 `publisher.Result.CID`。用 `Result.IPNS` 作 `source`，需要配合公共网关时登记 `example.eth` 这样的 ENS 名称。后续发布沿用同一个登记。
3. **每次发布后检查托管。** 本地 IPNS 发布成功后，可在后台调用 `POST /api/v1/sites/{slug}/sync` 加速更新。用 `GET /api/v1/sites/{slug}` 获取进度。将首次登记和手动同步的网络错误显示在托管状态中，本地 IPNS 发布结果单独保留。
4. **确认本次版本。** 对 Kinpage 直接发布的根目录，预期路径是 `/ipfs/<Result.CID>`。比较时可用 CID 库把两边转成同一种 CID 表示，源指向子目录时也要比较路径。请让发布端保持在线，直到返回的 `current.path` 与本次目标一致。如果这轮检查失败，用户仍可打开已有快照并稍后重试。
5. **展示网址。** 分享长期入口用 `url`。分享当前这一版用 `current.url`，分享历史记录用 `snapshots[].url`。直接使用服务端返回的完整网址。

部署和本地请求示例见 [项目 README](README.md)。接口以 [HTTP 实现](http.go) 和 [同步状态实现](tracker.go) 为准。
