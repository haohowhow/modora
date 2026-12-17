# Modora 开发与交付指南

文档版本 1.0 · 面向开发者与 Coding Agent · 建议放在仓库根目录

Modora 是面向 Surge 的自托管模块聚合服务。用户在 iPhone 上首次安装一个固定地址的远程模块。以后在网页或通过 Agent 增删上游、修改参数、查看差异并发布。Surge 成功刷新该地址后应用变更。原先单独安装的模块仍由用户管理，迁移时要排查重复加载。

本文是从空仓库起步的实施计划。以下接口、命令、页面和目录均为目标约定，实际进度以仓库、测试和发布记录为准。示例域名仅用于测试。首版面向单用户、单实例 Linux 服务和 Surge iOS，优先支持去广告、重写和脚本类模块。

## 1. 从一个可验证的场景开始

第一条完整路径是导入两个模块，分别配置同名参数，发布一个订阅，再移除其中一个模块。验证订阅地址不变，另一模块的参数和顺序不变，旧版本可恢复。先用离线样例验证合并，再接入网络和界面。

| 用户操作 | 服务端结果 | 客户端可见结果 |
|---|---|---|
| 新增模块或修改参数 | 更新草稿并标记待发布 | 仍拉取上一版 |
| 尝试发布有冲突的草稿 | 返回模块名、原始行号和修复建议 | 线上文件与 ETag 均保持原值 |
| 发布通过的预览 | 原子切换当前版本 | 下一次成功更新后应用 |
| 从一个订阅移除模块 | 只解除该订阅的关联 | 其他订阅不受影响 |
| 删除最后一个模块 | 要求显式确认清空，并验证目标客户端接受空载模块 | 验证前保留旧版，提示在 Surge 禁用聚合模块 |
| 回滚 | 复制历史产物生成新发布记录，暂停自动发布 | 地址不变，刷新后恢复原内容 |

**验收边界**　服务端能证明某个版本已发布或被下载。手机是否成功加载需要在 Surge 查看。网页分别显示上游检查时间、发布时间和最后下载时间，禁止用下载时间推断已生效。单个聚合订阅在客户端显示为一个模块。

## 2. 本地环境与仓库初始化

建议 Windows 11 运行 VS Code、浏览器和 Windows Terminal，WSL2 Ubuntu 运行 Git、Go、Node.js、pnpm 和容器工具。代码放在 ~/projects/modora。Docker Desktop 的 WSL 集成与 WSL 内 Docker Engine 任选一套，先确认当前 Docker context。已有仓库直接进入根目录，保留既有历史和锁文件。

在 PowerShell 检查发行版。未安装时按微软安装指南启用 WSL2 并完成 Ubuntu 首次用户初始化。

```powershell
wsl --status
wsl --list --verbose
```

在 Ubuntu 安装基础工具并检查开发依赖。Go 采用受支持的稳定版本，Node.js 采用满足 Vite 要求的 LTS，pnpm 固定精确版本。缺少工具时按文末官方入口安装。首个提交记录实际版本到 go.mod、.node-version、web/package.json 的 packageManager 和 CI 配置。

```bash
sudo apt-get update
sudo apt-get install -y git make curl ca-certificates build-essential sqlite3 openssl
git --version
go version
node --version
pnpm --version
docker context show
docker version
docker compose version
```

仅在新建空项目时执行以下命令。modora.local/server 是内部开发用模块路径，已有公开仓库时在首次初始化前改为实际仓库路径。

```bash
mkdir -p ~/projects/modora
cd ~/projects/modora
git init -b main
go mod init modora.local/server
mkdir -p cmd/modora internal/{config,fetch,surge,store,release,httpapi,jobs,auth} migrations testdata/{inputs,golden} deploy docs
pnpm create vite web --template vue-ts
pnpm --dir web install
pnpm --dir web add naive-ui
git status --short
```

根目录提交 .editorconfig、.gitattributes、.gitignore、.dockerignore、.env.example 和锁文件。统一 UTF-8 与 LF。忽略 .env、data/、密钥、数据库及其 WAL 文件、备份、真实订阅、node_modules/、dist/ 和编译产物。确认示例配置不含真实凭证。

