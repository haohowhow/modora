import { ApiError, fetchBackendMeta, fetchBackendReadyz } from './client'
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

function readCookie(name: string): string | undefined {
  if (typeof document === 'undefined' || !document.cookie) return undefined
  const prefix = `${name}=`
  for (const part of document.cookie.split(';')) {
    const trimmed = part.trim()
    if (trimmed.startsWith(prefix)) {
      return decodeURIComponent(trimmed.slice(prefix.length))
    }
  }
  return undefined
}

async function requestJson<T>(
  path: string,
  init: RequestInit = {},
  fallbackCsrfToken?: string,
): Promise<T> {
  const headers = new Headers(init.headers)
  headers.set('Accept', 'application/json')
  if (init.body && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json')
  }
  const method = (init.method ?? 'GET').toUpperCase()
  if (method !== 'GET' && method !== 'HEAD' && method !== 'OPTIONS' && !headers.has('X-CSRF-Token')) {
    const csrfToken = readCookie('modora_csrf') ?? fallbackCsrfToken
    if (csrfToken) {
      headers.set('X-CSRF-Token', csrfToken)
    }
  }

  const res = await fetch(path, {
    ...init,
    credentials: 'same-origin',
    headers,
  })

  if (!res.ok) {
    let code = `HTTP_${res.status}`
    let message = `请求失败 (${res.status})`
    let requestId: string | undefined
    let details: Record<string, unknown> | undefined
    try {
      const payload = (await res.json()) as {
        code?: string
        message?: string
        request_id?: string
        details?: Record<string, unknown>
      }
      if (payload.code) code = payload.code
      if (payload.message) message = payload.message
      if (payload.request_id) requestId = payload.request_id
      if (payload.details && typeof payload.details === 'object') details = payload.details
    } catch {
      // ignore non-json error body
    }
    throw new ApiError(res.status, code, message, requestId, details)
  }

  if (res.status === 204) {
    return undefined as T
  }
  return (await res.json()) as T
}

/**
 * Typed REST adapter for M2/M3 backend activation (VITE_API_MODE=http).
 * Endpoints align with DEVELOPMENT.md Section 6 and docs/openapi.yaml.
 */
