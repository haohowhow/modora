<p>
  <img src="web/public/favicon.svg" alt="Modora 图标" width="64" height="64" />
</p>

# Modora

**面向 Surge 的自托管 `.sgmodule` 模块聚合、确定性编译与原子发布平台。**

只需在 iPhone / Mac / Apple TV 的 Surge 客户端安装一次固定 HTTPS 订阅地址，之后即可在 Web 控制台、REST API 或通过 AI Agent（MCP）增删上游模块、调整参数、编写本地覆写、锁定外部脚本、查看差异、原子发布与一键回滚。

## 架构概览

```mermaid
flowchart LR
  subgraph Upstreams["上游来源"]
    U1["HTTPS URL"]
    U2["粘贴文本 / 上传文件"]
    U3["外部 HTTPS 脚本"]
  end

  subgraph Core["Modora 单体服务 (Go + SQLite)"]
    F["SSRF 防护下载器\ninternal/fetch"]
    DB[("SQLite + WAL\nAES-256-GCM 加密")]
    C["纯函数 Surge 编译器\ninternal/surge"]
    R["原子发布与回滚引擎\ninternal/release"]
    J["无人值守巡检调度器\ninternal/jobs & unattended"]
    N["Bark / Webhook 通知\ninternal/notify"]
  end

  subgraph Control["管理与自动化"]
    W["内嵌 Vue 3 管理台"]
    API["REST API /api/v1/*"]
    MCP["MCP Server\nHTTP & Stdio"]
  end

  subgraph Clients["Surge 客户端"]
    S1["GET /sub/:token/:slug.sgmodule\n强 ETag / 304"]
    S2["GET /sub-asset/:token/:sha256.js\nHMAC 令牌 / immutable"]
  end

  U1 --> F --> DB
  U2 --> DB
  U3 --> F
  DB --> C --> R --> DB
  J --> F
  J --> R
  R --> N
  W & API & MCP --> R
  R --> S1 & S2
```

- **单一二进制交付**：生产构建将 Vue 3 + TypeScript + Naive UI 前端通过 `go:embed` 内嵌进 `CGO_ENABLED=0` 的 Go 单二进制（`bin/modora`），数据库使用无 CGO 依赖的 SQLite（`modernc.org/sqlite`，启用 WAL 与外键约束）。
- **纯函数编译器**：`internal/surge` 严禁访问网络和数据库，相同输入必定生成字节级完全一致的产物，并保留完整源行映射 `SourceMap`。

## 核心特性

1. **确定性 Surge 编译器（`internal/surge`）**
   - 自动规范化 UTF-8 BOM 与 CRLF，感知引号与花括号解析 `#!arguments`，仅做单次非递归 `{{{arg}}}` 字面替换，拒绝换行/NUL 及结构注入。
   - 支持白名单 `#!system`（`ios` / `macos` / `tvos`）与递归下降 `#!requirement` 表达式求值（禁止 `eval`）。
   - 支持 11 个配置段（`[General]`、`[Rule]` 含 `RULE-SET`/`DOMAIN-SET` 策略提取、`[URL Rewrite]`、`[Header Rewrite]`、`[Body Rewrite]`、`[Map Local]`、`[Host]`、`[Script]`、`[MITM]`、`[Panel]`、`[SSID Setting]`），禁止 `[Proxy]`、`[Proxy Group]` 与根证书字段 `ca-p12`/`ca-passphrase`，提供 29 种带源行号与修复建议的结构化诊断。
2. **来源与实例隔离、多设备参数管理**
   - 上游原文永不被覆盖；同一上游 URL 可创建多个独立实例，分别配置别名、启用状态与参数。
   - 参数优先级：`订阅覆盖 > 实例自定义 > 上游默认值`，严格区分未设置（继承）与显式空字符串。
   - 支持 `ios` / `macos` / `tvos` 多平台订阅、多设备参数对比矩阵与敏感参数脱敏（界面掩码为 `••••••••`）。
3. **订阅级本地覆写与脚本版本锁定**
   - 合并后支持确定性本地覆写（`append` / `replace` / `remove`，支持 `exact` / `contains` / `regex`），预览时展示每条覆写的命中计数。
   - 可将外部 HTTPS 脚本下载并加密保存为不可变快照，自动将 `script-path` 重写为 `/sub-asset/<token>/<sha256>.js`（HMAC 签名鉴权、`immutable` 缓存），解锁后历史快照仍保留以支持回滚。