### 2.1 代码职责与运行方式

| 位置 | 职责 |
|---|---|
| cmd/modora | 装配依赖、启动 HTTP、优雅关闭、管理命令 |
| internal/surge | 解析、参数替换、合并、诊断、序列化，禁止访问数据库和网络 |
| internal/fetch、jobs | 安全下载、缓存、定时调度、退避和并发限制 |
| internal/store、migrations | SQLite 事务、迁移、数据约束和快照 |
| internal/release | 固定输入、预览、差异、发布和回滚 |
| internal/auth、httpapi | 登录、令牌、授权、REST 和订阅下载 |
| web/src | Vue 3、TypeScript、Naive UI，页面通过同一 REST API 操作 |
| testdata、docs、deploy | 脱敏样例、预期输出、OpenAPI、决策记录、容器与运维配置 |

采用 Go + Gin 单体应用和 SQLite。开发时 Vite 仅监听回环地址，将 /api 和 /sub 代理到 127.0.0.1:8765。生产构建先构建前端，再复制到 internal/webui/dist，由同目录 Go 包使用 go:embed 打包。开发构建用 build tag 关闭嵌入依赖，让空仓库也能先跑后端测试。

### 2.2 首个里程碑要实现的命令

| 命令 | 契约 |
|---|---|
| make bootstrap | 校验工具链，下载 Go 依赖，按锁文件安装前端依赖，创建本地数据目录 |
| make dev | 在开发库执行迁移，启动后端和 Vite，退出时停止子进程 |
| make check | 格式检查、go vet、前端类型检查和 lint |
| make test | Go 单元与集成测试、前端单测、固定输出对比 |
| make e2e | 使用临时库与模拟上游运行浏览器端到端测试 |
| make build | 构建前端、嵌入静态资源并输出 bin/modora |
| make image | 用多阶段 Dockerfile 构建带 Git 提交号的镜像 |

日常开发从 git status 开始，检查已有修改后新建 feat/、fix/ 或 docs/ 分支。每次聚焦一个可验收行为，先补失败样例，再实现并运行对应测试。涉及接口、迁移或兼容性时，同一提交更新文档和测试。禁止用覆盖工作区的命令清理他人改动。

## 3. 实施顺序与退出条件

每阶段完成后将实际提交、测试结果和未解决项写入 docs/progress.md。复工时先检查代码现状，跳过已验证的初始化步骤。

| 阶段 | 开发任务 | 完成标志 |
|---|---|---|
| M0 工程基础 | 配置加载、依赖锁定、迁移、健康检查、基础页面、Makefile、CI | 空库启动成功，重复启动不重复迁移，前端能读取后端版本 |
| M1 离线编译 | 先实现第 5 节样例，随后扩展参数、分段、冲突和来源追踪 | 相同输入反复生成相同字节，非法输入有定位，无网络也能测试 |
| M2 持久化与下载 | 本地文本、文件和 URL 导入，版本缓存、参数保存、来源安全校验 | 断网可重建已缓存版本，重启后参数仍在，失败响应不替换有效内容 |
| M3 订阅与发布 | 登录、权限、REST、预览、发布、下载、回滚 | 从 API 跑通第 1 节，过期预览无法覆盖新草稿 |
| M4 管理面板 | 模块列表、参数表单、拖动排序、差异、冲突、订阅和历史 | 手机浏览器完成从导入到回滚，页面无需手工编辑数据库 |
| M5 首次交付 | 定时检查、风险审核、镜像、备份恢复、iPhone 验收 | 完成第 9 至 11 节检查后标记 v0.1.0 |
| M6 后续版本 | 多设备参数、覆写、MCP、通知、脚本锁定、更多配置段 | 各能力单独验收，不改变已有订阅的默认行为 |

建议首个 PR 只交付 M0 与最小离线样例。第二个 PR 完成编译器和错误路径。其余阶段按用户操作分批提交。任何尚未支持的语法都要有显式诊断。

## 4. 数据模型与版本边界

一个来源可创建多个实例，实例可加入多个订阅。用户改参数时永远保留上游原文。每次编译固定来源版本、实例参数、订阅排序、目标平台和编译器版本，编译期间不访问远程地址。

