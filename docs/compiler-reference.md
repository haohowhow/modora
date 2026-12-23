# Surge `.sgmodule` 编译器参考手册

Modora 的编译器位于 `internal/surge` 包，遵循**纯函数、零网络 I/O、零数据库 I/O**的设计约束。相同输入必定生成字节级完全一致的产物，不写入当前时间等易变字段；输出上限为 **2 MiB**（`MaxOutputBytes = 2 * 1024 * 1024`），文件末尾保留单一 LF（`\n`）。

## 1. 六阶段编译管线

1. **规范化与读取**：跳过已禁用实例，移除 UTF-8 BOM 并统一换行符为 LF，记录原始文件行号。
2. **结构解析**：识别头部元数据（`#!name`、`#!desc`、`#!arguments`、`#!arguments-desc`、`#!system`、`#!requirement`）、配置段标题、注释与逻辑行。感知引号与花括号，避免用全局逗号/等号误切分正则或 URL 查询串。
3. **兼容性校验**：使用白名单检查 `#!system`，使用递归下降解析器求值 `#!requirement`（禁用 `eval`）。
4. **参数替换与防注入校验**：对每个实例独立执行单次非递归 `{{{name}}}` 字面替换，拒绝换行与 NUL 字符；重解析渲染结果，确保未改变行数结构或注入新的元数据/配置段标题。
5. **合并、本地覆写与脚本锁定**：按订阅成员顺序合并 11 个支持的配置段；如有已锁定脚本，改写对应 `script-path` 为签名快照 URL；执行订阅级本地覆写（`applyOverrides`）并记录 `OverrideHits`。
6. **最终组装与复检**：按固定配置段顺序序列化产物，生成 `SourceMap`（输出行 ↔ 来源模块与原始行号），扫描残留占位符、校验 2 MiB 上限并计算 SHA-256。

## 2. 支持、禁止与未支持的配置段

### 2.1 支持的配置段（固定输出顺序）

| 输出顺序 | 配置段 | 合并与冲突语义 |
|---|---|---|
| 1 | `[General]` | 按键检测冲突（大小写不敏感）；支持 `%APPEND%` / `%INSERT%` 列表合并去重，混用操作符或标量取值不同阻断（`GENERAL_CONFLICT`），相同标量去重保留首条。 |
| 2 | `[Rule]` | 按成员顺序保留全部规则与优先级；提取策略名（含 `RULE-SET` / `DOMAIN-SET`），匹配条件重复发 `MATCH_OVERLAP` 警告。 |
| 3 | `[URL Rewrite]` | 按顺序保留，匹配条件重复发 `MATCH_OVERLAP` 警告。 |
| 4 | `[Header Rewrite]` | 按顺序保留，匹配条件重复发 `MATCH_OVERLAP` 警告。 |
| 5 | `[Body Rewrite]` | 按顺序保留，匹配条件重复发 `MATCH_OVERLAP` 警告。 |
| 6 | `[Map Local]` | 按顺序保留；相对 `data-file` 路径在具备来源基址时转为绝对 HTTPS 地址，否则报 `RELATIVE_PATH_UNRESOLVED`。 |
| 7 | `[Host]` | 按键检测冲突（大小写不敏感）；同名键目标不同阻断（`HOST_CONFLICT`），相同去重。 |
| 8 | `[Script]` | 同名脚本定义不同阻断（`DUPLICATE_SCRIPT`）；相同脚本路径且类型/匹配重叠发 `DUPLICATE_SCRIPT_EXECUTION` 警告；相对 `script-path` 无基址报 `RELATIVE_PATH_UNRESOLVED`；已锁定脚本重写为 `/sub-asset/<token>/<sha256>.js`。 |
| 9 | `[MITM]` | 仅允许白名单字段：`hostname`、`h2`、`tcp-connection`、`skip-server-cert-verify`、`alpn`、`force-sni`、`enable`。禁止 `ca-p12`、`ca-passphrase`（`MITM_FORBIDDEN_FIELD`），其余字段报 `MITM_UNSUPPORTED_FIELD`。`hostname` 纯 `%APPEND%` 或纯 `%INSERT%` 可去重合并；混用 `%APPEND%`、`%INSERT%` 或直接覆写且不一致时阻断（`MITM_MIXED_OPERATOR`）。开启 `skip-server-cert-verify` 触发风险 `DISABLE_CERT_VERIFY`。 |
| 10 | `[Panel]` | 按面板名（大小写不敏感）检测冲突；定义不同阻断（`PANEL_CONFLICT`），相同去重。 |
| 11 | `[SSID Setting]` | 解析含引号与空格的 SSID 键；同一 SSID 配置不同阻断（`SSID_SETTING_CONFLICT`），相同去重。 |

