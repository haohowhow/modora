import { ApiError, fetchBackendMeta } from './client'
import { createInitialMockState, type MockState } from './mockData'
import {
  compileSubscriptionPreview,
  parseModuleSource,
  sha256Hex,
} from './previewCompiler'
import type {
  CreateApiTokenRequest,
  CreateApiTokenResponse,
  CreateSubscriptionRequest,
  CreateSubscriptionResponse,
  ImportTextRequest,
  LockScriptRequest,
  ModoraApi,
  PatchModuleArgumentsRequest,
  PatchModuleArgumentsResponse,
  PublishReleaseRequest,
  PublishReleaseResponse,
  RotateTokenResponse,
  UpdateNotificationConfigRequest,
} from './service'
import type {
  ApiTokenRecord,
  ArgumentView,
  AuditEventRecord,
  AutoPublishPolicy,
  BatchImportLineResult,
  MetaStatus,
  ModuleInstance,
  NotificationChannelResult,
  NotificationConfig,
  OverrideRule,
  ReadyzStatus,
  ReleaseRecord,
  ScriptLockRecord,
  Subscription,
  SubscriptionMember,
  SubscriptionPreview,
  SubscriptionScriptView,
  UnattendedRun,
  UnattendedRunDetail,
  UnattendedStatus,
} from '../types/domain'

const STORAGE_KEY = 'modora_prototype_state_v1'

function clone<T>(value: T): T {
  return JSON.parse(JSON.stringify(value)) as T
}

function nowIso(): string {
  return new Date().toISOString()
}

function randomHex(len = 8): string {
  const chars = '0123456789abcdef'
  let out = ''
  for (let i = 0; i < len; i += 1) {
    out += chars[Math.floor(Math.random() * chars.length)]
  }
  return out
}

function isPrivateOrLocalHost(hostname: string): boolean {
  const lower = hostname.toLowerCase()
  if (lower === 'localhost' || lower.endsWith('.local') || lower === '::1' || lower === '[::1]') {
    return true
  }
  const m = lower.match(/^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/)
  if (!m) return false
  const [a, b] = [Number(m[1]), Number(m[2])]
  if (a === 127 || a === 10 || a === 0) return true
  if (a === 169 && b === 254) return true
  if (a === 192 && b === 168) return true
  if (a === 172 && b >= 16 && b <= 31) return true
  return false
}

function buildGeneratedModuleFromUrl(url: URL): { alias: string; rawContent: string } {
  const filename = url.pathname.split('/').filter(Boolean).pop() || url.hostname
  const baseName = filename.replace(/\.(sgmodule|conf|txt)$/i, '') || url.hostname
  const safeToken = baseName.replace(/[^A-Za-z0-9_]/g, '_').replace(/^_+|_+$/g, '') || 'custom'
  const domain = `${baseName.toLowerCase().replace(/[^a-z0-9-]/g, '-') || 'rule'}.example.com`
  const rawContent = `#!name=${baseName}
#!desc=从 ${url.hostname} 导入的远程 Surge 模块
#!arguments=policy:DIRECT
#!arguments-desc=为 ${baseName} 配置默认出站策略
[Rule]
DOMAIN-SUFFIX,${domain},{{{policy}}}
[MITM]
hostname = %APPEND% ${domain}`
  return {
    alias: `${baseName} (${safeToken})`.slice(0, 40),
    rawContent,
  }
}

export interface MockServiceOptions {
  persist?: boolean
  metaFetcher?: typeof fetch
}