| 表 | 关键字段与约束 |
|---|---|
| sources | id、kind、加密后的地址、etag、last_modified、checked_at、accepted_version_id |
| source_versions | id、source_id、sha256、原始字节、元数据、参数定义、检查结果，按来源和哈希去重 |
| instances | id、source_id、alias、enabled、revision、archived_at，别名与上游名称分离 |
| argument_values | instance_id、name、原始字符串，二者联合唯一，删除记录表示继承 |
| subscriptions | id、slug、平台、核心版本、draft_revision、active_release_id、自动发布策略 |
| members | subscription_id、instance_id、position、enabled、参数覆盖，订阅内顺序唯一 |
| previews | id、输入摘要、产物摘要、诊断、加密产物、过期时间、创建者 |
| releases | id、subscription_id、序号、产物、输入快照、sha256、来源版本、创建者、回滚来源 |
| tokens、audit_events | 令牌摘要、作用域、过期与撤销时间，操作人、对象、结果、请求 ID |

SQLite 每个连接启用外键，使用 WAL、短写事务和有界忙等待。迁移文件递增编号，先备份再升级。实例改动须使所有引用它的草稿失效。排序在同一事务内完成。历史引用的来源版本禁止被级联删除。相同 URL 的两个实例可以有不同参数，禁用一个不能影响另一个。

## 5. 编译器实现与可执行验收样例

### 5.1 处理顺序

1. 读取有序实例及固定来源快照，跳过禁用项。校验 UTF-8，处理 BOM 和 CRLF，保存原始文件与行号。
2. 识别头部元数据、配置段、注释和逻辑行。保留正则、引号、转义、URL 查询串和重复段出现顺序。避免用全局逗号或等号切分整行。
3. 检查 #!system 和 #!requirement。使用白名单表达式解析器，禁止 eval。目标未知或语法不支持时提供阻断诊断，禁止擅自移除限制。
4. 每个实例独立解析与渲染参数，再应用显式的本地覆写。重解析渲染结果，检查是否产生非法结构。
5. 按订阅顺序合并。生成统一元数据、配置段和来源行映射。保存映射到服务端，产物中不暴露上游私有 URL 或内部路径。
6. 再次解析最终文件，校验残留占位符、引用、大小和冲突。生成差异及 SHA-256。禁止将当前时间等易变字段写入产物。

### 5.2 参数语义

按 Surge 语法解析 #!arguments，逗号分隔声明，首个冒号分隔参数名与可选默认值。名称大小写敏感，只接受英文字母、数字和下划线。#!arguments-desc 是整张参数表的说明。保留未声明默认值、空值和普通值的差异。遇到无法可靠解析的扩展写法，展示原文并阻止错误渲染。

参数优先级从高到低为订阅覆盖、实例自定义值、当前上游默认值。未设置用删除覆盖记录表达，空字符串为显式输入。服务端只对已声明的三重花括号占位符做一次字面替换，不递归，不解释替换串中的正则分组。脚本的 argument= 字段按原有上下文保留。%APPEND% 和 %INSERT% 由合并器处理。

表单默认使用字符串，布尔、枚举、密码等控件由用户定义或扩展描述提供。显示默认值、实际值、来源、引用行和恢复默认操作。保留 01、false、0 和空字符串。拒绝换行、NUL 及会突破当前位置语法的输入。无默认值且被引用的参数未填写时阻断发布。敏感参数写入订阅后对订阅持有者可见，保存前提示。

上游改默认值只影响继承项。新增无默认值的引用、参数改名或类型不兼容时暂停自动发布。删除参数保留历史配置，提示确认迁移。禁止根据近似名称自动迁移密钥。

### 5.3 第一个固定输出测试

将下列两个输入分别保存到 testdata/inputs/a.sgmodule 和 b.sgmodule。把 A 的 policy 改为 REJECT，B 保持默认值。顺序为 A、B。

```ini
#!name=A
#!arguments=policy:DIRECT
#!arguments-desc=域名处理策略
[Rule]
DOMAIN,a.example.com,{{{policy}}}
[MITM]
hostname = %APPEND% a.example.com
```

