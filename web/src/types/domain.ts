export type SourceKind = 'url' | 'text' | 'file'
export type AutoPublishPolicy = 'manual' | 'safe' | 'paused'
export type ApiTokenScope = 'read' | 'write_draft' | 'publish' | 'rollback'
export type DiagnosticSeverity = 'error' | 'warning' | 'info'

export interface ArgumentDef {
  name: string
  defaultValue?: string
  hasDefault: boolean
  referencedLines: number[]
  required: boolean
  suggestedSensitive?: boolean
}

export interface ArgumentView {
  name: string
  defaultValue?: string
  hasDefault: boolean
  customValue?: string
  hasCustomValue: boolean
  effectiveValue?: string
  source: 'default' | 'instance' | 'subscription' | 'missing'
  isSensitive: boolean
  referencedLines: number[]
  required: boolean
}

export interface CandidateUpdate {
  versionId: string
  sha256: string
  rawContent: string
  detectedAt: string
  riskFlags: string[]
  summary: string
}

export interface ModuleInstance {
  id: string
  sourceId: string
  kind: SourceKind
  sourceLabel: string
  maskedUrl?: string
  upstreamName: string
  upstreamDesc: string
  argumentsDesc: string
  system?: string
  requirement?: string
  alias: string
  enabled: boolean
  revision: number
  sha256: string
  rawContent: string
  argumentDefs: ArgumentDef[]
  customValues: Record<string, string>
  sensitiveArgs: string[]
  checkedAt: string
  updatedAt: string
  candidateUpdate?: CandidateUpdate
  archivedAt?: string
}

export interface SubscriptionMember {
  instanceId: string
  position: number
  enabled: boolean
  overrides: Record<string, string>
}

export interface OverrideRule {
  id: string
  enabled: boolean
  section: string
  action: 'append' | 'remove' | 'replace'
  matchType?: 'exact' | 'contains' | 'regex'
  match?: string
  value?: string
  comment?: string
}

export interface OverrideHit {
  overrideId: string
  comment?: string
  section: string
  action: string
  hits: number
}

export interface Subscription {
  id: string
  slug: string
  name: string
  platform: 'ios' | 'macos' | 'tvos'
  coreVersion: string
  draftRevision: number
  activeReleaseId: string | null
  autoPublishPolicy: AutoPublishPolicy
  tokenMask: string
  downloadUrlPreview: string
  members: SubscriptionMember[]
  overrides?: OverrideRule[]
  lastUpstreamCheckAt: string
  lastPublishedAt: string | null
  lastDownloadedAt: string | null
  hasPendingDraft: boolean
  manualDraft?: boolean
  blockingErrorCount?: number
  createdAt: string
  updatedAt: string
}

export interface DiagnosticItem {
  id: string
  code: string
  severity: DiagnosticSeverity
  instanceId?: string
  instanceAlias?: string
  section?: string
  line?: number
  message: string
  suggestion: string
  related?: string
}

export type RiskCode =
  | 'NEW_SCRIPT'
  | 'NEW_CRON'
  | 'EXPAND_MITM'
  | 'DISABLE_CERT_VERIFY'
  | 'PARAM_MIGRATION'
  | 'EMPTY_MODULE'
  | 'SENSITIVE_ARG_IN_ARTIFACT'

export interface RiskItem {
  id: string
  code: RiskCode
  title: string
  detail: string
  instanceAlias?: string
}

export interface DiffLine {
  type: 'context' | 'add' | 'remove' | 'header'
  oldLine?: number
  newLine?: number
  text: string
}

export interface PreviewChangeSummary {
  addedRules: string[]
  removedRules: string[]
  addedMitmHostnames: string[]
  removedMitmHostnames: string[]
  addedScripts: string[]
  removedScripts: string[]
  cronScripts: string[]
  changedArguments: Array<{
    instanceAlias: string
    argName: string
    from?: string
    to?: string
  }>
}

