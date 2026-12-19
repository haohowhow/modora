import { ApiError, fetchBackendMeta } from './client'
import type {
  CreateApiTokenRequest,
  CreateApiTokenResponse,
  CreateSubscriptionRequest,
  CreateSubscriptionResponse,
  ImportTextRequest,
  ModoraApi,
  PatchModuleArgumentsRequest,
  PatchModuleArgumentsResponse,
  PublishReleaseRequest,
  PublishReleaseResponse,
  RotateTokenResponse,
} from './service'
import type {
  ApiTokenRecord,
  ArgumentView,
  AuditEventRecord,
  AutoPublishPolicy,
  BatchImportLineResult,
  MetaStatus,
  ModuleInstance,
  ReleaseRecord,
  Subscription,
  SubscriptionMember,
  SubscriptionPreview,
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

async function requestJson<T>(path: string, init: RequestInit = {}): Promise<T> {
  const headers = new Headers(init.headers)
  headers.set('Accept', 'application/json')
  if (init.body && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json')
  }
  const method = (init.method ?? 'GET').toUpperCase()
  if (method !== 'GET' && method !== 'HEAD' && method !== 'OPTIONS' && !headers.has('X-CSRF-Token')) {
    const csrfToken = readCookie('modora_csrf')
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

    getSession() {
      return requestJson<{ authenticated: boolean }>('/api/v1/sessions/current')
    },

    login(password: string) {
      return requestJson<{ authenticated: boolean }>('/api/v1/sessions', {
        method: 'POST',
        body: JSON.stringify({ password }),
      })
    },

    async logout() {
      await requestJson<void>('/api/v1/sessions/current', { method: 'DELETE' })
    },

    listModules() {
      return requestJson<ModuleInstance[]>('/api/v1/modules')
    },

    getModule(id: string) {
      return requestJson<ModuleInstance>(`/api/v1/modules/${encodeURIComponent(id)}`)
    },

    importModulesFromUrls(urls: string[]) {
      return requestJson<BatchImportLineResult[]>('/api/v1/modules', {
        method: 'POST',
        body: JSON.stringify({ mode: 'batch_urls', urls }),
      })
    },

    importModuleFromText(req: ImportTextRequest) {
      return requestJson<ModuleInstance>('/api/v1/modules', {
        method: 'POST',
        body: JSON.stringify(req),
      })
    },

    updateModule(id: string, patch: { alias?: string; enabled?: boolean }) {
      return requestJson<ModuleInstance>(`/api/v1/modules/${encodeURIComponent(id)}`, {
        method: 'PATCH',
        body: JSON.stringify(patch),
      })
    },

    async archiveModule(id: string) {
      await requestJson<void>(`/api/v1/modules/${encodeURIComponent(id)}`, { method: 'DELETE' })
    },

    duplicateInstance(sourceModuleId: string, alias: string) {
      return requestJson<ModuleInstance>('/api/v1/modules', {
        method: 'POST',
        body: JSON.stringify({ mode: 'clone_source', source_module_id: sourceModuleId, alias }),
      })
    },

    checkModuleUpdates(id: string) {
      return requestJson<ModuleInstance>(`/api/v1/modules/${encodeURIComponent(id)}/updates`, {
        method: 'POST',
      })
    },

    checkAllUpdates() {
      return requestJson<{ checked: number; withUpdates: number }>('/api/v1/modules/updates/check-all', {
        method: 'POST',
      })
    },

    acceptModuleCandidate(id: string) {
      return requestJson<ModuleInstance>(`/api/v1/modules/${encodeURIComponent(id)}/updates/accept`, {
        method: 'POST',
      })
    },

    dismissModuleCandidate(id: string) {
      return requestJson<ModuleInstance>(`/api/v1/modules/${encodeURIComponent(id)}/updates/dismiss`, {
        method: 'POST',
      })
    },

    getModuleArguments(id: string) {
      return requestJson<ArgumentView[]>(`/api/v1/modules/${encodeURIComponent(id)}/arguments`)
    },

    patchModuleArguments(id: string, req: PatchModuleArgumentsRequest) {
      return requestJson<PatchModuleArgumentsResponse>(
        `/api/v1/modules/${encodeURIComponent(id)}/arguments`,
        {
          method: 'PATCH',
          body: JSON.stringify(req),
        },
      )
    },

    listSubscriptions() {
      return requestJson<Subscription[]>('/api/v1/subscriptions')
    },

    getSubscription(id: string) {
      return requestJson<Subscription>(`/api/v1/subscriptions/${encodeURIComponent(id)}`)
    },

    createSubscription(req: CreateSubscriptionRequest) {
      return requestJson<CreateSubscriptionResponse>('/api/v1/subscriptions', {
        method: 'POST',
        body: JSON.stringify(req),
      })
    },

    updateSubscription(
      id: string,
      patch: {
        name?: string
        platform?: 'ios' | 'macos'
        coreVersion?: string
        autoPublishPolicy?: AutoPublishPolicy
      },
    ) {
      return requestJson<Subscription>(`/api/v1/subscriptions/${encodeURIComponent(id)}`, {
        method: 'PATCH',
        body: JSON.stringify(patch),
      })
    },

    rotateSubscriptionToken(id: string) {
      return requestJson<RotateTokenResponse>(
        `/api/v1/subscriptions/${encodeURIComponent(id)}/token/rotate`,
        { method: 'POST' },
      )
    },

    updateSubscriptionMembers(
      id: string,
      members: SubscriptionMember[],
      ifMatchRevision: number,
    ) {
      return requestJson<Subscription>(`/api/v1/subscriptions/${encodeURIComponent(id)}/members`, {
        method: 'PUT',
        headers: {
          'If-Match': String(ifMatchRevision),
        },
        body: JSON.stringify({ members }),
      })
    },

    createPreview(subscriptionId: string) {
      return requestJson<SubscriptionPreview>(
        `/api/v1/subscriptions/${encodeURIComponent(subscriptionId)}/previews`,
        { method: 'POST' },
      )
    },

    publishRelease(subscriptionId: string, req: PublishReleaseRequest) {
      return requestJson<PublishReleaseResponse>(
        `/api/v1/subscriptions/${encodeURIComponent(subscriptionId)}/releases`,
        {
          method: 'POST',
          headers: {
            'Idempotency-Key': req.idempotencyKey,
          },
          body: JSON.stringify(req),
        },
      )
    },

    listReleases(subscriptionId: string) {
      return requestJson<ReleaseRecord[]>(
        `/api/v1/subscriptions/${encodeURIComponent(subscriptionId)}/releases`,
      )
    },

    togglePinRelease(subscriptionId: string, releaseId: string) {
      return requestJson<ReleaseRecord>(
        `/api/v1/subscriptions/${encodeURIComponent(subscriptionId)}/releases/${encodeURIComponent(releaseId)}/pin`,
        { method: 'POST' },
      )
    },

    rollbackSubscription(subscriptionId: string, releaseId: string) {
      return requestJson<{ subscription: Subscription; release: ReleaseRecord }>(
        `/api/v1/subscriptions/${encodeURIComponent(subscriptionId)}/rollback`,
        {
          method: 'POST',
          body: JSON.stringify({ release_id: releaseId }),
        },
      )
    },

    getPolicyAllowlist() {
      return requestJson<string[]>('/api/v1/policies')
    },

    updatePolicyAllowlist(policies: string[]) {
      return requestJson<string[]>('/api/v1/policies', {
        method: 'PUT',
        body: JSON.stringify({ policies }),
      })
    },

    listApiTokens() {
      return requestJson<ApiTokenRecord[]>('/api/v1/tokens')
    },

    createApiToken(req: CreateApiTokenRequest) {
      return requestJson<CreateApiTokenResponse>('/api/v1/tokens', {
        method: 'POST',
        body: JSON.stringify(req),
      })
    },

    revokeApiToken(id: string) {
      return requestJson<ApiTokenRecord>(`/api/v1/tokens/${encodeURIComponent(id)}/revoke`, {
        method: 'POST',
      })
    },

    listAuditEvents() {
      return requestJson<AuditEventRecord[]>('/api/v1/audit-events')
    },

    async resetDemoData() {
      throw new ApiError(501, 'NOT_SUPPORTED_IN_HTTP_MODE', 'HTTP 模式不支持重置演示数据')
    },
  }
}
