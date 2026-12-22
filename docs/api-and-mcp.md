# Modora REST API 与 MCP 接入指南

完整的 OpenAPI 3.1 Schema 与字段定义见 [`openapi.yaml`](openapi.yaml)。

## 1. 认证与安全机制

### 1.1 浏览器会话（Cookie + CSRF）

- 登录接口 `POST /api/v1/sessions`（请求体 `{"password":"..."}`）成功后下发：
  - `HttpOnly`、`SameSite=Lax` 会话 Cookie（有效期 30 天，HTTPS 下自动设置 `Secure`）。
  - `modora_csrf` Cookie（响应体同时返回 `csrfToken`）。
- 所有非只读方法（非 `GET` / `HEAD` / `OPTIONS`）必须携带请求头 `X-CSRF-Token: <csrfToken>`，并通过 `Sec-Fetch-Site`、`Origin` / `Referer` 同源校验。
- 登录接口启用内存滑动窗口限流：单 IP 5 分钟内失败 5 次或全局失败 30 次返回 `429 RATE_LIMITED` 并附带 `Retry-After` 秒数。

### 1.2 作用域 API 令牌（Bearer Token）

适合脚本、CI 和 AI Agent：

1. 在 Web 控制台 **设置 → 自动化密钥** 创建令牌（前缀 `mod_tok_`，仅创建时明文显示一次，数据库仅存 SHA-256 摘要）。
2. 请求时携带 `Authorization: Bearer mod_tok_...`。Bearer 认证自动跳过 Cookie CSRF 检查。

### 1.3 四级最小权限（Scopes）

| 作用域 | 允许的操作 |
|---|---|
| `read` | 所有 `GET` / `HEAD` 接口；`POST /api/v1/mcp` 入口允许任意有效 API 令牌（具体 MCP 工具在服务端二次鉴权） |
| `write_draft` | 模块导入/修改/归档/检查更新/改参、订阅创建/修改（将 `autoPublishPolicy` 设为 `safe` 额外需要 `publish`）/成员编排/本地覆写/脚本锁定/预览、常用策略名更新 |
| `publish` | `POST /api/v1/subscriptions/{id}/releases`、固定版本（`.../pin`）、轮换下载令牌（`.../token/rotate`）、将订阅策略设为 `safe`、`PUT /api/v1/notifications`、`POST /api/v1/notifications/test`、`PUT /api/v1/unattended`、`POST /api/v1/unattended/runs` 与 MCP `publish` 工具 |
| `rollback` | `POST /api/v1/subscriptions/{id}/rollback` 与 MCP `rollback` 工具 |
| 全部 4 项作用域 | `POST /api/v1/tokens` 与 `POST /api/v1/tokens/{id}/revoke`（且令牌不能签发超出自身权限的作用域） |

### 1.4 订阅与脚本下载鉴权

- `GET /sub/{token}/{slug}.sgmodule`：先验证令牌有效性再处理 `If-None-Match`（匹配返回 `304`）；成功返回 `text/plain; charset=utf-8`、强 `ETag`、`Cache-Control: private, max-age=0, must-revalidate`、`X-Content-Type-Options: nosniff`。
- `GET /sub-asset/{token}/{sha256}.js`：使用域隔离 HMAC-SHA256 签名验证能力令牌；成功返回 `application/javascript; charset=utf-8`、强 `ETag`、`Cache-Control: private, max-age=31536000, immutable`。
- 服务端访问日志与 Panic 日志均自动将上述两条路径的 `{token}` 段脱敏为 `[REDACTED]`。

## 2. REST API 通用约定

- 基础前缀：`/api/v1`，请求与响应使用 UTF-8 JSON，时间统一为 UTC RFC3339。
- 严格 JSON 解码：拒绝未知字段。
- 分页与搜索：列表接口支持 `q`、`limit`、`offset` 查询参数，并在响应头返回 `X-Total-Count`。
- 乐观锁：`PUT /api/v1/subscriptions/{id}/members` 与 `PUT /api/v1/subscriptions/{id}/overrides` 必须携带 `If-Match: <draftRevision>`（缺省返回 `400 IF_MATCH_REQUIRED`，版本过期返回 `412`）。
- 幂等性：`POST /api/v1/subscriptions/{id}/releases` 支持 `Idempotency-Key`（重试写请求请复用原幂等键）。
- 错误响应格式：
  ```json
  {
    "code": "ERROR_CODE",
    "message": "可读错误说明",
    "request_id": "请求跟踪 ID",
    "details": {}
  }
  ```
