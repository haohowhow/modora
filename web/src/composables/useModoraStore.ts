import { computed, ref } from 'vue'
import { ApiError, apiService, compileSubscriptionPreview } from '../api'
import type {
  CreateApiTokenRequest,
  CreateSubscriptionRequest,
  ImportTextRequest,
  LockScriptRequest,
  PatchModuleArgumentsRequest,
  PublishReleaseRequest,
  UpdateNotificationConfigRequest,
} from '../api'
import type {
  ApiTokenRecord,
  AuditEventRecord,
  AutoPublishPolicy,
  MetaStatus,
  ModuleInstance,
  NotificationConfig,
  OverrideRule,
  ReadyzStatus,
  ReleaseRecord,
  Subscription,
  SubscriptionMember,
  SubscriptionPreview,
  SubscriptionScriptView,
  UnattendedRun,
  UnattendedRunDetail,
  UnattendedStatus,
} from '../types/domain'

const THEME_STORAGE_KEY = 'modora_theme_mode'

const initialized = ref(false)
const loading = ref(false)
const passwordLogin = ref(true)
const authenticated = ref(apiService.mode === 'mock')
const bootstrapError = ref<string | null>(null)
const isDark = ref(
  typeof window !== 'undefined' && window.localStorage?.getItem(THEME_STORAGE_KEY) === 'dark',
)

const metaStatus = ref<MetaStatus>({
  backendOnline: false,
  mode: apiService.mode,
  meta: {
    name: 'Modora',
    version: '-',
    commit: '-',
    build_time: '-',
    schema_version: '-',
    webui_embedded: false,
  },
})

const readyzStatus = ref<ReadyzStatus | null>(null)
const unattendedStatus = ref<UnattendedStatus | null>(null)
const unattendedRuns = ref<UnattendedRun[]>([])
const notificationConfig = ref<NotificationConfig | null>(null)

const modules = ref<ModuleInstance[]>([])
const subscriptions = ref<Subscription[]>([])
const releasesBySub = ref<Record<string, ReleaseRecord[]>>({})
const policyAllowlist = ref<string[]>([])
const apiTokens = ref<ApiTokenRecord[]>([])
const auditEvents = ref<AuditEventRecord[]>([])