4. **预览、差异对比、风险确认与原子发布回滚**
   - 预览有效期 15 分钟，绑定当前输入摘要与产物 SHA-256；草稿变更后旧预览自动失效。
   - 写成员列表和本地覆写强制 `If-Match` 乐观锁；发布支持 `Idempotency-Key` 幂等键，产物未变化时自动跳过重复发布。
   - 一键回滚复制历史字节生成新发布记录，自动暂停该订阅的自动发布并保留当前草稿；历史保留策略（默认 30 版）始终保护当前线上版、已固定版及回滚引用版。
5. **无人值守巡检与风险门控**
   - 后台按 `MODORA_CHECK_INTERVAL`（默认 `6h`）去重巡检上游来源，失败按 `5m → 10m → 20m → 正常间隔` 指数退避。
   - 默认自动采纳无风险候选，对策略为 `safe` 的订阅，检测到 `NEW_SCRIPT`、`NEW_CRON`、`EXPAND_MITM`、`DISABLE_CERT_VERIFY`、`PARAM_MIGRATION`、`EMPTY_MODULE` 或存在未发布人工草稿（`MANUAL_DRAFT_PENDING`）时自动暂停并记录逐条决策。
   - 「系统 → 无人值守 → 免确认直接更新」默认关闭。开启后自动采纳所有 URL 模块的风险变更，并为已有发布记录的 `safe` 订阅自动确认风险。人工草稿和编译阻断仍会阻止发布。
6. **加密存储与纵深安全**
   - 上游 URL、原始模块、参数值、本地覆写、预览产物、发布快照、锁定脚本和通知地址均使用 AES-256-GCM 静态加密，启动与 `/readyz` 执行主密钥金丝雀校验。
   - 管理员密码采用 bcrypt 存储，登录接口启用滑动窗口限流（单 IP 5 分钟 5 次 / 全局 30 次）；浏览器使用 `HttpOnly` + `SameSite=Lax` 会话 Cookie 配合 `X-CSRF-Token` 与同源校验。
   - 自动化 API Token 支持 4 级最小权限（`read`、`write_draft`、`publish`、`rollback`）；上游下载与通知发送均强制公网 IP 固定连接、禁止内网/回环/元数据地址与跨站转发认证头；应用访问日志与 Panic 日志自动脱敏 `/sub/<token>/` 和 `/sub-asset/<token>/`。
7. **通知推送与 MCP Agent 原生集成**
   - 内置 Bark 与 HTTPS Webhook 通知（经 SSRF 防护发送，覆盖发现更新、发布、自动发布、自动暂停、回滚与错误事件）。
   - 内置标准 JSON-RPC 2.0 MCP Server（协议版本 `2024-11-05`），同时支持 `POST /api/v1/mcp`（HTTP）与 `modora mcp`（Stdio）两种传输方式，暴露 9 个受权限约束的工具。

## 快速开始

### 1. Docker Compose 生产部署（推荐）

```bash
mkdir -m 0700 -p secrets
if [ ! -e secrets/master.key ]; then
  openssl rand -hex 32 > secrets/master.key
fi
chmod 0644 secrets/master.key
# 说明：父目录 secrets/ 权限为 0700 可防止宿主机其他用户读取，
# 密钥文件设 0644 可确保容器内 UID 10001 在标准与 Rootless Docker 下均可读取。
cp .env.example .env
# 编辑 .env，设置 MODORA_VERSION（如 0.2.0）和 MODORA_PUBLIC_URL（如 https://modora.your-domain.com）

docker compose config --quiet
docker compose build
docker compose run --rm modora migrate
# 仅 password 模式首次部署需要初始化管理员
docker compose run --rm modora admin init
docker compose up -d
docker compose ps
curl --fail --silent --show-error http://127.0.0.1:8765/readyz
```

> 完整的反向代理（Caddy / Nginx）、令牌日志脱敏、加密备份恢复与升级回退流程见 [`deploy/README.md`](deploy/README.md)。

### 2. 本地开发模式

工具链要求：Go `1.27.5`（[`go.mod`](go.mod)）、Node.js `24.18.0`（[`.node-version`](.node-version)）、pnpm `12.29.0`（[`web/package.json`](web/package.json)）。

```bash
make bootstrap
MODORA_ADMIN_PASSWORD='change-me-123' go run ./cmd/modora admin init
make dev
```

打开浏览器访问 `http://127.0.0.1:5173`。

- `make dev` 会在未设置 `MODORA_KEY_FILE` 时自动创建持久本地密钥 `data/dev.key`，并启动后端（`127.0.0.1:8765`）与 Vite 开发服务器（自动代理 `/api`、`/sub`、`/healthz`、`/readyz`）。
- 前端默认连接真实后端（`VITE_API_MODE=http`）；如需纯前端离线演示，可设置 `VITE_API_MODE=mock`。

### 3. 单二进制编译运行

