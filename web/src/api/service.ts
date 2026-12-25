import type {
  ApiTokenRecord,
  ApiTokenScope,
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

export interface UpdateNotificationConfigRequest {
  enabled: boolean
  barkUrl?: string
  webhookUrl?: string
  events: string[]
}

export interface LockScriptRequest {
  scriptName?: string
  originalUrl?: string
  lockAll?: boolean
}

export interface ImportTextRequest {
  kind: 'text' | 'file'
  alias?: string
  sourceLabel: string
  rawContent: string
}

export interface PatchModuleArgumentsRequest {
  set: Record<string, string>
  unset: string[]
  sensitiveArgs?: string[]
}

export interface PatchModuleArgumentsResponse {
  module: ModuleInstance
  impactedSubscriptions: Array<{ id: string; name: string; slug: string }>
}

export interface CreateSubscriptionRequest {
  name: string
  slug: string
  platform: 'ios' | 'macos' | 'tvos'
  coreVersion: string
  autoPublishPolicy: AutoPublishPolicy
}

export interface CreateSubscriptionResponse {
  subscription: Subscription
  oneTimeDownloadUrl: string
}

export interface RotateTokenResponse {
  subscription: Subscription
  oneTimeDownloadUrl: string
}

export interface PublishReleaseRequest {
  previewId: string
  expectedInputDigest: string
  expectedArtifactDigest: string
  confirmedRiskIds: string[]
  idempotencyKey: string
}

export interface PublishReleaseResponse {
  subscription: Subscription
  release: ReleaseRecord | null
  skippedDuplicate: boolean
}

export interface CreateApiTokenRequest {
  name: string
  scopes: ApiTokenScope[]
  expiresInDays?: number | null
}

export interface CreateApiTokenResponse {
  token: ApiTokenRecord
  oneTimeSecret: string
}

export interface ModoraApi {
  readonly mode: 'mock' | 'http'

  getMetaStatus(): Promise<MetaStatus>
  getReadyzStatus(): Promise<ReadyzStatus | null>
  getSession(): Promise<{ authenticated: boolean; authMode?: 'password' | 'proxy' | 'none' }>
  login(password: string): Promise<{ authenticated: boolean }>
  logout(): Promise<void>

  listModules(): Promise<ModuleInstance[]>
  getModule(id: string): Promise<ModuleInstance>
  importModulesFromUrls(urls: string[]): Promise<BatchImportLineResult[]>
  importModuleFromText(req: ImportTextRequest): Promise<ModuleInstance>
  updateModule(id: string, patch: { alias?: string; enabled?: boolean }): Promise<ModuleInstance>
  archiveModule(id: string): Promise<void>
  duplicateInstance(sourceModuleId: string, alias: string): Promise<ModuleInstance>

  checkModuleUpdates(id: string): Promise<ModuleInstance>
  checkAllUpdates(): Promise<{ checked: number; withUpdates: number; failed?: number }>
  acceptModuleCandidate(id: string): Promise<ModuleInstance>
  dismissModuleCandidate(id: string): Promise<ModuleInstance>

  getModuleArguments(id: string): Promise<ArgumentView[]>
  patchModuleArguments(id: string, req: PatchModuleArgumentsRequest): Promise<PatchModuleArgumentsResponse>

  listSubscriptions(): Promise<Subscription[]>
  getSubscription(id: string): Promise<Subscription>
  createSubscription(req: CreateSubscriptionRequest): Promise<CreateSubscriptionResponse>
  updateSubscription(
    id: string,
    patch: {
      name?: string
      platform?: 'ios' | 'macos' | 'tvos'
      coreVersion?: string
      autoPublishPolicy?: AutoPublishPolicy
    },
  ): Promise<Subscription>
  rotateSubscriptionToken(id: string): Promise<RotateTokenResponse>
  updateSubscriptionMembers(
    id: string,
    members: SubscriptionMember[],
    ifMatchRevision: number,
  ): Promise<Subscription>
  updateSubscriptionOverrides(
    id: string,
    overrides: OverrideRule[],
    ifMatchRevision: number,
  ): Promise<Subscription>
  listSubscriptionScripts(id: string): Promise<SubscriptionScriptView[]>
  lockSubscriptionScript(
    id: string,
    req: LockScriptRequest,
  ): Promise<ScriptLockRecord | ScriptLockRecord[]>
  unlockSubscriptionScript(id: string, lockId: string): Promise<void>

  createPreview(subscriptionId: string): Promise<SubscriptionPreview>
  publishRelease(subscriptionId: string, req: PublishReleaseRequest): Promise<PublishReleaseResponse>
  listReleases(subscriptionId: string): Promise<ReleaseRecord[]>
  togglePinRelease(subscriptionId: string, releaseId: string): Promise<ReleaseRecord>
  rollbackSubscription(subscriptionId: string, releaseId: string): Promise<{
    subscription: Subscription
    release: ReleaseRecord
  }>

  getPolicyAllowlist(): Promise<string[]>
  updatePolicyAllowlist(policies: string[]): Promise<string[]>
  listApiTokens(): Promise<ApiTokenRecord[]>
  createApiToken(req: CreateApiTokenRequest): Promise<CreateApiTokenResponse>
  revokeApiToken(id: string): Promise<ApiTokenRecord>
  listAuditEvents(): Promise<AuditEventRecord[]>
  getUnattendedStatus(): Promise<UnattendedStatus>
  setUnattendedEnabled(enabled: boolean, directUpdate?: boolean): Promise<UnattendedStatus>
  listUnattendedRuns(limit?: number): Promise<UnattendedRun[]>
  triggerUnattendedRun(): Promise<UnattendedRun>
  getUnattendedRun(id: string): Promise<UnattendedRunDetail>
  getNotificationConfig(): Promise<NotificationConfig>
  updateNotificationConfig(req: UpdateNotificationConfigRequest): Promise<NotificationConfig>
  testNotification(): Promise<NotificationChannelResult[]>
  resetDemoData(): Promise<void>
}
