export type SourceKind = 'url' | 'text' | 'file'
export type AutoPublishPolicy = 'manual' | 'safe' | 'paused'
export type ApiTokenScope = 'read' | 'write_draft' | 'publish' | 'rollback'
export type DiagnosticSeverity = 'error' | 'warning'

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

export interface Subscription {
  id: string
  slug: string
  name: string
  platform: 'ios' | 'macos'
  coreVersion: string
  draftRevision: number
  activeReleaseId: string | null
  autoPublishPolicy: AutoPublishPolicy
  tokenMask: string
  downloadUrlPreview: string
  members: SubscriptionMember[]
  lastUpstreamCheckAt: string
  lastPublishedAt: string | null
  lastDownloadedAt: string | null
  hasPendingDraft: boolean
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