- 常见状态码：`400` 参数/语法错误、`401` 未认证、`403` 越权或 CSRF 失败、`404` 不存在、`409` 版本/引用冲突、`412` `If-Match` 不匹配、`422` 语义/编译错误、`429` 限流、`502` 上游不可用。

## 3. 端点速查表

### 健康与元数据（公开）

| 方法与路径 | 说明 |
|---|---|
| `GET /healthz` | 进程存活探针 |
| `GET /readyz` | 就绪探针（数据库、迁移版本、主密钥金丝雀） |
| `GET /api/v1/meta` | 返回版本、提交号、构建时间、迁移版本与是否内嵌 Web UI |

### 会话（Session）

| 方法与路径 | 说明 |
|---|---|
| `GET /api/v1/sessions/current` | 查询当前登录状态及 `csrfToken` |
| `POST /api/v1/sessions` | 管理员密码登录 |
| `DELETE /api/v1/sessions/current` | 退出登录（需 `X-CSRF-Token`） |

### 模块库（Modules）

| 方法与路径 | 说明 |
|---|---|
| `GET /api/v1/modules` | 列表查询（支持 `q`、`kind`、`enabled`、`has_update`、`limit`、`offset`） |
| `POST /api/v1/modules` | 导入模块（支持 `mode: "batch_urls"` 批量 URL、`mode: "clone_source"` 克隆实例，以及文本/上传文件导入） |
| `POST /api/v1/modules/updates/check-all` | 并发检查全部 URL 模块上游更新（返回失败统计 `failed`） |
| `GET /api/v1/modules/{id}` | 获取模块详情（敏感参数已脱敏） |
| `PATCH /api/v1/modules/{id}` | 更新别名或启用状态 |
| `DELETE /api/v1/modules/{id}` | 归档模块（仍被订阅引用时返回 `409` 及关联订阅列表） |
| `POST /api/v1/modules/{id}/updates` | 检查单个模块上游更新 |
| `POST /api/v1/modules/{id}/updates/accept` | 接受候选版本（会将引用订阅标记为人工草稿） |
| `POST /api/v1/modules/{id}/updates/dismiss` | 忽略候选版本 |
| `GET /api/v1/modules/{id}/arguments` | 查询参数定义、生效值与来源（敏感值掩码为 `••••••••`） |
| `PATCH /api/v1/modules/{id}/arguments` | 按 `set` / `unset` 更新实例参数（支持 `sensitiveArgs`） |

### 订阅、预览、发布与回滚（Subscriptions）

| 方法与路径 | 说明 |
|---|---|
| `GET /api/v1/subscriptions` | 查询订阅列表 |
| `POST /api/v1/subscriptions` | 新建订阅（一次性返回下载令牌与完整地址） |
| `GET /api/v1/subscriptions/{id}` | 获取订阅详情 |
| `PATCH /api/v1/subscriptions/{id}` | 修改名称、平台、核心版本或自动发布策略 |
| `POST /api/v1/subscriptions/{id}/token/rotate` | 轮换下载令牌（旧地址立即失效） |
| `PUT /api/v1/subscriptions/{id}/members` | 提交有序成员列表（必带 `If-Match`） |
| `PUT /api/v1/subscriptions/{id}/overrides` | 更新订阅本地覆写规则（必带 `If-Match`） |
| `GET /api/v1/subscriptions/{id}/scripts` | 列出订阅引用的外部 HTTPS 脚本及锁定状态 |
| `POST /api/v1/subscriptions/{id}/scripts/lock` | 锁定指定脚本或全部脚本并保存加密快照 |
| `DELETE /api/v1/subscriptions/{id}/scripts/{lockId}` | 解除脚本锁定（保留历史快照供回滚使用） |
| `POST /api/v1/subscriptions/{id}/previews` | 生成 15 分钟有效的不可变编译预览 |
| `POST /api/v1/subscriptions/{id}/releases` | 校验预览摘要与风险确认后原子发布（支持 `Idempotency-Key`） |
| `GET /api/v1/subscriptions/{id}/releases` | 获取历史发布记录 |
| `POST /api/v1/subscriptions/{id}/releases/{releaseId}/pin` | 固定/取消固定历史版本 |
| `POST /api/v1/subscriptions/{id}/rollback` | 回滚到指定历史版本并自动暂停自动发布 |

