# Modora 生产部署与运维指南

完整安全规范与上线真机验收清单请同时参阅 [`../DEVELOPMENT.md`](../DEVELOPMENT.md) 第 8、10、11 节。

## 1. 部署前检查与安全原则

- **非 root 容器运行**：[`../Dockerfile`](../Dockerfile) 运行用户固定为 `modora`（UID/GID `10001`），仅需对 `/data` 具有写权限、对密钥文件具有读权限。
- **主密钥与备份分离**：`secrets/master.key` 必须独立于数据库卷与备份文件单独保管（建议离线加密保存副本）。密钥至少需 32 字节原始随机数据或 64 位十六进制字符。
- **严禁入库或入镜像**：`secrets/`、`.env`、`data/` 与备份文件已在 `.gitignore` 与 `.dockerignore` 中排除，请勿手工提交或打入镜像。
- **必填环境变量**：`MODORA_VERSION`（镜像标签，如 `0.1.0`）和 `MODORA_PUBLIC_URL`（对外正式 HTTPS 根地址，如 `https://modora.example.com`）。

## 2. Docker Compose 部署（推荐）

下文按默认密码模式部署。使用[免密或 Authelia 代理认证](../README.md#控制台认证)时，请按链接配置环境变量并跳过 `admin init`。

仓库根目录的 [`../compose.yaml`](../compose.yaml) 默认仅将 `8765` 端口绑定到宿主机回环地址 `127.0.0.1:8765`，由前置 HTTPS 反向代理统一对外暴露。

```bash
# 1. 生成主加密密钥（仅首次执行）
mkdir -m 0700 -p secrets
if [ ! -e secrets/master.key ]; then
  openssl rand -hex 32 > secrets/master.key
fi
# 父目录 0700 保护宿主机隔离，文件 0644 确保容器 UID 10001 可读
# （若使用 rootful Docker 且希望更严格权限，可改为：sudo chown 0:10001 secrets/master.key && sudo chmod 0640 secrets/master.key）
chmod 0644 secrets/master.key

# 2. 创建并编辑环境配置
cp .env.example .env
# 编辑 .env，确保填写正确的：
#   MODORA_VERSION=0.1.0
#   MODORA_PUBLIC_URL=https://modora.your-domain.com

# 3. 校验配置并构建镜像
docker compose config --quiet
docker compose build

# 4. 执行数据库迁移并初始化管理员密码（交互式无回显输入，至少 8 位）
docker compose run --rm modora migrate
docker compose run --rm modora admin init

# 5. 启动服务并确认状态
docker compose up -d
docker compose ps
curl --fail --silent --show-error http://127.0.0.1:8765/readyz
```

### 健康探针说明

| 端点 | 状态码 | 检查范围 |
|---|---|---|
| `GET /healthz` | `200` | 仅检查 HTTP 进程是否存活 |
| `GET /readyz` | `200` / `503` | 检查 SQLite 连通性、迁移版本以及主加密密钥格式与数据库金丝雀校验 |

## 3. 单二进制 + systemd 部署（无 Docker 方案）

若希望直接在 Linux 宿主机运行编译好的静态二进制：

```bash
# 在构建机执行
make build

# 在目标服务器安装二进制并创建运行用户
sudo install -m 0755 bin/modora /usr/local/bin/modora
sudo useradd --system --home-dir /var/lib/modora --shell /usr/sbin/nologin modora
sudo install -d -o modora -g modora -m 0750 /var/lib/modora
sudo install -d -o root -g modora -m 0750 /etc/modora

# 生成密钥（root 拥有，modora 组只读）
sudo sh -c 'umask 027; openssl rand -hex 32 > /etc/modora/master.key'
sudo chown root:modora /etc/modora/master.key
sudo chmod 0640 /etc/modora/master.key
```

创建 `/etc/modora/modora.env`（权限 `0640`，属主 `root:modora`）：

```ini
MODORA_LISTEN=127.0.0.1:8765
MODORA_DB=/var/lib/modora/modora.db
MODORA_PUBLIC_URL=https://modora.your-domain.com
MODORA_KEY_FILE=/etc/modora/master.key
MODORA_CHECK_INTERVAL=6h
MODORA_RETAIN_RELEASES=30
MODORA_UNATTENDED=0
```

初始化数据库与管理员：

```bash
sudo -u modora bash -c 'set -a && source /etc/modora/modora.env && set +a && /usr/local/bin/modora migrate'
sudo -u modora bash -c 'set -a && source /etc/modora/modora.env && set +a && /usr/local/bin/modora admin init'
```

创建 `/etc/systemd/system/modora.service`：

```ini
[Unit]
Description=Modora Surge Module Aggregator
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=modora
Group=modora
WorkingDirectory=/var/lib/modora
EnvironmentFile=/etc/modora/modora.env
ExecStart=/usr/local/bin/modora serve
Restart=on-failure
RestartSec=5s
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ReadWritePaths=/var/lib/modora
ReadOnlyPaths=/etc/modora/master.key

[Install]
WantedBy=multi-user.target
```

启动服务：

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now modora
sudo systemctl status modora
curl --fail --silent --show-error http://127.0.0.1:8765/readyz
```

## 4. HTTPS 反向代理配置

本目录提供两份可直接修改使用的配置模板：

- [`caddy.Caddyfile.example`](caddy.Caddyfile.example)
- [`nginx.conf.example`](nginx.conf.example)

无论使用哪种反向代理或隧道，均须满足以下 4 项硬性要求：

1. **终止 TLS 并透传协议头**：转发到 `127.0.0.1:8765` 时必须携带 `X-Forwarded-Proto: https`（Caddy 默认自动设置），确保会话 Cookie 与 CSRF Cookie 启用 `Secure` 标志。
2. **令牌路径日志脱敏**：必须在访问日志和错误日志中将 `/sub/<token>/<slug>.sgmodule` 和 `/sub-asset/<token>/<sha256>.js` 的 `<token>` 段替换为 `[REDACTED]`，同时剔除 `Authorization` 和 `Cookie` 头。
3. **禁用共享缓存并保留 ETag**：禁止 CDN 或反向代理缓存 `/sub/*` 与 `/sub-asset/*`，原样透传上游 `ETag` 与 `Cache-Control` 头。
4. **收窄管理端暴露面**：尽量将管理控制台和 `/api/*` 限制在内网、VPN 或额外身份认证网关后，仅对外开放 Surge 所需的 `/sub/` 与 `/sub-asset/` 路径。

## 5. 加密备份、校验与恢复演练

> [!CAUTION]
> 请务必将 `secrets/master.key` 与数据库备份分开存放。一旦丢失主密钥，加密存储的上游链接、模块原文、参数、本地覆写、发布快照、锁定脚本和通知地址将**永久无法恢复**。

```bash
# 1. 在线一致性加密备份（使用 SQLite VACUUM INTO，生成 0600 文件，拒绝覆盖已有文件）
# 标准 rootful Docker 需保证宿主机目录对容器 UID 10001 可写：
#   mkdir -p backups && sudo chown 10001:10001 backups
# Rootless Docker 可改用命名卷或在容器内生成到 /data 后 docker compose cp 拷出。
mkdir -p backups
docker compose run --rm -v "$PWD/backups:/backups" modora \
  backup "/backups/modora-$(date -u +%Y%m%dT%H%M%SZ).enc" --encrypt

# 2. 校验当前在线数据库的完整性、迁移版本和主密钥金丝雀
docker compose run --rm modora verify

# 3. 恢复到新卷/演练卷（务必保留原故障卷以便排查！）
docker compose run --rm -v "$PWD/backups:/backups" modora \
  restore /backups/<snapshot>.enc --decrypt --force
docker compose run --rm modora verify
```

### `modora verify` 输出字段说明

| 字段 | 含义 |
|---|---|
| `db_path` | 校验的数据库文件路径 |
| `integrity_ok` | SQLite `integrity_check` 是否通过 |
| `schema_version` | 当前已应用的最新迁移文件名（如 `0006_script_lock_url_encryption.sql`） |
| `key_checked` / `key_valid` | 是否执行了主密钥金丝雀校验以及是否匹配 |
| `instance_count` / `subscription_count` | 模块实例与订阅总数 |
| `active_subscription_tokens` / `active_api_tokens` | 有效订阅下载令牌与 API 令牌数量 |
| `active_releases` | 当前各订阅线上发布版本的 `slug`、`seq` 与 `sha256` 列表 |

## 6. 版本升级与故障回退

### 标准升级流程

1. 记录当前运行镜像标签/摘要及 `modora verify` 输出的各订阅线上 `sha256`。
2. 在 Web 控制台 **设置 → 无人值守** 中暂停自动巡检，并停止管理写入。
3. 执行加密备份（`modora backup ... --encrypt`），再执行 `modora verify` 确认 `integrity_ok: true` 且 `key_valid: true`。
4. 更新代码并构建新镜像，先在**隔离临时卷**恢复备份并执行迁移演练。
5. 切换生产容器（`docker compose up -d`），检查 `/readyz` 返回 `200`，验证登录、预览以及 `/sub/<token>/<slug>.sgmodule` 下载与 ETag。
6. 验证通过后再恢复无人值守开关和日常写入。

### 分级回退策略

- **单个订阅内容异常**：优先在 Web 控制台「历史版本」一键回滚，无需重启容器。
- **应用代码缺陷（数据库结构兼容）**：停新容器，切回上一镜像标签重启即可。
- **迁移不兼容或数据损坏**：停写并**保留原故障卷**；创建干净新卷，挂载原 `secrets/master.key` 和升级前旧镜像，使用 `modora restore <pre-upgrade>.enc --decrypt --force` 恢复备份，核对 `modora verify` 的记录数与 `active_releases` 哈希后切回流量。

## 7. 常见运维故障排查

| 现象 | 常见原因 | 处理方式 |
|---|---|---|
| 启动报 `master encryption key does not match database` | `secrets/master.key` 被替换、为空或指向错误文件 | **切勿删除数据卷或重新生成密钥**；恢复与该数据库匹配的原始 `master.key` |
| `GET /readyz` 返回 `503` | 数据库未迁移、卷只读或密钥校验失败 | 查看 `/readyz` 返回的 `checks.database`、`checks.migrations`、`checks.key`，针对性执行 `modora migrate` 或核对密钥/权限 |
| 反向代理后登录成功但刷新又跳回登录页 | 浏览器通过明文 HTTP 访问却携带了 `X-Forwarded-Proto: https`（导致服务端下发 `Secure` Cookie 后浏览器不回传），或代理未透传正确 `Host` 触发同源校验失败 | 确认使用真实 HTTPS 访问、反向代理正确透传 `Host` 与 `X-Forwarded-Proto: https`，且避免在明文 HTTP 下伪造 HTTPS 协议头 |
| 容器提示无法打开 `/data/modora.db` 或密钥 | 宿主机挂载目录/密钥文件权限与 UID `10001` 不匹配 | 调整挂载卷属主为 `10001:10001`，并确保密钥文件对容器用户可读（如 `0644` 在仅宿主机 root 可进目录，或属组 `10001` 设为 `0640`） |
| `modora admin init` 报 `administrator already initialized` | 数据库中已存在管理员账号 | 该命令仅用于首次初始化；若确需重置，请先备份数据库再操作 |

## 8. MCP 与 iPhone 真机验收

- AI Agent（MCP HTTP / Stdio）完整配置方法与工具清单见 [`../docs/api-and-mcp.md`](../docs/api-and-mcp.md)。
- 迁移现有原生 Surge 模块前，请使用独立测试订阅按 [`../DEVELOPMENT.md`](../DEVELOPMENT.md) 第 11 节逐项完成 iPhone Surge 真机验收清单。