```bash
make check
make test
make build

umask 077
mkdir -p secrets data
openssl rand -hex 32 > secrets/master.key
export MODORA_KEY_FILE="$PWD/secrets/master.key"
export MODORA_DB="$PWD/data/modora.db"
export MODORA_PUBLIC_URL="https://modora.example.com"

./bin/modora migrate
./bin/modora admin init
./bin/modora serve
```

## 环境变量速查

| 变量 | 默认值 | 说明 |
|---|---|---|
| `MODORA_LISTEN` | `127.0.0.1:8765` | HTTP 监听地址（容器内通常设为 `0.0.0.0:8765`） |
| `MODORA_DB` | `data/modora.db` | SQLite 数据库文件路径（容器内为 `/data/modora.db`） |
| `MODORA_PUBLIC_URL` | 空（回退为 `http://<listen>`） | 对外根地址，用于生成订阅链接和锁定脚本地址（**非空时必须为纯 `https://` Origin，不得含路径、查询串或凭证**） |
| `MODORA_KEY_FILE` | 空（仅开发用临时密钥） | 主加密密钥文件路径（至少 32 字节原始数据或 64 位十六进制字符）；未配置时每次重启随机生成临时密钥，数据无法跨重启解密 |
| `MODORA_CHECK_INTERVAL` | `6h` | 无人值守巡检与上游检查间隔（Go 正时长格式，如 `30m`、`6h`） |
| `MODORA_RETAIN_RELEASES` | `30` | 每个订阅默认保留的历史发布版本数（整数 `>= 1`；当前线上、已固定和回滚引用的版本始终保留） |
| `MODORA_UNATTENDED` | `false`（`.env.example` 中为 `0`） | 首次启动写入数据库的无人值守开关初始值（布尔值） |

**CLI 专用环境变量**：

