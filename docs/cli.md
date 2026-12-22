# Modora 命令行控制指南（CLI & AI Agent）

Modora 内置面向脚本与 AI Agent 设计的命令行控制界面：

- **默认结构化 JSON 输出**：成功结果统一输出到 `stdout`（支持 `--compact` 单行 JSON 与 `--format raw` 原始产物），失败时将结构化错误 JSON 输出到 `stderr`。
- **确定性退出码**：便于 Agent 与脚本直接判断错误类别。
- **双模式执行**：
  - **HTTP 模式（默认）**：通过 REST API 控制运行中的 `modora serve`（本地、Docker 或远程），严格遵守 API 令牌最小权限作用域与审计日志。
  - **本地直连模式（`--direct`）**：直接读取本地 SQLite 数据库与主密钥文件，可在服务未启动时运维或首次签发 API 令牌；若同时提供 `MODORA_API_TOKEN` / `--token`，仍会严格校验令牌权限。
- **自描述命令目录**：执行 `modora schema` 即可一次性输出所有命令、参数、权限作用域与退出码的完整 JSON 契约，方便 AI Agent 零前置文档快速上手。

## 1. 连接方式与全局参数

全局参数可放在子命令之前或之后（例如 `modora --direct module list` 与 `modora module list --direct` 等价），也支持可选的 `ctl` 前缀（如 `modora ctl module list`）。

| 全局参数 | 对应环境变量 | 说明 |
|---|---|---|
| `--url <base-url>` | `MODORA_URL` | HTTP 模式目标地址（默认回退为 `http://$MODORA_LISTEN`，即 `http://127.0.0.1:8765`） |
| `--token <token>` | `MODORA_API_TOKEN` | Bearer API 令牌（`mod_tok_...`）；HTTP 模式与 `--direct` 均支持并校验权限 |
| `--direct` | — | 切换为本地 SQLite 直连模式（与 `--url` 互斥） |
| `--db <path>` | `MODORA_DB` | `--direct` 模式使用的 SQLite 路径 |
| `--key-file <path>` | `MODORA_KEY_FILE` | `--direct` 模式使用的主密钥文件路径 |
| `--public-url <url>` | `MODORA_PUBLIC_URL` | `--direct` 模式用于生成订阅/脚本链接的对外根地址 |
| `--actor <name>` | — | `--direct` 无令牌模式写入审计日志的操作者名称（默认 `cli`） |
| `--timeout <dur>` | `MODORA_CLI_TIMEOUT` | HTTP 请求超时（默认 `30s`） |
| `--format <fmt>` | — | 输出格式：`json`（默认美化）、`compact`（单行）、`raw`（原始 `.sgmodule` 文本） |
| `--compact` | — | `--format compact` 快捷方式 |
| `-h`, `--help` | — | 查看全局或指定资源帮助 |

## 2. 退出码约定

| 退出码 | 含义 | 典型场景 |
|---|---|---|
| `0` | 成功 | 命令执行成功 |
| `1` | 运行时错误 | 网络不可达、内部错误、上游抓取失败 |
| `2` | 用法/参数错误 | 缺少必填参数、未知选项、非法 JSON |
| `3` | 认证/权限错误 | 缺少/无效 `MODORA_API_TOKEN` 或令牌缺少所需 scope（`401`/`403`） |
| `4` | 资源不存在 | 模块、订阅、发布版本、令牌或巡检记录不存在（`404`） |
| `5` | 冲突/校验未通过 | `If-Match` 乐观锁过期、存在阻断编译错误、未确认发布风险（`409`/`412`/`422`） |

## 3. 快速上手（AI Agent 推荐流程）

### 3.1 首次本地签发 AI 专用令牌

```bash
# 本地直连数据库签发最小权限令牌（仅需执行一次）
modora token create --direct \
  --name "ai-cli" \
  --scopes "read,write_draft,publish,rollback"

export MODORA_URL="http://127.0.0.1:8765"
export MODORA_API_TOKEN="mod_tok_..."
```

### 3.2 发现命令与检查后端状态

```bash
# 获取机器可读的完整 CLI 命令 Schema
modora schema --compact

# 检查服务存活、就绪状态与版本号
modora status
```

### 3.3 完整操作示例（导入模块 → 调参 → 加入订阅 → 预览 → 发布 → 回滚）