export interface SubscriptionPreview {
  id: string
  subscriptionId: string
  draftRevision: number
  inputDigest: string
  artifactDigest: string
  artifact: string
  diffLines: DiffLine[]
  changeSummary: PreviewChangeSummary
  diagnostics: DiagnosticItem[]
  risks: RiskItem[]
  overrideHits?: OverrideHit[]
  unchangedFromActive: boolean
  blocked: boolean
  expiresAt: string
  createdAt: string
}

export interface ReleaseInputSnapshotItem {
  instanceId: string
  alias: string
  sourceSha256: string
  enabled: boolean
  effectiveArgs: Record<string, string>
}

export interface ReleaseRecord {
  id: string
  subscriptionId: string
  seq: number
  sha256: string
  artifact: string
  inputSnapshot: ReleaseInputSnapshotItem[]
  pinned: boolean
  createdBy: string
  rollbackFromReleaseId?: string
  rollbackFromSeq?: number
  createdAt: string
}

export interface BatchImportLineResult {
  id: string
  input: string
  status: 'success' | 'error'
  instanceId?: string
  alias?: string
  errorCode?: string
  errorMessage?: string
}

export interface ApiTokenRecord {
  id: string
  name: string
  mask: string
  scopes: ApiTokenScope[]
  expiresAt: string | null
  revokedAt: string | null
  lastUsedAt: string | null
  createdAt: string
}

export interface AuditEventRecord {
  id: string
  actor: string
  action: string
  targetType: string
  targetId: string
  targetLabel: string
  outcome: 'success' | 'blocked' | 'error'
  requestId: string
  detail: string
  createdAt: string
}

export interface MetaStatus {
  backendOnline: boolean
  mode: 'mock' | 'http'
  meta: {
    name: string
    version: string
    commit: string
    build_time: string
    schema_version: string
    webui_embedded: boolean
  }
  error?: string
}

export interface ReadyzStatus {
  status: string
  checks: {
    database?: string
    migrations?: string
    key?: {
      configured?: boolean
      valid?: boolean
      error?: string
    }
  }
}

export interface UnattendedRun {
  id: string
  trigger: 'schedule' | 'manual'
  status: 'running' | 'completed' | 'failed'
  started_at: string
  finished_at: string | null
  published_count: number
  paused_count: number
  skipped_count: number
  failed_count: number
  noop_count: number
  summary: Record<string, unknown>
  error_message?: string
}

export interface UnattendedDecision {
  id?: number
  run_id?: string
  target_type: string
  target_id: string
  target_label: string
  outcome: 'published' | 'paused' | 'skipped' | 'failed' | 'noop'
  reason_code: string
  risk_flags: string[]
  detail?: Record<string, unknown>
  created_at: string
}

export interface UnattendedStatus {
  direct_update: boolean
  enabled: boolean
  interval_seconds: number
  running: boolean
  updated_by: string
  updated_at: string
  last_run: UnattendedRun | null
}

export interface UnattendedRunDetail {
  run: UnattendedRun
  decisions: UnattendedDecision[]
}

export interface ScriptLockRecord {
  id: string
  subscriptionId: string
  scriptName: string
  originalUrl: string
  snapshotId: string
  sha256: string
  pinnedUrl: string
  sizeBytes: number
  lockedBy: string
  lockedAt: string
}

export interface SubscriptionScriptView {
  scriptName: string
  originalUrl: string
  instanceId: string
  instanceAlias: string
  locked: boolean
  lockId?: string
  sha256?: string
  pinnedUrl?: string
  sizeBytes?: number
  lockedAt?: string
}

export interface NotificationConfig {
  enabled: boolean
  barkUrl: string
  barkConfigured: boolean
  webhookUrl: string
  webhookConfigured: boolean
  events: string[]
}

export interface NotificationChannelResult {
  channel: string
  success: boolean
  status?: number
  error?: string
}