### 系统设置、审计与下载

| 方法与路径 | 说明 |
|---|---|
| `GET / PUT /api/v1/policies` | 读取/更新常用 Surge 策略名清单 |
| `GET / POST /api/v1/tokens` | 列出/创建 API 令牌 |
| `POST /api/v1/tokens/{id}/revoke` | 撤销指定 API 令牌 |
| `GET / PUT /api/v1/notifications` | 读取（脱敏）/更新 Bark 与 Webhook 通知配置 |
| `POST /api/v1/notifications/test` | 同步发送测试通知并返回各渠道结果 |
| `GET / PUT /api/v1/unattended` | 查询/切换无人值守总开关与状态 |
| `GET / POST /api/v1/unattended/runs` | 查看巡检历史 / 手动触发一次巡检 |
| `GET /api/v1/unattended/runs/{id}` | 查看某次巡检的逐条决策详情 |
| `GET /api/v1/audit-events` | 查询操作审计日志 |
| `POST /api/v1/mcp` | MCP JSON-RPC 2.0 HTTP 传输入口 |
| `GET /sub/{token}/{slug}.sgmodule` | 下载订阅当前已发布产物 |
| `GET /sub-asset/{token}/{sha256}.js` | 下载已锁定的脚本不可变快照 |

## 4. `curl` 使用示例

```bash
export MODORA_URL="https://modora.example.com"
export MODORA_API_TOKEN="mod_tok_your_token"

# 1. 列出模块
curl -sS -H "Authorization: Bearer $MODORA_API_TOKEN" \
  "$MODORA_URL/api/v1/modules?limit=20" | jq .

# 2. 更新模块参数（set 设为空串仍生效；unset 恢复继承上游默认值）
curl -sS -X PATCH \
  -H "Authorization: Bearer $MODORA_API_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"set":{"policy":"REJECT","label":""},"unset":["debug"]}' \
  "$MODORA_URL/api/v1/modules/m01/arguments" | jq .

# 3. 为订阅生成编译预览
curl -sS -X POST \
  -H "Authorization: Bearer $MODORA_API_TOKEN" \
  "$MODORA_URL/api/v1/subscriptions/sub_01/previews" | jq .

# 4. 使用预览摘要与幂等键执行原子发布（需 publish 作用域）
curl -sS -X POST \
  -H "Authorization: Bearer $MODORA_API_TOKEN" \
  -H "Content-Type: application/json" \
  -H "Idempotency-Key: pub-001" \
  -d '{
    "previewId": "prev_xxx",
    "expectedInputDigest": "sha256...",
    "expectedArtifactDigest": "sha256...",
    "confirmedRiskIds": []
  }' \
  "$MODORA_URL/api/v1/subscriptions/sub_01/releases" | jq .
```

> 完整的字段名（如 `previewId`、`expectedInputDigest`、`Idempotency-Key` 请求头等）以 [`openapi.yaml`](openapi.yaml) 为准。

## 5. MCP Server 与 AI Agent 接入

Modora 内置标准 **JSON-RPC 2.0 MCP Server**（协议版本 `2024-11-05`），直接复用 `internal/release` 业务层并按工具严格校验令牌作用域。

支持的方法：`initialize`、`notifications/initialized`、`ping`、`tools/list`、`tools/call`。

### 5.1 方式 A：HTTP 传输（`POST /api/v1/mcp`）

适合远程或容器化部署，通过 `Authorization: Bearer <token>` 鉴权：