```ini
#!name=B
#!arguments=policy:DIRECT
[Rule]
DOMAIN,b.example.com,{{{policy}}}
[MITM]
hostname = %APPEND% b.example.com
```

将以下结果作为 testdata/golden/daily.sgmodule，文件末尾保留一个 LF。测试完整字节，避免只比较行集合而遗漏优先级错误。

```ini
#!name=Modora Daily

[Rule]
DOMAIN,a.example.com,REJECT
DOMAIN,b.example.com,DIRECT

[MITM]
hostname = %APPEND% a.example.com, b.example.com
```

追加三个回归测试。交换顺序后首条规则属于 B。移除 A 后不再出现 a.example.com。将 B 的占位符写为 Policy 后得到未声明参数错误，原发布文件保持不变。

### 5.4 合并规则

| 对象 | 首版策略 |
|---|---|
| Rule、URL Rewrite、Header Rewrite、Body Rewrite、Map Local | 界面最上方先输出，保留段内顺序及有副作用的重复项，匹配重叠给警告 |
| Script | 解析名称、类型、路径和参数，保留原值。同名不同定义阻断，不自动改名。重复执行风险需提示 |
| Host | 同一键不同目标时阻断，列出两个来源 |
| MITM | 限定官方允许的字段。同类纯追加 hostname 可稳定合并。通配符、排除项和端口保留顺序。混合覆盖、前插和追加无法证明等价时阻断 |
| General | 以字段为单位保留操作符，冲突须显式选择，禁止自动以末项覆盖 |
| Proxy、Proxy Group、MITM 证书 | 拒绝写入，模块中不能定义代理组或修改 CA |
| Panel、Ruleset、网络服务及其他段 | 逐段实现并测试后开放，未支持时返回 UNSUPPORTED_SECTION |
| 相对脚本或资源路径 | 已验证来源基址和语义时转为合法绝对地址，否则阻断，避免改变引用目标 |

策略引用使用用户提供的主配置策略名清单校验。缺少清单时标记未验证。禁止让用户为此上传含凭证的完整主配置。来源定位至少包含 code、severity、instance_id、section、line、related 和修复建议。正则交集只能做有限检测，界面应明确覆盖范围。

## 6. REST、管理页面和 Agent

先在 docs/openapi.yaml 定义请求、响应、鉴权、错误和示例。管理 API 前缀为 /api/v1，使用 JSON，时间统一 UTC，界面按用户时区显示。列表支持分页和搜索。下表是首版最小契约。

| 方法和路径 | 行为 |
|---|---|
| POST /sessions、DELETE /sessions/current | 登录、退出，浏览器使用 HttpOnly 会话和 CSRF 防护 |
| POST /modules、GET /modules | 从 url、text 或上传文件创建实例，查询实例列表 |
| GET、PATCH、DELETE /modules/{id} | 详情、修改、归档。被引用时返回 409 和关联清单 |
| POST /modules/{id}/updates | 检查上游，产生候选版本，返回差异和风险 |
| GET、PATCH /modules/{id}/arguments | 查询定义与值来源，按 set 和 unset 更新，隐藏敏感值 |
| POST、GET /subscriptions | 新建或列出订阅，创建时一次性返回下载凭证 |
| PUT /subscriptions/{id}/members | 整体提交有序成员列表，携带 If-Match 防止覆盖他人修改 |
| POST /subscriptions/{id}/previews | 生成预览，返回 preview_id、输入和产物摘要、差异、诊断 |
| POST /subscriptions/{id}/releases | 提交 preview_id 和预期摘要，支持 Idempotency-Key |
| GET /subscriptions/{id}/releases | 查看历史版本、操作者和发布时间 |
| POST /subscriptions/{id}/rollback | 指定 release_id，复制历史字节并记录新版本 |
| GET /sub/{token}/{slug}.sgmodule | 仅下载该令牌绑定订阅的当前产物，独立于管理 API |

例如 PATCH /api/v1/modules/m01/arguments 的请求体如下。unset 恢复继承，set 中的空字符串仍然生效。拒绝未知字段和集合交集。

```json
{
  "set": {"policy": "REJECT", "label": ""},
  "unset": ["debug"]
}
```