### 2.2 禁止与未支持的配置段

- **明确禁止**：`[Proxy]`、`[Proxy Group]` — 返回阻断诊断 `FORBIDDEN_SECTION`（代理节点和策略组应在 Surge 主配置中管理）。
- **其他未支持配置段**：如模块包含上述 11 个配置段之外的段名 — 返回阻断诊断 `UNSUPPORTED_SECTION`。

## 3. 参数系统（`#!arguments` 与 `{{{name}}}`）

- **声明语法**：`#!arguments=key1:default1,key2:default2,requiredKey`。按顶层逗号分隔（感知引号与花括号），首个冒号分隔参数名与默认值。参数名大小写敏感，支持英文字母、数字、下划线、点号（如 `Feed.AD`）、连字符（如 `log-level`）、Unicode 字符（如中文）及内部空格，但不能为空或包含 `{`、`}`、`,`、`:`、引号、`\`、`=` 或控制字符；语法非法记录为 `INVALID_ARG_DECL`。
- **说明字段**：`#!arguments-desc=...` 作为整张参数表的说明展示。
- **三级优先级**（高 → 低）：
  1. 订阅级成员参数覆盖
  2. 模块实例自定义值
  3. 当前上游声明的默认值
- **空值与未设置**：删除覆盖（`unset`）表示恢复继承；显式传入 `""`（空字符串）表示生效的空值。
- **替换与安全规则**：
  - 仅对已声明的 `{{{name}}}` 执行**单次字面替换**，不递归、不解释正则分组。
  - 参数值禁止包含 `\r`、`\n` 或 `\x00`（否则报 `INVALID_ARG_VALUE`）。
  - 渲染后若行数变化或生成了元数据指令/配置段标题，阻断并报 `RENDER_STRUCTURE_INVALID`。
  - 未声明的占位符报 `UNDECLARED_ARG`；无默认值且未填写的被引参数报 `MISSING_REQUIRED_ARG`。

## 4. `#!system` 与 `#!requirement` 表达式

### 4.1 `#!system`

- 仅接受逗号分隔的白名单平台标识：`ios`、`macos`、`tvos`。
- 含未知标识报 `UNSUPPORTED_SYSTEM`；目标订阅平台未知报 `SYSTEM_UNKNOWN`；目标平台不在声明列表中报 `SYSTEM_INCOMPATIBLE`。

### 4.2 `#!requirement`

采用手写词法分析器与递归下降解析器求值（严禁 `eval`）：

- **允许的标识**：`CORE_VERSION`、`SYSTEM`
- **逻辑运算符**：`&&`、`||`、`!` 以及括号 `(` `)`
- **比较运算符**：`==`、`!=`、`>=`、`<=`、`>`、`<`（不支持单个 `=`、单个 `&` 或单个 `|`）
- **字面量**：单词/版本号或单双引号字符串

示例：

```ini
#!requirement=CORE_VERSION >= 2200 && SYSTEM == "ios"
#!requirement=(SYSTEM == "ios" || SYSTEM == "macos") && CORE_VERSION >= 2000
```

语法无法解析或包含未知标识符时返回 `UNSUPPORTED_REQUIREMENT`；条件不满足当前订阅的平台或核心版本时返回 `REQUIREMENT_UNMET`。

## 5. 本地覆写规则（`OverrideRule`）

在所有模块合并完成后按数组顺序执行（定义于 `internal/surge/m6.go`）：

| 字段 | 必填 | 取值与说明 |
|---|---|---|
| `id` | 是 | 覆写规则唯一标识 |
| `enabled` | 是 | 布尔值，关闭时跳过 |
| `section` | 是 | 目标配置段（仅允许 11 个支持的配置段；`[Proxy]`/`[Proxy Group]` 返回 `OVERRIDE_FORBIDDEN`） |
| `action` | 是 | `append`（追加）、`remove`（删除）、`replace`（替换） |
| `matchType` | `remove`/`replace` 必填 | `exact`（精确）、`contains`（包含）、`regex`（Go 正则） |
| `match` | `remove`/`replace` 必填 | 匹配条件字符串 |
| `value` | `append` 必填 | 新行内容（禁止 `\r`/`\n`/`\x00`、`#!`、`[Section]` 标题，以及 MITM 中的 `ca-p12`/`ca-passphrase`） |
| `comment` | 否 | 备注说明，便于在预览命中统计中识别 |