export function createHttpService(): ModoraApi {
  let cachedCsrfToken: string | undefined

  const req = <T>(path: string, init: RequestInit = {}) =>
    requestJson<T>(path, init, cachedCsrfToken)

  return {
    mode: 'http',

    async getMetaStatus(): Promise<MetaStatus> {
      try {
        const meta = await fetchBackendMeta()
        return { backendOnline: true, mode: 'http', meta }
      } catch (err) {
        return {
          backendOnline: false,
          mode: 'http',
          meta: {
            name: 'Modora',
            version: 'unavailable',
            commit: '-',
            build_time: '-',
            schema_version: '-',
            webui_embedded: false,
          },
          error: err instanceof Error ? err.message : String(err),
        }
      }
    },

    async getReadyzStatus(): Promise<ReadyzStatus | null> {
      try {
        return await fetchBackendReadyz()
      } catch {
        return null
      }
    },

    async getSession() {
      const res = await req<{ authenticated: boolean; csrfToken?: string; authMode?: 'password' | 'proxy' | 'none' }>('/api/v1/sessions/current')
      cachedCsrfToken = res.authenticated ? res.csrfToken : undefined
      return { authenticated: res.authenticated, authMode: res.authMode }
    },

    async login(password: string) {
      const res = await req<{ authenticated: boolean; csrfToken?: string }>('/api/v1/sessions', {
        method: 'POST',
        body: JSON.stringify({ password }),
      })
      cachedCsrfToken = res.csrfToken
      return { authenticated: res.authenticated }
    },

    async logout() {
      try {
        await req<void>('/api/v1/sessions/current', { method: 'DELETE' })
      } finally {
        cachedCsrfToken = undefined
      }
    },

    listModules() {
      return req<ModuleInstance[]>('/api/v1/modules')
    },

    getModule(id: string) {
      return req<ModuleInstance>(`/api/v1/modules/${encodeURIComponent(id)}`)
    },

    importModulesFromUrls(urls: string[]) {
      return req<BatchImportLineResult[]>('/api/v1/modules', {
        method: 'POST',
        body: JSON.stringify({ mode: 'batch_urls', urls }),
      })
    },

    importModuleFromText(payload: ImportTextRequest) {
      return req<ModuleInstance>('/api/v1/modules', {
        method: 'POST',
        body: JSON.stringify(payload),
      })
    },

    updateModule(id: string, patch: { alias?: string; enabled?: boolean }) {
      return req<ModuleInstance>(`/api/v1/modules/${encodeURIComponent(id)}`, {
        method: 'PATCH',
        body: JSON.stringify(patch),
      })
    },

    async archiveModule(id: string) {
      await req<void>(`/api/v1/modules/${encodeURIComponent(id)}`, { method: 'DELETE' })
    },

    duplicateInstance(sourceModuleId: string, alias: string) {
      return req<ModuleInstance>('/api/v1/modules', {
        method: 'POST',
        body: JSON.stringify({ mode: 'clone_source', source_module_id: sourceModuleId, alias }),
      })
    },

    checkModuleUpdates(id: string) {
      return req<ModuleInstance>(`/api/v1/modules/${encodeURIComponent(id)}/updates`, {
        method: 'POST',
      })
    },

    checkAllUpdates() {
      return req<{ checked: number; withUpdates: number; failed?: number }>('/api/v1/modules/updates/check-all', {
        method: 'POST',
      })
    },

    acceptModuleCandidate(id: string) {
      return req<ModuleInstance>(`/api/v1/modules/${encodeURIComponent(id)}/updates/accept`, {
        method: 'POST',
      })
    },

    dismissModuleCandidate(id: string) {
      return req<ModuleInstance>(`/api/v1/modules/${encodeURIComponent(id)}/updates/dismiss`, {
        method: 'POST',
      })
    },

    getModuleArguments(id: string) {
      return req<ArgumentView[]>(`/api/v1/modules/${encodeURIComponent(id)}/arguments`)
    },

    patchModuleArguments(id: string, payload: PatchModuleArgumentsRequest) {
      return req<PatchModuleArgumentsResponse>(
        `/api/v1/modules/${encodeURIComponent(id)}/arguments`,
        {
          method: 'PATCH',
          body: JSON.stringify(payload),
        },
      )
    },

    listSubscriptions() {
      return req<Subscription[]>('/api/v1/subscriptions')
    },

    getSubscription(id: string) {
      return req<Subscription>(`/api/v1/subscriptions/${encodeURIComponent(id)}`)
    },

    createSubscription(payload: CreateSubscriptionRequest) {
      return req<CreateSubscriptionResponse>('/api/v1/subscriptions', {
        method: 'POST',
        body: JSON.stringify(payload),
      })
    },

    updateSubscription(
      id: string,
      patch: {
        name?: string
        platform?: 'ios' | 'macos' | 'tvos'
        coreVersion?: string
        autoPublishPolicy?: AutoPublishPolicy
      },
    ) {
      return req<Subscription>(`/api/v1/subscriptions/${encodeURIComponent(id)}`, {
        method: 'PATCH',
        body: JSON.stringify(patch),
      })
    },

    rotateSubscriptionToken(id: string) {
      return req<RotateTokenResponse>(
        `/api/v1/subscriptions/${encodeURIComponent(id)}/token/rotate`,
        { method: 'POST' },
      )
    },

    updateSubscriptionMembers(
      id: string,
      members: SubscriptionMember[],
      ifMatchRevision: number,
    ) {
      return req<Subscription>(`/api/v1/subscriptions/${encodeURIComponent(id)}/members`, {
        method: 'PUT',
        headers: {
          'If-Match': String(ifMatchRevision),
        },
        body: JSON.stringify({ members }),
      })
    },

    updateSubscriptionOverrides(
      id: string,
      overrides: OverrideRule[],
      ifMatchRevision: number,
    ) {
      return req<Subscription>(`/api/v1/subscriptions/${encodeURIComponent(id)}/overrides`, {
        method: 'PUT',
        headers: {
          'If-Match': String(ifMatchRevision),
        },
        body: JSON.stringify({ overrides }),
      })
    },

    listSubscriptionScripts(id: string) {
      return req<SubscriptionScriptView[]>(
        `/api/v1/subscriptions/${encodeURIComponent(id)}/scripts`,
      )
    },

    lockSubscriptionScript(id: string, payload: LockScriptRequest) {
      return req<ScriptLockRecord | ScriptLockRecord[]>(
        `/api/v1/subscriptions/${encodeURIComponent(id)}/scripts/lock`,
        {
          method: 'POST',
          body: JSON.stringify(payload),
        },
      )
    },

    async unlockSubscriptionScript(id: string, lockId: string) {
      await req<void>(
        `/api/v1/subscriptions/${encodeURIComponent(id)}/scripts/${encodeURIComponent(lockId)}`,
        { method: 'DELETE' },
      )
    },

    createPreview(subscriptionId: string) {
      return req<SubscriptionPreview>(
        `/api/v1/subscriptions/${encodeURIComponent(subscriptionId)}/previews`,
        { method: 'POST' },
      )
    },

    publishRelease(subscriptionId: string, payload: PublishReleaseRequest) {
      return req<PublishReleaseResponse>(
        `/api/v1/subscriptions/${encodeURIComponent(subscriptionId)}/releases`,
        {
          method: 'POST',
          headers: {
            'Idempotency-Key': payload.idempotencyKey,
          },
          body: JSON.stringify(payload),
        },
      )
    },

    listReleases(subscriptionId: string) {
      return req<ReleaseRecord[]>(
        `/api/v1/subscriptions/${encodeURIComponent(subscriptionId)}/releases`,
      )
    },

    togglePinRelease(subscriptionId: string, releaseId: string) {
      return req<ReleaseRecord>(
        `/api/v1/subscriptions/${encodeURIComponent(subscriptionId)}/releases/${encodeURIComponent(releaseId)}/pin`,
        { method: 'POST' },
      )
    },

    rollbackSubscription(subscriptionId: string, releaseId: string) {
      return req<{ subscription: Subscription; release: ReleaseRecord }>(
        `/api/v1/subscriptions/${encodeURIComponent(subscriptionId)}/rollback`,
        {
          method: 'POST',
          body: JSON.stringify({ release_id: releaseId }),
        },
      )
    },

    getPolicyAllowlist() {
      return req<string[]>('/api/v1/policies')
    },

    updatePolicyAllowlist(policies: string[]) {
      return req<string[]>('/api/v1/policies', {
        method: 'PUT',
        body: JSON.stringify({ policies }),
      })
    },

    listApiTokens() {
      return req<ApiTokenRecord[]>('/api/v1/tokens')
    },

    createApiToken(payload: CreateApiTokenRequest) {
      return req<CreateApiTokenResponse>('/api/v1/tokens', {
        method: 'POST',
        body: JSON.stringify(payload),
      })
    },

    revokeApiToken(id: string) {
      return req<ApiTokenRecord>(`/api/v1/tokens/${encodeURIComponent(id)}/revoke`, {
        method: 'POST',
      })
    },

    listAuditEvents() {
      return req<AuditEventRecord[]>('/api/v1/audit-events?limit=200')
    },

    getUnattendedStatus() {
      return req<UnattendedStatus>('/api/v1/unattended')
    },

    setUnattendedEnabled(enabled: boolean, directUpdate?: boolean) {
      return req<UnattendedStatus>('/api/v1/unattended', {
        method: 'PUT',
        body: JSON.stringify({ enabled, direct_update: directUpdate }),
      })
    },

    listUnattendedRuns(limit = 20) {
      return req<UnattendedRun[]>(`/api/v1/unattended/runs?limit=${encodeURIComponent(String(limit))}`)
    },

    triggerUnattendedRun() {
      return req<UnattendedRun>('/api/v1/unattended/runs', { method: 'POST' })
    },

    getUnattendedRun(id: string) {
      return req<UnattendedRunDetail>(`/api/v1/unattended/runs/${encodeURIComponent(id)}`)
    },

    getNotificationConfig() {
      return req<NotificationConfig>('/api/v1/notifications')
    },

    updateNotificationConfig(payload: UpdateNotificationConfigRequest) {
      return req<NotificationConfig>('/api/v1/notifications', {
        method: 'PUT',
        body: JSON.stringify(payload),
      })
    },

    testNotification() {
      return req<NotificationChannelResult[]>('/api/v1/notifications/test', {
        method: 'POST',
      })
    },

    async resetDemoData() {
      throw new ApiError(501, 'NOT_SUPPORTED_IN_HTTP_MODE', 'HTTP 模式不支持重置演示数据')
    },
  }
}