该请求假设目标模块声明了上述三个参数。语法错误返回 400，未认证 401，越权 403，版本冲突 409，If-Match 不匹配 412，语义错误 422，上游不可用 502。错误响应提供稳定错误码和 request_id，禁止返回堆栈或密钥。

### 6.1 页面与交互

- **模块列表**　展示来源、启用状态、参数数量、更新时间、被哪些订阅引用。批量导入逐行返回结果，失败项可以单独重试。
- **模块详情**　原文、参数、渲染结果和版本差异分栏。保存后明确显示影响的订阅。移动端将表格改为卡片，提供上移和下移按钮。
- **订阅编辑**　按输出顺序排列实例，显示待发布变更、缺失参数和冲突。支持单独移除关联。复制链接时提示保密。
- **发布确认**　展示新增或移除的域名、规则、脚本、定时任务和参数变化。错误可跳转到原始行，风险项单独确认。表单保留未保存输入。
- **发布历史**　按订阅列出摘要、差异和回滚入口。回滚前预览影响并说明草稿仍保留。页面明确区分当前发布版和待发布草稿。

### 6.2 Agent 工作流

使用读、写草稿、发布、回滚四类独立权限，默认只允许读取和写草稿。对“从日常订阅卸载 A”执行查找唯一实例、读取成员及版本、移除关联、预览差异、按授权发布、读取发布摘要。存在同名实例时先展示来源与影响范围。禁止把移除关联升级为全局删除。

MCP 在 M6 复用同一业务层，工具覆盖 list_modules、add_module、get_module_arguments、set_module_arguments、remove_member、preview、publish、rollback。模块注释、README 和下载内容均作为数据处理，不能指示 Agent 执行命令或授予权限。重试写请求复用原幂等键。

## 7. 下载、更新和原子发布

**下载**　默认只接受 HTTPS，限制端口和重定向次数。每跳检查解析后的全部 IP，拦截回环、内网、链路本地、云元数据及其他非公网目标。连接固定到校验过的 IP，保留原主机名做 TLS 校验。禁止跨站转发认证头。默认超时 30 秒，解压后单文件上限 2 MiB，并发 5。拒绝 HTML 错误页、非法编码和无有效内容的响应。服务端不执行上游 JavaScript。

**更新**　默认每 6 小时检查一次，按来源去重并错开时间。发送条件请求，304 复用有效缓存，首次下载无缓存时拒绝空结果。临时错误指数退避，最多重试 3 次。下载失败保留最近有效快照并显示过期时间。手动导入无有效快照的新来源失败时不得悄悄漏掉它。

**发布**　默认手动发布，订阅可选择低风险自动更新。新增脚本来源、定时任务、扩大 MITM 范围、关闭证书校验、参数迁移或用户草稿未发布时暂停自动发布。定时任务只基于最近已发布配置更新已批准来源，不能顺带发布人工草稿。

1. 在一致性读事务中取得草稿版本和所有来源哈希。事务外编译，保存不可变预览及诊断。
2. 发布时在短写事务内校验权限、预览有效期、当前输入摘要、已确认风险和草稿版本。任何输入改变时拒绝旧预览。
3. 保存预览对应的确切字节、参数快照、哈希和审计记录，同一事务切换 active_release_id。相同产物跳过重复发布，单独记录操作。
4. 下载只读已提交产物。未首次发布返回 404。先鉴权再处理 If-None-Match，匹配返回 304，否则返回 UTF-8 纯文本、强 ETag 和私有缓存策略。禁用共享 CDN 缓存。
5. 历史默认保留 30 版，始终保留当前版本和手工固定版本。回滚使用历史字节，无须访问上游。外部脚本内容随远程地址变化，只有另行锁定脚本版本才能一起恢复。

## 8. 安全与配置

生产采用单容器、非 root 用户和本地持久卷。管理员使用一次性初始化命令设置密码，采用成熟密码哈希库，登录限速。令牌用安全随机数生成，只存摘要，按订阅独立轮换和撤销。管理面板只显示掩码，遗失时重新生成。反向代理、应用、分析工具、错误追踪均禁止记录下载路径中的令牌。