export function createMockService(options: MockServiceOptions = {}): ModoraApi {
  const persist = options.persist ?? typeof window !== 'undefined'
  const previews = new Map<string, SubscriptionPreview>()
  const idempotencyCache = new Map<string, PublishReleaseResponse>()

  let state: MockState = loadState()
  let mockUnattendedEnabled = false
  let mockDirectUpdate = false
  const mockUnattendedRuns: UnattendedRun[] = []
  let mockNotif: NotificationConfig = {
    enabled: false,
    barkUrl: '',
    barkConfigured: false,
    webhookUrl: '',
    webhookConfigured: false,
    events: ['auto_pause', 'publish'],
  }
  const mockScriptLocks = new Map<string, ScriptLockRecord[]>()

  function loadState(): MockState {
    if (persist && typeof window !== 'undefined' && window.localStorage) {
      try {
        const raw = window.localStorage.getItem(STORAGE_KEY)
        if (raw) {
          const parsed = JSON.parse(raw) as MockState
          if (parsed && Array.isArray(parsed.modules) && Array.isArray(parsed.subscriptions)) {
            return parsed
          }
        }
      } catch {
        // ignore corrupted storage
      }
    }
    return createInitialMockState()
  }

  function saveState(): void {
    if (!persist || typeof window === 'undefined' || !window.localStorage) return
    try {
      window.localStorage.setItem(STORAGE_KEY, JSON.stringify(state))
    } catch {
      // ignore quota errors
    }
  }

  function appendAudit(params: {
    action: string
    targetType: string
    targetId: string
    targetLabel: string
    outcome?: 'success' | 'blocked' | 'error'
    detail: string
  }): void {
    const evt: AuditEventRecord = {
      id: `aud_${randomHex(8)}`,
      actor: 'admin',
      action: params.action,
      targetType: params.targetType,
      targetId: params.targetId,
      targetLabel: params.targetLabel,
      outcome: params.outcome ?? 'success',
      requestId: `req_${randomHex(8)}`,
      detail: params.detail,
      createdAt: nowIso(),
    }
    state.auditEvents.unshift(evt)
    if (state.auditEvents.length > 100) {
      state.auditEvents.length = 100
    }
  }

  function findModule(id: string): ModuleInstance {
    const mod = state.modules.find((m) => m.id === id && !m.archivedAt)
    if (!mod) {
      throw new ApiError(404, 'MODULE_NOT_FOUND', `未找到模块实例 ${id}`)
    }
    return mod
  }

  function findSubscription(id: string): Subscription {
    const sub = state.subscriptions.find((s) => s.id === id)
    if (!sub) {
      throw new ApiError(404, 'SUBSCRIPTION_NOT_FOUND', `未找到订阅 ${id}`)
    }
    return sub
  }

  function recomputePendingDraft(sub: Subscription): void {
    const releases = state.releasesBySub[sub.id] ?? []
    const activeRel = releases.find((r) => r.id === sub.activeReleaseId) ?? null
    const modulesById = new Map(state.modules.map((m) => [m.id, m]))
    const preview = compileSubscriptionPreview({
      subscription: sub,
      modulesById,
      activeRelease: activeRel,
      policyAllowlist: state.policyAllowlist,
    })
    sub.hasPendingDraft = !activeRel || preview.artifactDigest !== activeRel.sha256 || preview.blocked
  }

  function markImpactedSubscriptionsDirty(instanceId: string): Array<{ id: string; name: string; slug: string }> {
    const impacted: Array<{ id: string; name: string; slug: string }> = []
    for (const sub of state.subscriptions) {
      if (sub.members.some((m) => m.instanceId === instanceId)) {
        sub.draftRevision += 1
        sub.updatedAt = nowIso()
        recomputePendingDraft(sub)
        impacted.push({ id: sub.id, name: sub.name, slug: sub.slug })
      }
    }
    return impacted
  }

  return {
    mode: 'mock',

    async getMetaStatus(): Promise<MetaStatus> {
      const fetcher = options.metaFetcher ?? (typeof fetch !== 'undefined' ? fetch : undefined)
      if (fetcher) {
        try {
          const controller = typeof AbortController !== 'undefined' ? new AbortController() : null
          const timer = controller ? setTimeout(() => controller.abort(), 1500) : null
          const meta = await fetchBackendMeta((input, init) =>
            fetcher(input, { ...init, signal: controller?.signal }),
          )
          if (timer) clearTimeout(timer)
          return {
            backendOnline: true,
            mode: 'mock',
            meta,
          }
        } catch (err) {
          return {
            backendOnline: false,
            mode: 'mock',
            meta: {
              name: 'Modora',
              version: '0.1.0-prototype',
              commit: 'mock-ui',
              build_time: nowIso(),
              schema_version: '0001_init.sql',
              webui_embedded: false,
            },
            error: err instanceof Error ? err.message : '后端未启动（当前使用浏览器本地 Mock 数据）',
          }
        }
      }

      return {
        backendOnline: false,
        mode: 'mock',
        meta: {
          name: 'Modora',
          version: '0.1.0-prototype',
          commit: 'mock-ui',
          build_time: nowIso(),
          schema_version: '0001_init.sql',
          webui_embedded: false,
        },
      }
    },

    async getSession() {
      return { authenticated: state.authenticated }
    },

    async login(password: string) {
      if (!password.trim()) {
        throw new ApiError(401, 'INVALID_CREDENTIALS', '请输入管理员密码')
      }
      state.authenticated = true
      appendAudit({
        action: 'session.login',
        targetType: 'session',
        targetId: 'current',
        targetLabel: '管理员会话',
        detail: '登录原型控制台',
      })
      saveState()
      return { authenticated: true }
    },

    async logout() {
      state.authenticated = false
      appendAudit({
        action: 'session.logout',
        targetType: 'session',
        targetId: 'current',
        targetLabel: '管理员会话',
        detail: '退出管理会话',
      })
      saveState()
    },

    async listModules() {
      return clone(state.modules.filter((m) => !m.archivedAt))
    },

    async getModule(id: string) {
      return clone(findModule(id))
    },

    async importModulesFromUrls(urls: string[]): Promise<BatchImportLineResult[]> {
      const results: BatchImportLineResult[] = []

      for (let idx = 0; idx < urls.length; idx += 1) {
        const rawInput = urls[idx].trim()
        if (!rawInput) continue

        let parsedUrl: URL
        try {
          parsedUrl = new URL(rawInput)
        } catch {
          results.push({
            id: `imp_${idx}_${randomHex(4)}`,
            input: rawInput,
            status: 'error',
            errorCode: 'INVALID_URL',
            errorMessage: '网址格式不对，请输入完整的 https:// 开头链接',
          })
          continue
        }

        if (parsedUrl.protocol !== 'https:') {
          results.push({
            id: `imp_${idx}_${randomHex(4)}`,
            input: rawInput,
            status: 'error',
            errorCode: 'HTTPS_REQUIRED',
            errorMessage: '仅支持 https:// 开头的加密链接（不支持明文 http://）',
          })
          continue
        }

        if (isPrivateOrLocalHost(parsedUrl.hostname)) {
          results.push({
            id: `imp_${idx}_${randomHex(4)}`,
            input: rawInput,
            status: 'error',
            errorCode: 'SSRF_BLOCKED',
            errorMessage: `不能导入本机或内网地址（${parsedUrl.hostname}），已安全拦截`,
          })
          continue
        }

        if (parsedUrl.pathname.endsWith('.html') || rawInput.includes('error-page')) {
          results.push({
            id: `imp_${idx}_${randomHex(4)}`,
            input: rawInput,
            status: 'error',
            errorCode: 'INVALID_CONTENT_TYPE',
            errorMessage: '这个链接返回的是网页而不是 Surge 模块文件，请检查链接是否正确',
          })
          continue
        }

        const generated = buildGeneratedModuleFromUrl(parsedUrl)
        const parsed = parseModuleSource(generated.rawContent)
        const ts = nowIso()
        const id = `m_${randomHex(6)}`
        const sourceId = `src_${randomHex(6)}`
        const mod: ModuleInstance = {
          id,
          sourceId,
          kind: 'url',
          sourceLabel: rawInput,
          maskedUrl: `${parsedUrl.origin}${parsedUrl.pathname}`,
          upstreamName: parsed.upstreamName,
          upstreamDesc: parsed.upstreamDesc,
          argumentsDesc: parsed.argumentsDesc,
          system: parsed.system,
          requirement: parsed.requirement,
          alias: parsed.upstreamName || generated.alias,
          enabled: true,
          revision: 1,
          sha256: sha256Hex(parsed.normalizedRaw),
          rawContent: parsed.normalizedRaw,
          argumentDefs: parsed.argumentDefs,
          customValues: {},
          sensitiveArgs: parsed.argumentDefs.filter((d) => d.suggestedSensitive).map((d) => d.name),
          checkedAt: ts,
          updatedAt: ts,
        }
        state.modules.unshift(mod)
        appendAudit({
          action: 'module.import_url',
          targetType: 'module',
          targetId: mod.id,
          targetLabel: mod.alias,
          detail: `从 ${parsedUrl.hostname} 导入远程模块`,
        })
        results.push({
          id: `imp_${idx}_${randomHex(4)}`,
          input: rawInput,
          status: 'success',
          instanceId: mod.id,
          alias: mod.alias,
        })
      }

      saveState()
      return results
    },

    async importModuleFromText(req: ImportTextRequest): Promise<ModuleInstance> {
      const parsed = parseModuleSource(req.rawContent)
      if (!parsed.normalizedRaw.trim()) {
        throw new ApiError(400, 'EMPTY_MODULE_CONTENT', '模块内容不能为空')
      }
      const ts = nowIso()
      const mod: ModuleInstance = {
        id: `m_${randomHex(6)}`,
        sourceId: `src_${randomHex(6)}`,
        kind: req.kind,
        sourceLabel: req.sourceLabel || (req.kind === 'file' ? '本地上传文件' : '手工粘贴文本'),
        upstreamName: parsed.upstreamName,
        upstreamDesc: parsed.upstreamDesc,
        argumentsDesc: parsed.argumentsDesc,
        system: parsed.system,
        requirement: parsed.requirement,
        alias: req.alias?.trim() || parsed.upstreamName || '未命名模块实例',
        enabled: true,
        revision: 1,
        sha256: sha256Hex(parsed.normalizedRaw),
        rawContent: parsed.normalizedRaw,
        argumentDefs: parsed.argumentDefs,
        customValues: {},
        sensitiveArgs: parsed.argumentDefs.filter((d) => d.suggestedSensitive).map((d) => d.name),
        checkedAt: ts,
        updatedAt: ts,
      }
      state.modules.unshift(mod)
      appendAudit({
        action: req.kind === 'file' ? 'module.import_file' : 'module.import_text',
        targetType: 'module',
        targetId: mod.id,
        targetLabel: mod.alias,
        detail: `导入本地模块「${mod.alias}」`,
      })
      saveState()
      return clone(mod)
    },

    async updateModule(id: string, patch: { alias?: string; enabled?: boolean }): Promise<ModuleInstance> {
      const mod = findModule(id)
      if (patch.alias !== undefined) {
        const trimmed = patch.alias.trim()
        if (!trimmed) {
          throw new ApiError(400, 'INVALID_ALIAS', '模块实例别名不能为空')
        }
        mod.alias = trimmed
      }
      if (patch.enabled !== undefined) {
        mod.enabled = patch.enabled
      }
      mod.revision += 1
      mod.updatedAt = nowIso()
      markImpactedSubscriptionsDirty(id)
      appendAudit({
        action: 'module.update',
        targetType: 'module',
        targetId: mod.id,
        targetLabel: mod.alias,
        detail: `更新模块配置（启用=${mod.enabled ? '是' : '否'}）`,
      })
      saveState()
      return clone(mod)
    },

    async archiveModule(id: string): Promise<void> {
      const mod = findModule(id)
      const referencing = state.subscriptions.filter((sub) =>
        sub.members.some((m) => m.instanceId === id),
      )
      if (referencing.length > 0) {
        throw new ApiError(
          409,
          'MODULE_IN_USE',
          `模块「${mod.alias}」仍被 ${referencing.length} 个订阅引用，请先从对应订阅解除关联后再归档删除。`,
          `req_${randomHex(8)}`,
          {
            subscriptions: referencing.map((s) => ({
              id: s.id,
              name: s.name,
              slug: s.slug,
            })),
          },
        )
      }
      mod.archivedAt = nowIso()
      appendAudit({
        action: 'module.archive',
        targetType: 'module',
        targetId: mod.id,
        targetLabel: mod.alias,
        detail: `归档模块实例「${mod.alias}」`,
      })
      saveState()
    },

    async duplicateInstance(sourceModuleId: string, alias: string): Promise<ModuleInstance> {
      const origin = findModule(sourceModuleId)
      const ts = nowIso()
      const copy: ModuleInstance = {
        ...clone(origin),
        id: `m_${randomHex(6)}`,
        alias: alias.trim() || `${origin.alias} · 副本`,
        revision: 1,
        createdAt: undefined as never,
        updatedAt: ts,
      } as ModuleInstance
      delete (copy as unknown as Record<string, unknown>).createdAt
      state.modules.unshift(copy)
      appendAudit({
        action: 'module.clone_instance',
        targetType: 'module',
        targetId: copy.id,
        targetLabel: copy.alias,
        detail: `基于同源 ${origin.sourceId} 创建独立实例（共享上游，参数与启停互不干扰）`,
      })
      saveState()
      return clone(copy)
    },

    async checkModuleUpdates(id: string): Promise<ModuleInstance> {
      const mod = findModule(id)
      const ts = nowIso()
      mod.checkedAt = ts

      if (mod.kind === 'url' && !mod.candidateUpdate) {
        const extraHost = `cdn-${randomHex(3)}.example.com`
        const nextRaw = mod.rawContent.includes('[MITM]')
          ? mod.rawContent.replace(
              /hostname\s*=\s*%APPEND%\s*([^\n]+)/,
              `hostname = %APPEND% $1, ${extraHost}`,
            )
          : `${mod.rawContent}\n[MITM]\nhostname = %APPEND% ${extraHost}`
        if (sha256Hex(nextRaw) !== mod.sha256) {
          mod.candidateUpdate = {
            versionId: `ver_${randomHex(6)}`,
            sha256: sha256Hex(nextRaw),
            rawContent: nextRaw,
            detectedAt: ts,
            riskFlags: ['EXPAND_MITM'],
            summary: `检测到上游新增 MITM 域名 ${extraHost}`,
          }
        }
      }

      for (const sub of state.subscriptions) {
        if (sub.members.some((m) => m.instanceId === id)) {
          sub.lastUpstreamCheckAt = ts
        }
      }

      appendAudit({
        action: 'module.check_update',
        targetType: 'module',
        targetId: mod.id,
        targetLabel: mod.alias,
        detail: mod.candidateUpdate ? '发现新版本可更新' : '已是最新版本',
      })
      saveState()
      return clone(mod)
    },

    async checkAllUpdates() {
      const ts = nowIso()
      let checked = 0
      let withUpdates = 0
      for (const mod of state.modules) {
        if (mod.archivedAt) continue
        checked += 1
        mod.checkedAt = ts
        if (mod.candidateUpdate) {
          withUpdates += 1
        }
      }
      for (const sub of state.subscriptions) {
        sub.lastUpstreamCheckAt = ts
      }
      appendAudit({
        action: 'source.check_all',
        targetType: 'system',
        targetId: 'all',
        targetLabel: '全部上游来源',
        detail: `已检查 ${checked} 个模块，其中 ${withUpdates} 个有新版本`,
      })
      saveState()
      return { checked, withUpdates }
    },

    async acceptModuleCandidate(id: string): Promise<ModuleInstance> {
      const mod = findModule(id)
      if (!mod.candidateUpdate) {
        throw new ApiError(400, 'NO_CANDIDATE_UPDATE', '当前没有待接受的上游候选版本')
      }
      const parsed = parseModuleSource(mod.candidateUpdate.rawContent)
      mod.rawContent = parsed.normalizedRaw
      mod.sha256 = sha256Hex(parsed.normalizedRaw)
      mod.upstreamName = parsed.upstreamName
      mod.upstreamDesc = parsed.upstreamDesc
      mod.argumentsDesc = parsed.argumentsDesc
      mod.system = parsed.system
      mod.requirement = parsed.requirement
      mod.argumentDefs = parsed.argumentDefs
      mod.candidateUpdate = undefined
      mod.revision += 1
      mod.updatedAt = nowIso()
      markImpactedSubscriptionsDirty(id)
      appendAudit({
        action: 'module.accept_candidate',
        targetType: 'module',
        targetId: mod.id,
        targetLabel: mod.alias,
        detail: '已更新到最新版本，对应订阅有新改动待发布',
      })
      saveState()
      return clone(mod)
    },

    async dismissModuleCandidate(id: string): Promise<ModuleInstance> {
      const mod = findModule(id)
      mod.candidateUpdate = undefined
      appendAudit({
        action: 'module.dismiss_candidate',
        targetType: 'module',
        targetId: mod.id,
        targetLabel: mod.alias,
        detail: '暂不更新本次检测到的新版本',
      })
      saveState()
      return clone(mod)
    },

    async getModuleArguments(id: string): Promise<ArgumentView[]> {
      const mod = findModule(id)
      return mod.argumentDefs.map((def) => {
        const hasCustom = Object.prototype.hasOwnProperty.call(mod.customValues, def.name)
        const customValue = hasCustom ? mod.customValues[def.name] : undefined
        const effectiveValue = hasCustom ? customValue : def.defaultValue
        const source: ArgumentView['source'] = hasCustom
          ? 'instance'
          : def.hasDefault
            ? 'default'
            : 'missing'
        return {
          name: def.name,
          defaultValue: def.defaultValue,
          hasDefault: def.hasDefault,
          customValue,
          hasCustomValue: hasCustom,
          effectiveValue,
          source,
          isSensitive: mod.sensitiveArgs.includes(def.name),
          referencedLines: [...def.referencedLines],
          required: def.required,
        }
      })
    },

    async patchModuleArguments(
      id: string,
      req: PatchModuleArgumentsRequest,
    ): Promise<PatchModuleArgumentsResponse> {
      const mod = findModule(id)
      const declaredNames = new Set(mod.argumentDefs.map((d) => d.name))

      for (const key of Object.keys(req.set)) {
        if (!declaredNames.has(key)) {
          throw new ApiError(400, 'UNKNOWN_ARGUMENT', `未知参数「${key}」`)
        }
        if (req.unset.includes(key)) {
          throw new ApiError(400, 'ARGUMENT_SET_UNSET_CONFLICT', `参数「${key}」不能同时出现在 set 与 unset 中`)
        }
        if (/[\r\n\0]/.test(req.set[key])) {
          throw new ApiError(422, 'INVALID_ARG_VALUE', `参数「${key}」包含非法换行符或 NUL 字符`)
        }
      }

      for (const key of req.unset) {
        if (!declaredNames.has(key)) {
          throw new ApiError(400, 'UNKNOWN_ARGUMENT', `未知参数「${key}」`)
        }
      }

      for (const [key, val] of Object.entries(req.set)) {
        mod.customValues[key] = val
      }
      for (const key of req.unset) {
        delete mod.customValues[key]
      }
      if (req.sensitiveArgs) {
        mod.sensitiveArgs = req.sensitiveArgs.filter((s) => declaredNames.has(s))
      }

      mod.revision += 1
      mod.updatedAt = nowIso()
      const impactedSubscriptions = markImpactedSubscriptionsDirty(id)
      appendAudit({
        action: 'module.arguments_patch',
        targetType: 'module',
        targetId: mod.id,
        targetLabel: mod.alias,
        detail: `保存参数修改（set ${Object.keys(req.set).length} 项，unset ${req.unset.length} 项）`,
      })
      saveState()
      return {
        module: clone(mod),
        impactedSubscriptions,
      }
    },

    async listSubscriptions() {
      return clone(state.subscriptions)
    },

    async getSubscription(id: string) {
      return clone(findSubscription(id))
    },

    async createSubscription(req: CreateSubscriptionRequest): Promise<CreateSubscriptionResponse> {
      const slug = req.slug.trim().toLowerCase()
      if (!/^[a-z0-9][a-z0-9-]{0,38}[a-z0-9]$/.test(slug)) {
        throw new ApiError(400, 'INVALID_SLUG', 'Slug 仅支持小写字母、数字和连字符（2~40 位）')
      }
      if (state.subscriptions.some((s) => s.slug === slug)) {
        throw new ApiError(409, 'SLUG_CONFLICT', `Slug「${slug}」已被占用`)
      }

      const rawToken = `sub_tok_${randomHex(16)}`
      const tokenMask = `sub_tok_••••${rawToken.slice(-4)}`
      const ts = nowIso()
      const sub: Subscription = {
        id: `sub_${randomHex(6)}`,
        slug,
        name: req.name.trim() || slug,
        platform: req.platform,
        coreVersion: req.coreVersion.trim() || '5.24',
        draftRevision: 1,
        activeReleaseId: null,
        autoPublishPolicy: req.autoPublishPolicy,
        tokenMask,
        downloadUrlPreview: `/sub/${tokenMask}/${slug}.sgmodule`,
        members: [],
        lastUpstreamCheckAt: ts,
        lastPublishedAt: null,
        lastDownloadedAt: null,
        hasPendingDraft: true,
        createdAt: ts,
        updatedAt: ts,
      }

      state.subscriptions.push(sub)
      state.releasesBySub[sub.id] = []
      appendAudit({
        action: 'subscription.create',
        targetType: 'subscription',
        targetId: sub.id,
        targetLabel: sub.name,
        detail: `创建新订阅 /sub/.../${sub.slug}.sgmodule`,
      })
      saveState()

      const origin = typeof window !== 'undefined' ? window.location.origin : 'https://modora.example.com'
      return {
        subscription: clone(sub),
        oneTimeDownloadUrl: `${origin}/sub/${rawToken}/${slug}.sgmodule`,
      }
    },

    async updateSubscription(
      id: string,
      patch: {
        name?: string
        platform?: 'ios' | 'macos' | 'tvos'
        coreVersion?: string
        autoPublishPolicy?: AutoPublishPolicy
      },
    ): Promise<Subscription> {
      const sub = findSubscription(id)
      if (patch.name !== undefined && patch.name.trim()) {
        sub.name = patch.name.trim()
      }
      if (patch.platform !== undefined) {
        sub.platform = patch.platform
      }
      if (patch.coreVersion !== undefined) {
        sub.coreVersion = patch.coreVersion.trim()
      }
      if (patch.autoPublishPolicy !== undefined) {
        sub.autoPublishPolicy = patch.autoPublishPolicy
      }
      sub.draftRevision += 1
      sub.updatedAt = nowIso()
      recomputePendingDraft(sub)
      appendAudit({
        action: 'subscription.update',
        targetType: 'subscription',
        targetId: sub.id,
        targetLabel: sub.name,
        detail: `更新订阅设置（自动发布=${sub.autoPublishPolicy}）`,
      })
      saveState()
      return clone(sub)
    },

    async rotateSubscriptionToken(id: string): Promise<RotateTokenResponse> {
      const sub = findSubscription(id)
      const rawToken = `sub_tok_${randomHex(16)}`
      const tokenMask = `sub_tok_••••${rawToken.slice(-4)}`
      sub.tokenMask = tokenMask
      sub.downloadUrlPreview = `/sub/${tokenMask}/${sub.slug}.sgmodule`
      sub.updatedAt = nowIso()
      appendAudit({
        action: 'subscription.token_rotate',
        targetType: 'subscription',
        targetId: sub.id,
        targetLabel: sub.name,
        detail: '轮换订阅下载令牌（旧地址已失效）',
      })
      saveState()
      const origin = typeof window !== 'undefined' ? window.location.origin : 'https://modora.example.com'
      return {
        subscription: clone(sub),
        oneTimeDownloadUrl: `${origin}/sub/${rawToken}/${sub.slug}.sgmodule`,
      }
    },

    async updateSubscriptionMembers(
      id: string,
      members: SubscriptionMember[],
      ifMatchRevision: number,
    ): Promise<Subscription> {
      const sub = findSubscription(id)
      if (sub.draftRevision !== ifMatchRevision) {
        throw new ApiError(
          412,
          'PRECONDITION_FAILED',
          `草稿版本冲突（期望 rev.${ifMatchRevision}，当前 rev.${sub.draftRevision}），请刷新后重试。`,
        )
      }

      const seen = new Set<string>()
      const normalized: SubscriptionMember[] = []
      for (let i = 0; i < members.length; i += 1) {
        const m = members[i]
        findModule(m.instanceId)
        if (seen.has(m.instanceId)) {
          throw new ApiError(400, 'DUPLICATE_MEMBER', '同一订阅内不能重复添加相同模块实例')
        }
        seen.add(m.instanceId)
        normalized.push({
          instanceId: m.instanceId,
          position: i,
          enabled: m.enabled,
          overrides: { ...m.overrides },
        })
      }

      sub.members = normalized
      sub.draftRevision += 1
      sub.updatedAt = nowIso()
      recomputePendingDraft(sub)
      appendAudit({
        action: 'subscription.members_put',
        targetType: 'subscription',
        targetId: sub.id,
        targetLabel: sub.name,
        detail: `更新成员排序与关联（共 ${normalized.length} 个成员）`,
      })
      saveState()
      return clone(sub)
    },

    async createPreview(subscriptionId: string): Promise<SubscriptionPreview> {
      const sub = findSubscription(subscriptionId)
      const releases = state.releasesBySub[sub.id] ?? []
      const activeRelease = releases.find((r) => r.id === sub.activeReleaseId) ?? null
      const modulesById = new Map(state.modules.map((m) => [m.id, m]))
      const preview = compileSubscriptionPreview({
        subscription: sub,
        modulesById,
        activeRelease,
        policyAllowlist: state.policyAllowlist,
        previewId: `prev_${randomHex(8)}`,
      })
      previews.set(preview.id, clone(preview))
      return clone(preview)
    },

    async publishRelease(
      subscriptionId: string,
      req: PublishReleaseRequest,
    ): Promise<PublishReleaseResponse> {
      const cached = idempotencyCache.get(req.idempotencyKey)
      if (cached) {
        return clone(cached)
      }

      const sub = findSubscription(subscriptionId)
      const storedPreview = previews.get(req.previewId)
      if (!storedPreview || storedPreview.subscriptionId !== subscriptionId) {
        throw new ApiError(409, 'PREVIEW_NOT_FOUND', '预览记录不存在或已失效，请重新生成预览')
      }
      if (Date.parse(storedPreview.expiresAt) < Date.now()) {
        throw new ApiError(409, 'PREVIEW_EXPIRED', '当前预览已过期，请重新生成预览后再发布')
      }

      const releases = state.releasesBySub[sub.id] ?? []
      const activeRelease = releases.find((r) => r.id === sub.activeReleaseId) ?? null
      const modulesById = new Map(state.modules.map((m) => [m.id, m]))
      const freshCompile = compileSubscriptionPreview({
        subscription: sub,
        modulesById,
        activeRelease,
        policyAllowlist: state.policyAllowlist,
      })

      if (
        freshCompile.inputDigest !== req.expectedInputDigest ||
        freshCompile.artifactDigest !== req.expectedArtifactDigest
      ) {
        throw new ApiError(
          409,
          'PREVIEW_STALE',
          '草稿或上游版本在预览后发生变化，已阻止使用过期预览覆盖线上发布。请刷新预览后再试。',
        )
      }

      if (storedPreview.blocked) {
        throw new ApiError(422, 'COMPILE_BLOCKED', '草稿存在阻断级错误，无法发布，线上版本保持不变')
      }

      const missingRiskConfirm = storedPreview.risks.some(
        (risk) => !req.confirmedRiskIds.includes(risk.id),
      )
      if (missingRiskConfirm) {
        throw new ApiError(422, 'RISK_CONFIRMATION_REQUIRED', '存在尚未确认的风险项，请逐项勾选确认')
      }

      if (activeRelease && activeRelease.sha256 === storedPreview.artifactDigest) {
        sub.hasPendingDraft = false
        sub.updatedAt = nowIso()
        appendAudit({
          action: 'subscription.release_skip_duplicate',
          targetType: 'subscription',
          targetId: sub.id,
          targetLabel: sub.name,
          detail: '产物哈希与当前线上版本一致，跳过重复发布',
        })
        saveState()
        const resp: PublishReleaseResponse = {
          subscription: clone(sub),
          release: clone(activeRelease),
          skippedDuplicate: true,
        }
        idempotencyCache.set(req.idempotencyKey, clone(resp))
        return resp
      }

      const nextSeq = releases.reduce((max, r) => Math.max(max, r.seq), 0) + 1
      const ts = nowIso()
      const snapshot = [...sub.members]
        .sort((a, b) => a.position - b.position)
        .map((member) => {
          const mod = modulesById.get(member.instanceId)!
          const effectiveArgs: Record<string, string> = {}
          for (const def of mod.argumentDefs) {
            if (Object.prototype.hasOwnProperty.call(member.overrides, def.name)) {
              effectiveArgs[def.name] = member.overrides[def.name]
            } else if (Object.prototype.hasOwnProperty.call(mod.customValues, def.name)) {
              effectiveArgs[def.name] = mod.customValues[def.name]
            } else if (def.hasDefault && def.defaultValue !== undefined) {
              effectiveArgs[def.name] = def.defaultValue
            }
          }
          return {
            instanceId: mod.id,
            alias: mod.alias,
            sourceSha256: mod.sha256,
            enabled: member.enabled && mod.enabled,
            effectiveArgs,
          }
        })

      const newRelease: ReleaseRecord = {
        id: `rel_${sub.slug}_${nextSeq}_${randomHex(4)}`,
        subscriptionId: sub.id,
        seq: nextSeq,
        sha256: storedPreview.artifactDigest,
        artifact: storedPreview.artifact,
        inputSnapshot: snapshot,
        pinned: false,
        createdBy: 'admin',
        createdAt: ts,
      }

      releases.unshift(newRelease)
      state.releasesBySub[sub.id] = releases
      sub.activeReleaseId = newRelease.id
      sub.lastPublishedAt = ts
      sub.hasPendingDraft = false
      sub.updatedAt = ts

      appendAudit({
        action: 'subscription.release_publish',
        targetType: 'subscription',
        targetId: sub.id,
        targetLabel: sub.name,
        detail: `原子发布版本 #${nextSeq}（SHA-256 ${newRelease.sha256.slice(0, 12)}）`,
      })
      saveState()

      const resp: PublishReleaseResponse = {
        subscription: clone(sub),
        release: clone(newRelease),
        skippedDuplicate: false,
      }
      idempotencyCache.set(req.idempotencyKey, clone(resp))
      return resp
    },

    async listReleases(subscriptionId: string): Promise<ReleaseRecord[]> {
      findSubscription(subscriptionId)
      return clone(state.releasesBySub[subscriptionId] ?? [])
    },

    async togglePinRelease(subscriptionId: string, releaseId: string): Promise<ReleaseRecord> {
      findSubscription(subscriptionId)
      const releases = state.releasesBySub[subscriptionId] ?? []
      const rel = releases.find((r) => r.id === releaseId)
      if (!rel) {
        throw new ApiError(404, 'RELEASE_NOT_FOUND', '未找到指定发布记录')
      }
      rel.pinned = !rel.pinned
      appendAudit({
        action: rel.pinned ? 'release.pin' : 'release.unpin',
        targetType: 'release',
        targetId: rel.id,
        targetLabel: `版本 #${rel.seq}`,
        detail: rel.pinned ? '已固定版本（免于历史保留上限清理）' : '已取消固定版本',
      })
      saveState()
      return clone(rel)
    },

    async rollbackSubscription(
      subscriptionId: string,
      releaseId: string,
    ): Promise<{ subscription: Subscription; release: ReleaseRecord }> {
      const sub = findSubscription(subscriptionId)
      const releases = state.releasesBySub[sub.id] ?? []
      const target = releases.find((r) => r.id === releaseId)
      if (!target) {
        throw new ApiError(404, 'RELEASE_NOT_FOUND', '未找到目标回滚版本')
      }

      const nextSeq = releases.reduce((max, r) => Math.max(max, r.seq), 0) + 1
      const ts = nowIso()
      const rollbackRelease: ReleaseRecord = {
        id: `rel_${sub.slug}_${nextSeq}_${randomHex(4)}`,
        subscriptionId: sub.id,
        seq: nextSeq,
        sha256: target.sha256,
        artifact: target.artifact,
        inputSnapshot: clone(target.inputSnapshot),
        pinned: false,
        createdBy: 'admin',
        rollbackFromReleaseId: target.id,
        rollbackFromSeq: target.seq,
        createdAt: ts,
      }

      releases.unshift(rollbackRelease)
      sub.activeReleaseId = rollbackRelease.id
      sub.autoPublishPolicy = 'paused'
      sub.lastPublishedAt = ts
      sub.updatedAt = ts
      // Draft members and pending draft state remain untouched; recompute diff against new active release
      recomputePendingDraft(sub)

      appendAudit({
        action: 'subscription.rollback',
        targetType: 'subscription',
        targetId: sub.id,
        targetLabel: sub.name,
        detail: `从版本 #${target.seq} 回滚生成新发布 #${nextSeq}，已暂停自动发布并保留当前草稿`,
      })
      saveState()
      return {
        subscription: clone(sub),
        release: clone(rollbackRelease),
      }
    },

    async getPolicyAllowlist(): Promise<string[]> {
      return [...state.policyAllowlist]
    },

    async updatePolicyAllowlist(policies: string[]): Promise<string[]> {
      const deduped = Array.from(new Set(policies.map((p) => p.trim()).filter(Boolean)))
      state.policyAllowlist = deduped
      appendAudit({
        action: 'policy_allowlist.update',
        targetType: 'system',
        targetId: 'policy_allowlist',
        targetLabel: '主配置策略清单',
        detail: `更新策略白名单（共 ${deduped.length} 项）`,
      })
      saveState()
      return [...state.policyAllowlist]
    },

    async listApiTokens(): Promise<ApiTokenRecord[]> {
      return clone(state.apiTokens)
    },

    async createApiToken(req: CreateApiTokenRequest): Promise<CreateApiTokenResponse> {
      const name = req.name.trim()
      if (!name) {
        throw new ApiError(400, 'INVALID_TOKEN_NAME', '令牌名称不能为空')
      }
      if (req.scopes.length === 0) {
        throw new ApiError(400, 'INVALID_TOKEN_SCOPES', '请至少选择一项权限作用域')
      }
      const secret = `mod_tok_${randomHex(24)}`
      const ts = nowIso()
      const expiresAt =
        req.expiresInDays && req.expiresInDays > 0
          ? new Date(Date.now() + req.expiresInDays * 86400 * 1000).toISOString()
          : null

      const token: ApiTokenRecord = {
        id: `tok_${randomHex(6)}`,
        name,
        mask: `mod_tok_••••${secret.slice(-4)}`,
        scopes: [...req.scopes],
        expiresAt,
        revokedAt: null,
        lastUsedAt: null,
        createdAt: ts,
      }
      state.apiTokens.unshift(token)
      appendAudit({
        action: 'token.create',
        targetType: 'token',
        targetId: token.id,
        targetLabel: token.name,
        detail: `创建 API 令牌（作用域：${token.scopes.join(', ')}）`,
      })
      saveState()
      return {
        token: clone(token),
        oneTimeSecret: secret,
      }
    },

    async revokeApiToken(id: string): Promise<ApiTokenRecord> {
      const tok = state.apiTokens.find((t) => t.id === id)
      if (!tok) {
        throw new ApiError(404, 'TOKEN_NOT_FOUND', '未找到指定 API 令牌')
      }
      tok.revokedAt = nowIso()
      appendAudit({
        action: 'token.revoke',
        targetType: 'token',
        targetId: tok.id,
        targetLabel: tok.name,
        detail: `吊销 API 令牌「${tok.name}」`,
      })
      saveState()
      return clone(tok)
    },

    async listAuditEvents(): Promise<AuditEventRecord[]> {
      return clone(state.auditEvents)
    },

    async getReadyzStatus(): Promise<ReadyzStatus | null> {
      return {
        status: 'ready',
        checks: {
          database: 'mock',
          migrations: 'mock',
          key: { configured: false, valid: true },
        },
      }
    },

    async updateSubscriptionOverrides(
      id: string,
      overrides: OverrideRule[],
      ifMatchRevision: number,
    ): Promise<Subscription> {
      const sub = state.subscriptions.find((s) => s.id === id)
      if (!sub) throw new ApiError(404, 'SUBSCRIPTION_NOT_FOUND', `未找到订阅 ${id}`)
      if (sub.draftRevision !== ifMatchRevision) {
        throw new ApiError(412, 'PRECONDITION_FAILED', '草稿版本冲突，请刷新后重试')
      }
      sub.overrides = clone(overrides)
      sub.draftRevision += 1
      sub.updatedAt = nowIso()
      saveState()
      return clone(sub)
    },

    async listSubscriptionScripts(id: string): Promise<SubscriptionScriptView[]> {
      const locks = mockScriptLocks.get(id) ?? []
      return locks.map((l) => ({
        scriptName: l.scriptName,
        originalUrl: l.originalUrl,
        instanceId: '',
        instanceAlias: 'Mock',
        locked: true,
        lockId: l.id,
        sha256: l.sha256,
        pinnedUrl: l.pinnedUrl,
        sizeBytes: l.sizeBytes,
        lockedAt: l.lockedAt,
      }))
    },

    async lockSubscriptionScript(
      id: string,
      req: LockScriptRequest,
    ): Promise<ScriptLockRecord | ScriptLockRecord[]> {
      if (req.lockAll) return clone(mockScriptLocks.get(id) ?? [])
      const rec: ScriptLockRecord = {
        id: `slk_${randomHex(6)}`,
        subscriptionId: id,
        scriptName: req.scriptName || 'script',
        originalUrl: req.originalUrl || '',
        snapshotId: `snap_${randomHex(6)}`,
        sha256: sha256Hex(req.originalUrl || ''),
        pinnedUrl: `/sub-asset/mock/${sha256Hex(req.originalUrl || '')}.js`,
        sizeBytes: 128,
        lockedBy: 'admin',
        lockedAt: nowIso(),
      }
      const list = mockScriptLocks.get(id) ?? []
      mockScriptLocks.set(id, [...list.filter((x) => x.originalUrl !== rec.originalUrl), rec])
      return clone(rec)
    },

    async unlockSubscriptionScript(id: string, lockId: string): Promise<void> {
      const list = mockScriptLocks.get(id) ?? []
      mockScriptLocks.set(id, list.filter((x) => x.id !== lockId))
    },

    async getUnattendedStatus(): Promise<UnattendedStatus> {
      return {
        enabled: mockUnattendedEnabled,
        direct_update: mockDirectUpdate,
        interval_seconds: 21600,
        running: false,
        updated_by: 'admin',
        updated_at: nowIso(),
        last_run: mockUnattendedRuns[0] ?? null,
      }
    },

    async setUnattendedEnabled(enabled: boolean, directUpdate?: boolean): Promise<UnattendedStatus> {
      mockUnattendedEnabled = enabled
      if (directUpdate !== undefined) mockDirectUpdate = directUpdate
      return {
        enabled: mockUnattendedEnabled,
        direct_update: mockDirectUpdate,
        interval_seconds: 21600,
        running: false,
        updated_by: 'admin',
        updated_at: nowIso(),
        last_run: mockUnattendedRuns[0] ?? null,
      }
    },

    async listUnattendedRuns(): Promise<UnattendedRun[]> {
      return clone(mockUnattendedRuns)
    },

    async triggerUnattendedRun(): Promise<UnattendedRun> {
      if (!mockUnattendedEnabled) {
        throw new ApiError(409, 'UNATTENDED_DISABLED', '请先开启无人值守模式')
      }
      const run: UnattendedRun = {
        id: `run_${randomHex(6)}`,
        trigger: 'manual',
        status: 'completed',
        started_at: nowIso(),
        finished_at: nowIso(),
        published_count: 0,
        paused_count: 0,
        skipped_count: 0,
        failed_count: 0,
        noop_count: state.subscriptions.length,
        summary: {},
      }
      mockUnattendedRuns.unshift(run)
      return clone(run)
    },

    async getUnattendedRun(id: string): Promise<UnattendedRunDetail> {
      const run = mockUnattendedRuns.find((r) => r.id === id)
      if (!run) throw new ApiError(404, 'RUN_NOT_FOUND', '未找到运行记录')
      return { run: clone(run), decisions: [] }
    },

    async getNotificationConfig(): Promise<NotificationConfig> {
      return clone(mockNotif)
    },

    async updateNotificationConfig(req: UpdateNotificationConfigRequest): Promise<NotificationConfig> {
      mockNotif = {
        enabled: req.enabled,
        barkUrl: req.barkUrl ? 'https://api.day.app/••••••' : mockNotif.barkUrl,
        barkConfigured: Boolean(req.barkUrl || mockNotif.barkConfigured),
        webhookUrl: req.webhookUrl ? 'https://hooks.example.com/••••••' : mockNotif.webhookUrl,
        webhookConfigured: Boolean(req.webhookUrl || mockNotif.webhookConfigured),
        events: [...req.events],
      }
      return clone(mockNotif)
    },

    async testNotification(): Promise<NotificationChannelResult[]> {
      return [{ channel: 'bark', success: true, status: 200 }]
    },

    async resetDemoData(): Promise<void> {
      previews.clear()
      idempotencyCache.clear()
      state = createInitialMockState()
      saveState()
    },
  }
}