- 对 `[MITM]` 使用 `append` 写入 `hostname = %APPEND% ...` 时，会与现有 `%APPEND%` 列表自动去重合并。
- 每次编译均返回每条规则的命中次数 `OverrideHits`。

## 6. 诊断码与风险码速查表

### 6.1 编译器诊断码（共 31 个）

| 诊断码 | 级别 | 触发原因 | 修复建议 |
|---|---|---|---|
| `INVALID_ARG_DECL` | `error` | `#!arguments` 含非法参数名或未闭合引号/花括号 | 修正参数声明，确保参数名非空且不含 `{}`、`,`、`:`、引号、`\`、`=` 或控制字符 |
| `INVALID_ARG_VALUE` | `error` | 参数值包含 `\r`、`\n` 或 `\x00` | 移除换行和控制字符后重新保存 |
| `UNDECLARED_ARG` | `error` | 占位符 `{{{name}}}` 未在 `#!arguments` 中声明（区分大小写） | 核对拼写与大小写，或暂时禁用该模块 |
| `MISSING_REQUIRED_ARG` | `error` | 被引用的参数无默认值且未填写 | 填写参数值（允许显式空字符串） |
| `UNSUPPORTED_SYSTEM` | `error` | `#!system` 包含非 `ios`/`macos`/`tvos` 的值 | 核对模块 `#!system` 声明 |
| `SYSTEM_UNKNOWN` | `error` | 订阅目标平台为空或未知 | 在订阅设置中选择 `ios`、`macos` 或 `tvos` |
| `SYSTEM_INCOMPATIBLE` | `error` | 目标平台不在模块 `#!system` 列表中 | 从该平台订阅移出该模块 |
| `UNSUPPORTED_REQUIREMENT` | `error` | `#!requirement` 语法错误或使用了非白名单变量/操作符 | 检查表达式是否仅使用 `CORE_VERSION`、`SYSTEM` 及合法运算符 |
| `REQUIREMENT_UNMET` | `error` | 订阅平台或核心版本不满足 `#!requirement` | 调整订阅的核心版本，或移出该模块 |
| `RENDER_STRUCTURE_INVALID` | `error` | 参数替换后改变行数或注入了指令/配置段标题 | 检查参数值是否含有异常内容 |
| `FORBIDDEN_SECTION` | `error` | 模块包含 `[Proxy]` 或 `[Proxy Group]` | 移出该模块；代理和策略组请在主配置管理 |
| `UNSUPPORTED_SECTION` | `error` | 模块包含尚未支持的配置段 | 移出该模块或等待编译器支持 |
| `MITM_FORBIDDEN_FIELD` | `error` | `[MITM]` 含 `ca-p12` 或 `ca-passphrase` | 根证书请在客户端本机管理，移出该模块 |
| `MITM_UNSUPPORTED_FIELD` | `error` | `[MITM]` 含不在允许白名单内的字段 | 确认字段拼写或暂时禁用该模块 |
| `MITM_MIXED_OPERATOR` | `error` | 多个模块混用 `%APPEND%`、`%INSERT%` 或直接覆写 `hostname` 且冲突 | 仅保留使用一致操作符的模块 |
| `MITM_CONFLICT` | `error` | `[MITM]` 非 `hostname` 键（大小写不敏感）存在不同取值 | 关闭或移出其中一个冲突模块 |
| `INVALID_SUBSCRIPTION_NAME` | `error` | 订阅名称包含 `\r`、`\n` 或 `\x00` 控制字符 | 移除换行和控制字符后重新保存 |
| `DUPLICATE_SCRIPT` | `error` | 两个模块定义了同名但内容不同的 `[Script]` | 关闭或移出其中一个冲突模块 |
| `DUPLICATE_SCRIPT_EXECUTION` | `warning` | 相同脚本路径存在类型/匹配重叠的执行定义 | 核对是否会导致重复触发脚本 |
| `RELATIVE_PATH_UNRESOLVED` | `error` | `script-path` 或 `data-file` 为相对路径且无法依据来源基址解析 | 改用绝对 HTTPS 路径，或经 HTTPS URL 来源导入 |
| `HOST_CONFLICT` | `error` | `[Host]` 同一键（大小写不敏感）存在不同目标 | 关闭其中一个冲突模块 |
| `GENERAL_CONFLICT` | `error` | `[General]` 同一键（大小写不敏感）存在不同取值 | 关闭其中一个冲突模块 |
| `PANEL_CONFLICT` | `error` | `[Panel]` 同名面板（大小写不敏感）定义不同 | 关闭其中一个冲突模块 |
| `SSID_SETTING_CONFLICT` | `error` | `[SSID Setting]` 同一 SSID 配置不同 | 关闭其中一个冲突模块 |
| `OVERRIDE_FORBIDDEN` | `error` | 本地覆写尝试操作 `[Proxy]`/`[Proxy Group]` 或修改根证书字段 | 移除违规覆写规则 |
| `OVERRIDE_INVALID` | `error` | 本地覆写参数缺失、正则无效、目标段不支持或含注入字符 | 按规则修正覆写字段 |
| `UNKNOWN_POLICY` | `warning` | `[Rule]` 引用的策略名不在已配置的常用策略名清单中 | 在 **设置 → 常用策略名** 补全策略名，或修改对应参数 |
| `POLICY_LIST_UNVERIFIED` | `info` | 未配置常用策略名清单，跳过策略引用校验 | 建议在 **设置 → 常用策略名** 中维护清单 |
| `MATCH_OVERLAP` | `warning` | `[Rule]` 或重写段中匹配条件与前文重复 | 确认排序优先级是否符合预期（靠上者先命中） |
| `RESIDUAL_PLACEHOLDER` | `error` | 编译后产物仍残留未替换的 `{{{...}}}` 占位符 | 检查参数声明与占位符拼写是否完全一致 |
| `OUTPUT_TOO_LARGE` | `error` | 编译产物超过 2 MiB（`2097152` 字节） | 精简或拆分订阅包含的模块数量 |