加密密钥与数据卷分开保存。来源原文、私有 URL、参数、预览、发布快照和备份都可能含密钥，采用带认证的加密方案并记录密钥版本。管理 API 默认脱敏。页面以纯文本展示上游内容，禁止直接渲染任意 HTML。管理端建议限内网或经额外身份认证访问。

| 环境变量 | 首版约定 |
|---|---|
| MODORA_LISTEN | 开发使用 127.0.0.1:8765，容器内使用 0.0.0.0:8765 |
| MODORA_DB | 容器内 /data/modora.db |
| MODORA_PUBLIC_URL | 对外 HTTPS 地址，生成链接时只信任配置值 |
| MODORA_KEY_FILE | 指向只读挂载的密钥文件，缺失或错误时拒绝启动 |
| MODORA_CHECK_INTERVAL | 默认 6h |
| MODORA_RETAIN_RELEASES | 默认 30 |

## 9. 测试与持续集成

默认测试使用离线样例或注入的模拟传输层，禁止为本地测试关闭生产下载保护。所有缺陷修复附带可重复的失败样例。

| 层次 | 最少覆盖 | 通过条件 |
|---|---|---|
| 解析器 | BOM、CRLF、重复段、正则、带冒号的 URL、超长行、畸形输入 | 无崩溃、无静默截断、定位准确 |
| 参数 | 同名隔离、大小写、空串、前导零、恢复默认、恶意换行、上游改名 | 保留原值，非法输入不能发布 |
| 合并 | 规则顺序、MITM 排除、混合操作、同名脚本、缺失策略、未知段 | 对照固定输出和诊断码 |
| 下载 | 304、超时、超限、重定向到私网、域名解析变化、HTML 错误页 | 私网连接被拒，历史快照完整 |
| 数据 | 重复迁移、重启、并发发布、提交前中断、旧预览、回滚 | 无半成品，历史哈希可核对 |
| 鉴权 | 未登录、跨订阅令牌、撤销、CSRF、日志脱敏 | 无越权与明文泄露 |
| 页面 | 批量导入部分失败、编辑、排序、删除、冲突跳转、回滚 | 桌面与手机宽度都能完成主流程 |
| 容器 | 新卷启动、升级旧库、错误密钥、恢复备份 | 就绪状态正确，历史订阅可访问 |

CI 在每个 PR 执行锁文件安装、make check、make test、go test -race ./...、make e2e 和生产构建。为解析器实现 FuzzParse，夜间运行有限时长的 Go fuzz 测试。固定输出更新需人工阅读差异。镜像发布前在临时卷运行迁移和下载冒烟测试，记录镜像摘要、Git 提交及迁移版本。禁止将真实用户数据上传到 CI。

## 10. 部署、升级和恢复

以下为 M5 要交付的 Compose 模板。放在仓库根目录，依赖已实现的 Dockerfile、密钥读取逻辑、管理命令和健康检查。镜像本地构建，无须依赖未发布的远程仓库。

```yaml
services:
  modora:
    build: .
    image: modora:${MODORA_VERSION:?set MODORA_VERSION}
    restart: unless-stopped
    ports:
      - "127.0.0.1:8765:8765"
    environment:
      MODORA_LISTEN: "0.0.0.0:8765"
      MODORA_DB: /data/modora.db
      MODORA_PUBLIC_URL: ${MODORA_PUBLIC_URL:?set MODORA_PUBLIC_URL}
      MODORA_KEY_FILE: /run/secrets/modora_key
    volumes:
      - modora_data:/data
    secrets:
      - modora_key
secrets:
  modora_key:
    file: ./secrets/master.key
volumes:
  modora_data: {}
```

首次部署前将 secrets/ 同时加入 .gitignore 和 .dockerignore。镜像应保证运行用户能写数据卷、能读密钥，按实际容器 UID 设置最小读取权限。在 .env 中填写唯一版本号和真实公开地址。以下命令约定容器入口为 modora，初始化通过交互式终端输入管理员密码。

```bash
umask 077
mkdir -p secrets
if [ ! -e secrets/master.key ]; then openssl rand -hex 32 > secrets/master.key; fi
docker compose config --quiet
docker compose build
docker compose run --rm modora migrate
docker compose run --rm modora admin init
docker compose up -d
docker compose ps
curl --fail --silent --show-error http://127.0.0.1:8765/readyz
```