```bash
# 1. 导入模块（支持 --source-url、--file、--text、--stdin）
modora module import --file ./adblock.sgmodule --alias "AdBlock"

# 2. 列出模块（--summary 省略 rawContent，节省 AI 上下文）
modora module list --summary

# 3. 修改模块实例参数（set 设空串仍生效；unset 恢复继承默认值）
modora module set-args <module_id> --set policy=DIRECT --unset debug

# 4. 创建订阅并添加成员
modora sub create --name "Daily iOS" --slug "daily-ios" --platform ios --auto-publish safe
modora sub add-member <sub_id> <module_id> --position 0

# 5. 添加本地覆写规则
modora sub add-override <sub_id> \
  --section Rule --action append --value "DOMAIN,ads.example.com,REJECT"

# 6. 生成预览（--summary 省略大文本产物；可用 --out 另存 .sgmodule）
modora sub preview <sub_id> --summary --out /tmp/preview.sgmodule

# 7. 发布（方式 A：按预览摘要精确发布；方式 B：一键 --from-preview）
modora sub publish <sub_id> \
  --preview-id <preview_id> \
  --input-digest <input_digest> \
  --artifact-digest <artifact_digest> \
  --idempotency-key "rel-001"

# 或：自动预览并在无阻断/无未确认风险时发布
modora sub publish <sub_id> --from-preview --idempotency-key "rel-002"

# 8. 查看历史发布并回滚
modora sub releases <sub_id> --summary
modora sub rollback <sub_id> <release_id>
```

## 4. 命令速查表

### 系统与通用

- `modora status` / `modora health` / `modora meta` — 查看后端健康、就绪检查与构建元数据（`modora health` 在服务未就绪时以非零退出码返回；`--direct` 模式需同时指定 `--key-file` / `MODORA_KEY_FILE`）
- `modora schema [resource]` — 输出完整或按资源过滤的 JSON 命令规范
- `modora help [resource]` — 查看人类可读帮助
- `modora api [METHOD] <PATH> [--data JSON | --file PATH | --stdin] [-H 'K: V'] [-q k=v] [-i]` — HTTP 模式下直接调用任意 REST API 端点

### 模块（`module` / `modules` / `mod`）

- `modora module list [--q STR] [--kind url|text|file] [--enabled=BOOL] [--has-update=BOOL] [--summary] [--limit N] [--offset N]`
- `modora module get <id>`
- `modora module import (--source-url URL... | --file PATH | --text CONTENT | --stdin) [--alias NAME] [--label LABEL]`
- `modora module clone <source-module-id> [--alias NAME]`
- `modora module update <id> [--alias NAME] [--enabled=BOOL | --enable | --disable]`
- `modora module archive <id>`
- `modora module check-update <id>` / `modora module check-updates`
- `modora module accept-update <id>` / `modora module dismiss-update <id>`
- `modora module args <id>`
- `modora module set-args <id> [--set K=V ...] [--unset K ...] [--sensitive a,b | --clear-sensitive] [--json JSON | --file PATH | --stdin]`

### 订阅与发布（`sub` / `subs` / `subscription`）

- `modora sub list [--q STR] [--limit N] [--offset N]`
- `modora sub get <id>`
- `modora sub create --name NAME --slug SLUG [--platform ios|macos|tvos] [--core-version VER] [--auto-publish manual|safe|paused]`
- `modora sub update <id> [--name NAME] [--platform P] [--core-version V] [--auto-publish POLICY]`
- `modora sub rotate-token <id>`
- `modora sub members <id>`
- `modora sub set-members <id> --if-match REV (--json JSON | --file PATH | --stdin)`
- `modora sub add-member <sub-id> <module-id> [--if-match REV] [--position N] [--enabled=BOOL | --disable] [--override K=V ...]`
- `modora sub remove-member <sub-id> <module-id> [--if-match REV]`
- `modora sub overrides <id>`
- `modora sub set-overrides <id> --if-match REV (--json JSON | --file PATH | --stdin)`
- `modora sub add-override <id> --section SEC --action append|remove|replace [--id ID] [--match-type exact|contains|regex] [--match STR] [--value STR] [--comment STR] [--enabled=BOOL | --disable] [--if-match REV]`
- `modora sub remove-override <sub-id> <override-id> [--if-match REV]`
- `modora sub scripts <id>`
- `modora sub lock-script <id> (--all | --script-url URL [--name NAME])`
- `modora sub unlock-script <sub-id> <lock-id>`
- `modora sub preview <id> [--artifact] [--summary] [--out FILE]`
- `modora sub publish <id> (--preview-id ID --input-digest SHA --artifact-digest SHA | --from-preview) [--confirm-risk ID ...] [--confirm-all-risks] [--idempotency-key KEY]`
- `modora sub releases <id> [--summary] [--limit N] [--offset N]`
- `modora sub pin-release <sub-id> <release-id>`
- `modora sub rollback <sub-id> <release-id>`
- `modora sub download <sub-token> <slug> [--out FILE]`

### 策略、令牌、通知、无人值守与审计

- `modora policy list` / `modora policy set <p1> [p2 ...] | (--json JSON | --file PATH | --stdin)`
- `modora token list` / `modora token create --name NAME --scopes read,write_draft[,publish,rollback] [--expires-days N]` / `modora token revoke <id>`
- `modora notify get` / `modora notify set [--enabled=BOOL] [--bark-url URL] [--webhook-url URL] [--events e1,e2]` / `modora notify test`
- `modora unattended status` / `enable` / `disable` / `run` / `runs [--limit N]` / `run-detail <run-id>`
- `modora audit [list] [--q STR] [--action ACTION] [--actor-filter ACTOR] [--limit N] [--offset N]`