### 6.2 编译与无人值守风险码

以下风险码会触发发布前的人工勾选确认，或在无人值守 `safe` 模式下暂停自动发布：

| 风险码 | 来源 | 含义 |
|---|---|---|
| `NEW_SCRIPT` | 无人值守策略评估 & 手动预览 | 上游变更（或相对于当前线上版本）引入了新的脚本来源 |
| `NEW_CRON` | 无人值守策略评估 & 手动预览 | 上游变更（或相对于当前线上版本）引入了新的定时任务（`type=cron`） |
| `EXPAND_MITM` | 无人值守策略评估 & 手动预览 | 上游变更（或相对于当前线上版本）扩大了 `[MITM]` 解密域名范围 |
| `DISABLE_CERT_VERIFY` | 编译器 & 无人值守 | 检测到开启 `skip-server-cert-verify`（含模块或本地覆写） |
| `PARAM_MIGRATION` | 无人值守策略评估 | 上游参数新增必填项、改名或需要迁移确认 |
| `EMPTY_MODULE` | 编译器 & 无人值守 | 编译产物为空或没有启用的模块成员 |
| `SENSITIVE_ARG_IN_ARTIFACT` | 编译器 | 产物中明文写入了被标记为敏感的参数值 |
| `MANUAL_DRAFT_PENDING` | 无人值守运行器 | 订阅存在未发布的人工草稿，已自动暂停自动发布 |

## 7. 最小可复现示例（Golden Fixture）

以下样例来自 [`../testdata/inputs/a.sgmodule`](../testdata/inputs/a.sgmodule)、[`../testdata/inputs/b.sgmodule`](../testdata/inputs/b.sgmodule) 与预期输出 [`../testdata/golden/daily.sgmodule`](../testdata/golden/daily.sgmodule)。

输入顺序为 `A` → `B`，其中将 `A` 的 `policy` 设为 `REJECT`，`B` 保持默认值 `DIRECT`：

```ini
# a.sgmodule
#!name=A
#!arguments=policy:DIRECT
#!arguments-desc=域名处理策略
[Rule]
DOMAIN,a.example.com,{{{policy}}}
[MITM]
hostname = %APPEND% a.example.com
```

```ini
# b.sgmodule
#!name=B
#!arguments=policy:DIRECT
[Rule]
DOMAIN,b.example.com,{{{policy}}}
[MITM]
hostname = %APPEND% b.example.com
```

编译输出（`daily.sgmodule`，末尾含单个 LF）：

```ini
#!name=Modora Daily

[Rule]
DOMAIN,a.example.com,REJECT
DOMAIN,b.example.com,DIRECT

[MITM]
hostname = %APPEND% a.example.com, b.example.com
```