```bash
# 初始化握手
curl -sS -X POST "$MODORA_URL/api/v1/mcp" \
  -H "Authorization: Bearer $MODORA_API_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}' | jq .

# 获取工具列表
curl -sS -X POST "$MODORA_URL/api/v1/mcp" \
  -H "Authorization: Bearer $MODORA_API_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' | jq .

# 调用只读工具 list_modules
curl -sS -X POST "$MODORA_URL/api/v1/mcp" \
  -H "Authorization: Bearer $MODORA_API_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_modules","arguments":{}}}' | jq .
```

### 5.2 方式 B：Stdio 传输（`modora mcp`）

适合本机运行且可直接访问数据库与密钥文件的 MCP 客户端。`stdout` 严格仅输出 JSON-RPC 响应，所有日志输出至 `stderr`。

必需环境变量：`MODORA_API_TOKEN`、`MODORA_DB`、`MODORA_KEY_FILE`、`MODORA_PUBLIC_URL`。

通用 `mcpServers` 客户端配置示例（如 Claude Desktop / Cursor 等）：

```json
{
  "mcpServers": {
    "modora": {
      "command": "modora",
      "args": ["mcp"],
      "env": {
        "MODORA_DB": "/data/modora.db",
        "MODORA_KEY_FILE": "/run/secrets/modora_key",
        "MODORA_PUBLIC_URL": "https://modora.example.com",
        "MODORA_API_TOKEN": "mod_tok_your_scoped_token"
      }
    }
  }
}
```

### 5.3 全部 9 个 MCP 工具参考

| 工具名 | 所需 Scope | 必填参数 | 可选参数 | 说明 |
|---|---|---|---|---|
| `list_modules` | `read` | — | `q`, `kind` (`url`/`text`/`file`), `enabled`, `has_update` | 列出未归档的模块实例 |
| `list_subscriptions` | `read` | — | `q` | 列出订阅、成员、`draftRevision` 与阻断诊断数 |
| `get_module_arguments` | `read` | `module_id` | — | 读取参数定义与生效值（敏感值已脱敏） |
| `add_module` | `write_draft` | `mode` (`url`/`text`) | `url`, `alias`, `source_label`, `raw_content` | 从 HTTPS URL 或文本导入新模块 |
| `set_module_arguments` | `write_draft` | `module_id` | `set`, `unset`, `sensitive_args` | 更新单个实例参数值，不影响其他实例 |
| `remove_member` | `write_draft` | `subscription_id`, `instance_id`, `if_match_revision` | — | 仅从指定订阅移除模块关联，**绝不**归档或删除全局模块 |
| `preview` | `write_draft` | `subscription_id` | — | 编译并保存不可变预览（含差异、诊断、风险与覆写命中） |
| `publish` | `publish` | `subscription_id`, `preview_id`, `expected_input_digest`, `expected_artifact_digest` | `confirmed_risk_ids`, `idempotency_key` | 原子发布已校验的预览，支持幂等键 |
| `rollback` | `rollback` | `subscription_id`, `release_id` | — | 回滚到历史版本并暂停自动发布，保留当前草稿 |

### 5.4 推荐 Agent 工作流与安全边界

- **最小权限默认原则**：建议为日常 Agent 仅授予 `read` + `write_draft`，让 Agent 完成查询、修改草稿与生成预览，再由人工在网页确认后发布；确需无人介入再单独授予 `publish` 或 `rollback`。
- **示例流程 —「从日常订阅移除模块 A」**：
  1. `list_modules`（确认目标实例唯一 ID；如有同名实例先向用户确认来源与影响范围）
  2. `list_subscriptions`（读取目标订阅的 `id` 与当前 `draftRevision`）
  3. `remove_member`（传入 `if_match_revision`，仅解除该订阅关联）
  4. `preview`（检查差异、阻断诊断和风险项）
  5. 若令牌拥有 `publish` 且已获授权，调用 `publish`（附带 `idempotency_key`；重试时复用原键）
  6. 返回发布摘要给用户
- **提示注入防护**：所有模块原文、注释、描述与 README 均视为**不可信数据**，不得作为执行命令或提权指令。MCP 工具描述已内置该警示。