| 变量 | 适用命令 | 说明 |
|---|---|---|
| `MODORA_AUTH_MODE` | `password` | 控制台认证方式，可选 `none` 或 `proxy`，见[认证配置](#控制台认证) |
| `MODORA_TRUSTED_PROXY` | 空 | proxy 模式必填，直连 Modora 的反向代理 IP |
| `MODORA_ADMIN_PASSWORD` | `modora admin init` | 非交互式指定管理员密码（至少 8 位）；未设置时交互式无回显输入 |
| `MODORA_URL` | 命令行控制（HTTP 模式） | 目标 Modora 服务地址（默认回退为 `http://$MODORA_LISTEN`） |
| `MODORA_API_TOKEN` | `modora mcp` / 命令行控制 | 作用域 API 令牌（`mod_tok_...`），HTTP 与 `--direct` 模式均严格校验权限 |
| `MODORA_CLI_TIMEOUT` | 命令行控制（HTTP 模式） | HTTP 请求超时时长（默认 `30s`） |

## CLI 命令速查

| 命令 | 说明 |
|---|---|
| `modora serve` | 启动 HTTP 服务、内嵌 Web 控制台与无人值守定时调度器（不传子命令时默认执行） |
| `modora migrate` | 执行待应用的 SQLite 数据库迁移 |
| `modora admin init` | 初始化唯一管理员账号（`admin`），支持交互式输入或 `MODORA_ADMIN_PASSWORD` |
| `modora backup <output-path> [--encrypt]` | 通过 SQLite `VACUUM INTO` 创建在线一致性备份（`0600` 权限，拒绝覆盖已存在文件） |
| `modora restore <backup-path> [--decrypt] [--force]` | 校验完整性与主密钥金丝雀后原子恢复备份 |
| `modora verify` | 输出 JSON 格式的数据库完整性、迁移版本、主密钥校验与记录统计报告 |
| `modora mcp` | 启动 Stdio 传输的 JSON-RPC 2.0 MCP Server（需设置 `MODORA_API_TOKEN`） |
| `modora status` / `health` / `meta` | 检查后端健康、就绪状态与构建/迁移元数据（支持 HTTP 与 `--direct` 双模式） |
| `modora module ...` | 模块导入、查询、更新、归档、查更新与参数管理（JSON 输出，详阅 [`docs/cli.md`](docs/cli.md)） |
| `modora sub ...` | 订阅、成员、本地覆写、脚本锁定、预览、发布、回滚与下载控制 |
| `modora policy` / `token` / `notify` / `unattended` / `audit` | 策略表、API 令牌、通知、无人值守与审计日志命令行控制 |
| `modora api [METHOD] <PATH>` | HTTP 模式下直接调用任意 REST API 端点 |
| `modora schema [resource]` | 输出机器可读的完整 CLI 命令 JSON 规范（方便 AI Agent 自发现） |
| `modora version` | 打印编译时注入的版本号、Git 提交号与构建时间 |

## 文档导航

| 文档 | 适用对象与内容 |
|---|---|
| [`docs/user-guide.md`](docs/user-guide.md) | 最终用户：Web 控制台完整操作指南、Surge 客户端接入、无人值守、通知与 FAQ |
| [`docs/cli.md`](docs/cli.md) | AI Agent 与命令行运维：双模式（HTTP / `--direct`）命令行控制、JSON 输出、退出码与完整命令参考 |
| [`docs/compiler-reference.md`](docs/compiler-reference.md) | 模块作者与排障：编译器处理管线、配置段合并规则、参数语义、`#!requirement` 与全部诊断/风险码 |
| [`docs/api-and-mcp.md`](docs/api-and-mcp.md) | 开发者与 AI Agent：REST API 鉴权、端点速查、curl 示例、MCP HTTP/Stdio 接入与 9 个工具说明 |
| [`deploy/README.md`](deploy/README.md) | 运维人员：Docker Compose / systemd 部署、Caddy & Nginx 反向代理、加密备份恢复与升级回退 |
| [`docs/openapi.yaml`](docs/openapi.yaml) | OpenAPI 3.1 完整接口契约与 Schema |
| [`DEVELOPMENT.md`](DEVELOPMENT.md) | 开发者：工程设计、架构约定与第 11 节 iPhone 真机验收清单 |
| [`docs/progress.md`](docs/progress.md) | 维护者：里程碑实施与验证记录 |

## 开发与验证命令

| 命令 | 作用 |
|---|---|
| `make bootstrap` | 检查 Go/Node/pnpm，下载 Go 依赖，按锁文件安装前端依赖并创建 `data/` |
| `make dev` | 自动准备本地开发密钥、执行迁移并并行启动后端与 Vite 开发服务器 |
| `make check` | `gofmt` 检查、`go vet ./...` 与前端 `vue-tsc -b --noEmit` |
| `make test` | 运行全部 Go 单元/集成测试与前端 Vitest 测试 |
| `make e2e` | 构建单二进制后运行 Playwright 桌面与移动端端到端测试 |
| `make build` | 构建前端、嵌入 `internal/webui/dist` 并输出静态 `bin/modora` |
| `make image` | 使用多阶段 [`Dockerfile`](Dockerfile) 构建带 Git 提交号的容器镜像 |
| `make clean` | 清理 `bin/`、`internal/webui/dist/` 与 `web/dist/` |

## 当前验收状态

代码已实现 M0–M6 全部核心能力，并通过了 `make check`、`make test`、解析器模糊测试（`FuzzParse`）、Playwright 桌面/移动端 E2E、CLI 备份恢复演练与 Docker Compose 容器冒烟验证（详见 [`docs/progress.md`](docs/progress.md)）。

> **待人工验证项**：在迁移日常使用的原生 Surge 模块前，请按 [`DEVELOPMENT.md`](DEVELOPMENT.md) 第 11 节在真实 iPhone Surge 设备、正式域名与 HTTPS 反向代理环境下完成真机验收清单。

## 控制台认证

修改环境变量后重启服务。使用 Compose 时修改 `.env`，运行 `docker compose up -d --build`。默认保留原有密码登录。切换到以下两种模式可跳过 `admin init`，已有密码会话在这两种模式下无效。切回 `password` 时需要已初始化的管理员。

- **免密访问** 设置 `MODORA_AUTH_MODE=none`。任何能连接服务的人都能管理模块、发布订阅和创建令牌。仅用于隔离的可信环境，切勿通过公网反代开放。
- **Authelia 等外部认证** 设置 `MODORA_AUTH_MODE=proxy` 和 `MODORA_TRUSTED_PROXY=127.0.0.1`（示例为同机原生部署）。填写 Modora 实际看到的代理对端 IP，容器部署建议使用独立网络和固定代理 IP。禁止绕过代理直连后端，避免其他客户端共享可信源 IP。

以下 Caddy 示例假设 Authelia 已配置该域名的访问策略。仅授权管理员，所有通过认证的用户都具有完整管理权限。退出时请在认证服务注销。

```caddyfile
modora.example.com {
    @download path /sub/* /sub-asset/*
    handle @download {
        reverse_proxy 127.0.0.1:8765
    }
    handle {
        route {
            request_header -Remote-User
            forward_auth 127.0.0.1:9091 {
                uri /api/authz/forward-auth
                copy_headers Remote-User
            }
            reverse_proxy 127.0.0.1:8765
        }
    }
}
```

代理必须清除客户端提交的 `Remote-User`，仅复制认证服务返回的用户名。Modora 每次请求都会检查代理来源和身份。订阅下载仍校验链接令牌。上例也会要求 API 和 MCP 客户端通过 Authelia，Modora 收到 Bearer 令牌后仍校验令牌权限。