export function useModoraStore() {
  const modulesById = computed(() => new Map(modules.value.map((m) => [m.id, m])))

  const referencingSubscriptions = (instanceId: string): Subscription[] =>
    subscriptions.value.filter((sub) => sub.members.some((m) => m.instanceId === instanceId))

  const sharedSourceCount = (sourceId: string): number =>
    modules.value.filter((m) => m.sourceId === sourceId).length

  const pendingDraftCount = computed(
    () => subscriptions.value.filter((s) => s.hasPendingDraft).length,
  )

  const pendingUpdateCount = computed(
    () => modules.value.filter((m) => Boolean(m.candidateUpdate)).length,
  )

  const blockingDiagnosticCount = computed(() => {
    let count = 0
    for (const sub of subscriptions.value) {
      if (typeof sub.blockingErrorCount === 'number') {
        count += sub.blockingErrorCount
        continue
      }
      const releases = releasesBySub.value[sub.id] ?? []
      const activeRel = releases.find((r) => r.id === sub.activeReleaseId) ?? null
      const preview = compileSubscriptionPreview({
        subscription: sub,
        modulesById: modulesById.value,
        activeRelease: activeRel,
        policyAllowlist: policyAllowlist.value,
      })
      count += preview.diagnostics.filter((d) => d.severity === 'error').length
    }
    return count
  })

  function toggleTheme(): void {
    isDark.value = !isDark.value
    if (typeof window !== 'undefined' && window.localStorage) {
      window.localStorage.setItem(THEME_STORAGE_KEY, isDark.value ? 'dark' : 'light')
    }
  }

  async function refreshMeta(): Promise<MetaStatus> {
    const [status, readyz] = await Promise.all([
      apiService.getMetaStatus(),
      apiService.getReadyzStatus(),
    ])
    metaStatus.value = status
    readyzStatus.value = readyz
    return status
  }

  function clearProtectedState(): void {
    modules.value = []
    subscriptions.value = []
    releasesBySub.value = {}
    policyAllowlist.value = []
    apiTokens.value = []
    auditEvents.value = []
    unattendedStatus.value = null
    unattendedRuns.value = []
    notificationConfig.value = null
  }

  function handleAuthError(err: unknown): never {
    if (err instanceof ApiError && err.status === 401) {
      authenticated.value = false
      clearProtectedState()
    }
    throw err
  }

  async function withAuthGuard<T>(fn: () => Promise<T>): Promise<T> {
    try {
      return await fn()
    } catch (err) {
      handleAuthError(err)
    }
  }

  async function refreshAll(): Promise<void> {
    loading.value = true
    try {
      const sessionRes = await apiService.getSession()
      passwordLogin.value = (sessionRes.authMode ?? 'password') === 'password'
      authenticated.value = sessionRes.authenticated
      if (!sessionRes.authenticated) {
        clearProtectedState()
        initialized.value = true
        return
      }

      const [mods, subs, policies, tokens, audits] = await Promise.all([
        apiService.listModules(),
        apiService.listSubscriptions(),
        apiService.getPolicyAllowlist(),
        apiService.listApiTokens(),
        apiService.listAuditEvents(),
      ])
      modules.value = mods
      subscriptions.value = subs
      policyAllowlist.value = policies
      apiTokens.value = tokens
      auditEvents.value = audits

      const relEntries = await Promise.all(
        subs.map(async (sub) => [sub.id, await apiService.listReleases(sub.id)] as const),
      )
      releasesBySub.value = Object.fromEntries(relEntries)

      const [unStatus, unRuns, notifCfg] = await Promise.all([
        apiService.getUnattendedStatus().catch(() => null),
        apiService.listUnattendedRuns(20).catch(() => []),
        apiService.getNotificationConfig().catch(() => null),
      ])
      unattendedStatus.value = unStatus
      unattendedRuns.value = unRuns
      notificationConfig.value = notifCfg
      initialized.value = true
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        authenticated.value = false
        clearProtectedState()
        initialized.value = true
        return
      }
      throw err
    } finally {
      loading.value = false
    }
  }

  function isTransientBootstrapError(err: unknown): boolean {
    if (err instanceof TypeError) return true
    if (err instanceof ApiError && err.status >= 500) return true
    return false
  }

  async function bootstrap(): Promise<void> {
    if (initialized.value) return
    bootstrapError.value = null
    const metaPromise = refreshMeta()
    const maxAttempts = apiService.mode === 'http' ? 4 : 1
    let lastError: unknown
    for (let attempt = 1; attempt <= maxAttempts; attempt += 1) {
      try {
        await refreshAll()
        await metaPromise
        return
      } catch (err) {
        lastError = err
        if (attempt < maxAttempts && isTransientBootstrapError(err)) {
          await new Promise((resolve) => setTimeout(resolve, 800))
          continue
        }
        break
      }
    }
    await metaPromise
    bootstrapError.value = lastError instanceof Error ? lastError.message : String(lastError)
  }

  async function login(password: string): Promise<void> {
    const res = await apiService.login(password)
    if (!res.authenticated) {
      authenticated.value = false
      return
    }
    await refreshAll()
  }

  async function logout(): Promise<void> {
    try {
      await apiService.logout()
    } finally {
      authenticated.value = false
      if (apiService.mode === 'mock') {
        auditEvents.value = await apiService.listAuditEvents().catch(() => [])
      } else {
        clearProtectedState()
      }
    }
  }

  async function importModulesFromUrls(urls: string[]) {
    return withAuthGuard(async () => {
      const results = await apiService.importModulesFromUrls(urls)
      await refreshAll()
      return results
    })
  }

  async function importModuleFromText(req: ImportTextRequest) {
    return withAuthGuard(async () => {
      const created = await apiService.importModuleFromText(req)
      await refreshAll()
      return created
    })
  }

  async function updateModule(id: string, patch: { alias?: string; enabled?: boolean }) {
    return withAuthGuard(async () => {
      const updated = await apiService.updateModule(id, patch)
      await refreshAll()
      return updated
    })
  }

  async function archiveModule(id: string) {
    return withAuthGuard(async () => {
      await apiService.archiveModule(id)
      await refreshAll()
    })
  }

  async function duplicateInstance(sourceModuleId: string, alias: string) {
    return withAuthGuard(async () => {
      const created = await apiService.duplicateInstance(sourceModuleId, alias)
      await refreshAll()
      return created
    })
  }

  async function checkModuleUpdates(id: string) {
    return withAuthGuard(async () => {
      const updated = await apiService.checkModuleUpdates(id)
      await refreshAll()
      return updated
    })
  }

  async function checkAllUpdates() {
    return withAuthGuard(async () => {
      const res = await apiService.checkAllUpdates()
      await refreshAll()
      return res
    })
  }

  async function acceptModuleCandidate(id: string) {
    return withAuthGuard(async () => {
      const updated = await apiService.acceptModuleCandidate(id)
      await refreshAll()
      return updated
    })
  }

  async function dismissModuleCandidate(id: string) {
    return withAuthGuard(async () => {
      const updated = await apiService.dismissModuleCandidate(id)
      await refreshAll()
      return updated
    })
  }

  async function patchModuleArguments(id: string, req: PatchModuleArgumentsRequest) {
    return withAuthGuard(async () => {
      const res = await apiService.patchModuleArguments(id, req)
      await refreshAll()
      return res
    })
  }

  async function createSubscription(req: CreateSubscriptionRequest) {
    return withAuthGuard(async () => {
      const res = await apiService.createSubscription(req)
      await refreshAll()
      return res
    })
  }

  async function updateSubscription(
    id: string,
    patch: {
      name?: string
      platform?: 'ios' | 'macos' | 'tvos'
      coreVersion?: string
      autoPublishPolicy?: AutoPublishPolicy
    },
  ) {
    try {
      const res = await apiService.updateSubscription(id, patch)
      await refreshAll()
      return res
    } catch (err) {
      handleAuthError(err)
    }
  }

  async function updateSubscriptionOverrides(
    id: string,
    overrides: OverrideRule[],
    ifMatchRevision: number,
  ) {
    try {
      const res = await apiService.updateSubscriptionOverrides(id, overrides, ifMatchRevision)
      await refreshAll()
      return res
    } catch (err) {
      handleAuthError(err)
    }
  }

  async function listSubscriptionScripts(id: string): Promise<SubscriptionScriptView[]> {
    try {
      return await apiService.listSubscriptionScripts(id)
    } catch (err) {
      handleAuthError(err)
    }
  }

  async function lockSubscriptionScript(id: string, req: LockScriptRequest) {
    try {
      const res = await apiService.lockSubscriptionScript(id, req)
      await refreshAll()
      return res
    } catch (err) {
      handleAuthError(err)
    }
  }

  async function unlockSubscriptionScript(id: string, lockId: string) {
    try {
      await apiService.unlockSubscriptionScript(id, lockId)
      await refreshAll()
    } catch (err) {
      handleAuthError(err)
    }
  }

  async function setUnattendedEnabled(enabled: boolean, directUpdate?: boolean) {
    try {
      const res = await apiService.setUnattendedEnabled(enabled, directUpdate)
      unattendedStatus.value = res
      await refreshAll()
      return res
    } catch (err) {
      handleAuthError(err)
    }
  }

  async function triggerUnattendedRun() {
    try {
      const res = await apiService.triggerUnattendedRun()
      await refreshAll()
      return res
    } catch (err) {
      handleAuthError(err)
    }
  }

  async function getUnattendedRun(id: string): Promise<UnattendedRunDetail> {
    try {
      return await apiService.getUnattendedRun(id)
    } catch (err) {
      handleAuthError(err)
    }
  }

  async function updateNotificationConfig(req: UpdateNotificationConfigRequest) {
    return withAuthGuard(async () => {
      const res = await apiService.updateNotificationConfig(req)
      notificationConfig.value = res
      auditEvents.value = await apiService.listAuditEvents().catch(() => auditEvents.value)
      return res
    })
  }

  async function testNotification() {
    return withAuthGuard(() => apiService.testNotification())
  }

  async function rotateSubscriptionToken(id: string) {
    return withAuthGuard(async () => {
      const res = await apiService.rotateSubscriptionToken(id)
      await refreshAll()
      return res
    })
  }

  async function updateSubscriptionMembers(
    id: string,
    members: SubscriptionMember[],
    ifMatchRevision: number,
  ) {
    return withAuthGuard(async () => {
      const res = await apiService.updateSubscriptionMembers(id, members, ifMatchRevision)
      await refreshAll()
      return res
    })
  }

  async function createPreview(subscriptionId: string): Promise<SubscriptionPreview> {
    return withAuthGuard(() => apiService.createPreview(subscriptionId))
  }

  async function publishRelease(subscriptionId: string, req: PublishReleaseRequest) {
    return withAuthGuard(async () => {
      const res = await apiService.publishRelease(subscriptionId, req)
      await refreshAll()
      return res
    })
  }

  async function togglePinRelease(subscriptionId: string, releaseId: string) {
    return withAuthGuard(async () => {
      const res = await apiService.togglePinRelease(subscriptionId, releaseId)
      await refreshAll()
      return res
    })
  }

  async function rollbackSubscription(subscriptionId: string, releaseId: string) {
    return withAuthGuard(async () => {
      const res = await apiService.rollbackSubscription(subscriptionId, releaseId)
      await refreshAll()
      return res
    })
  }

  async function updatePolicyAllowlist(policies: string[]) {
    return withAuthGuard(async () => {
      const res = await apiService.updatePolicyAllowlist(policies)
      await refreshAll()
      return res
    })
  }

  async function createApiToken(req: CreateApiTokenRequest) {
    return withAuthGuard(async () => {
      const res = await apiService.createApiToken(req)
      await refreshAll()
      return res
    })
  }

  async function revokeApiToken(id: string) {
    return withAuthGuard(async () => {
      const res = await apiService.revokeApiToken(id)
      await refreshAll()
      return res
    })
  }

  async function resetDemoData() {
    await apiService.resetDemoData()
    await refreshAll()
  }

  return {
    initialized,
    loading,
    authenticated,
    passwordLogin,
    bootstrapError,
    isDark,
    metaStatus,
    readyzStatus,
    unattendedStatus,
    unattendedRuns,
    notificationConfig,
    modules,
    modulesById,
    subscriptions,
    releasesBySub,
    policyAllowlist,
    apiTokens,
    auditEvents,
    pendingDraftCount,
    pendingUpdateCount,
    blockingDiagnosticCount,
    referencingSubscriptions,
    sharedSourceCount,
    toggleTheme,
    refreshMeta,
    refreshAll,
    bootstrap,
    login,
    logout,
    importModulesFromUrls,
    importModuleFromText,
    updateModule,
    archiveModule,
    duplicateInstance,
    checkModuleUpdates,
    checkAllUpdates,
    acceptModuleCandidate,
    dismissModuleCandidate,
    patchModuleArguments,
    createSubscription,
    updateSubscription,
    updateSubscriptionOverrides,
    listSubscriptionScripts,
    lockSubscriptionScript,
    unlockSubscriptionScript,
    rotateSubscriptionToken,
    updateSubscriptionMembers,
    createPreview,
    publishRelease,
    togglePinRelease,
    rollbackSubscription,
    updatePolicyAllowlist,
    createApiToken,
    revokeApiToken,
    setUnattendedEnabled,
    triggerUnattendedRun,
    getUnattendedRun,
    updateNotificationConfig,
    testNotification,
    resetDemoData,
  }
}