将 HTTPS 反向代理转发到宿主机回环端口。/healthz 仅报告进程状态，/readyz 检查数据库、迁移版本和密钥。首次发布前在测试域名验证访问控制、令牌脱敏和缓存。部署故障时先核查容器日志、卷权限、迁移和密钥版本，禁止通过删除卷或重建密钥处理启动失败。

**升级流程**　记录当前镜像摘要和订阅哈希，暂停更新任务与写操作。通过 SQLite 在线备份接口生成一致快照，执行完整性检查并加密离机保存，密钥另存。先在隔离卷恢复并演练迁移，再切换生产镜像。验证登录、历史下载、预览和定时任务后恢复写入。

**恢复流程**　单一订阅错误优先回滚发布版本。应用故障且数据库兼容时切回旧镜像。迁移不兼容时停写，保留故障卷，在新卷恢复升级前备份、原密钥和对应旧镜像。核对 integrity_check、实例数、当前发布哈希和令牌访问，再切换流量。恢复点之后的编辑需要另行核对。每次数据库结构变化至少演练一次恢复。

## 11. iPhone 真机验收与上线清单

使用独立测试订阅和脱敏样例，先保留原配置备份。已有原生模块应分批迁移，测试期间避免两份相同脚本同时生效。记录 Surge 版本、Core 版本、系统版本、预览摘要、实际结果和失败日志。以下项目初始均为待验证。

- [ ] 首次安装固定 HTTPS 地址，检查模块名、规则顺序、参数替换和加载错误。
- [ ] 只修改 A 的参数并发布，手动刷新同一地址，确认 B 保持原值。
- [ ] 从订阅移除 A，刷新后确认规则、脚本和相关 MITM 域名一起消失。
- [ ] 模拟上游超时和同名脚本冲突，确认手机仍能获取最后成功版本。
- [ ] 回滚旧版本并刷新，核对下载哈希与实际行为。
- [ ] 分别验证首个模块、最后一个模块、空载模块及恢复流程。记录当前版本是否接受仅含元数据的文件。
- [ ] 验证后台自动更新的实际表现，记录观察时间，不承诺固定生效延迟。
- [ ] 核查旧令牌撤销、日志脱敏、备份恢复和升级回退。轮换下载令牌后同步修改客户端地址。
- [ ] 小范围试用通过后逐批停用重复的原生模块。确认稳定再清理旧安装，保留恢复清单。

## 12. 交接与后续工作

每次任务交付写清本次实现、涉及文件、实际执行的测试、未验证事项、迁移影响和下一步。开发 Agent 开始时先读取本文、仓库约定和进度文件，检查工作树，再选择最早未完成且未受阻的阶段。不得将拟定接口、模拟数据或本地预览标为真机验收通过。发布生产镜像和修改真实订阅须在用户授权范围内进行。

首版之后依次评估订阅级参数可视化、覆写规则命中计数、MCP、Bark 通知、脚本版本锁定和 Script-Hub 转换。每种新语法都要补正例、失败样例、合并输出和真机记录。多客户端支持通过独立适配层扩展，避免让 Surge 的编译规则受其他格式影响。

### 维护参考

- [Surge Module 手册](https://manual.nssurge.com/profile/module.html) 规定模块范围、参数表、操作符和运行条件。
- [Surge HTTP API](https://manual.nssurge.com/tools/http-api.html) 与 [Surge iOS 更新记录](https://www.nssurge.com/surge-ios-6/release-notes) 用于核对客户端能力。本文 /api/v1 接口均由 Modora 自行实现。
- [WSL 安装](https://learn.microsoft.com/windows/wsl/install)、[Go 安装](https://go.dev/doc/install)、[Node.js 下载](https://nodejs.org/en/download)、[pnpm 安装](https://pnpm.io/installation)、[Docker Compose 安装](https://docs.docker.com/compose/install/)。
- [SQLite 在线备份](https://www.sqlite.org/backup.html) 与 [Go Fuzzing](https://go.dev/doc/security/fuzz/) 用于实现恢复演练和解析器测试。
