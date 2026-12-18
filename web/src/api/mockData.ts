import type {
  ApiTokenRecord,
  AuditEventRecord,
  ModuleInstance,
  ReleaseRecord,
  Subscription,
} from '../types/domain'
import {
  compileSubscriptionPreview,
  parseModuleSource,
  sha256Hex,
} from './previewCompiler'

export interface MockState {
  modules: ModuleInstance[]
  subscriptions: Subscription[]
  releasesBySub: Record<string, ReleaseRecord[]>
  policyAllowlist: string[]
  apiTokens: ApiTokenRecord[]
  auditEvents: AuditEventRecord[]
  authenticated: boolean
}

const RAW_A = `#!name=A
#!arguments=policy:DIRECT
#!arguments-desc=域名处理策略
[Rule]
DOMAIN,a.example.com,{{{policy}}}
[MITM]
hostname = %APPEND% a.example.com`

const RAW_B = `#!name=B
#!arguments=policy:DIRECT
[Rule]
DOMAIN,b.example.com,{{{policy}}}
[MITM]
hostname = %APPEND% b.example.com`

const RAW_ADGUARD = `#!name=去广告增强
#!desc=屏蔽常见开屏广告、信息流推广与追踪请求
#!system=ios
#!requirement=CORE >= 16.0
#!arguments=block_policy:REJECT-TINY,video_ads:true,api_token:
#!arguments-desc=选择广告拦截方式与调试密钥（密钥类参数会写入订阅文件）
[Rule]
DOMAIN-SUFFIX,ads.example.com,{{{block_policy}}}
DOMAIN,telemetry.example.com,REJECT
[URL Rewrite]
^https?://ad\.example\.com/splash - reject-200
[MITM]
hostname = %APPEND% ad.example.com, feed-ads.example.com`

const RAW_ADGUARD_CANDIDATE = `#!name=去广告增强
#!desc=屏蔽常见开屏广告、信息流推广与追踪请求
#!system=ios
#!requirement=CORE >= 16.0
#!arguments=block_policy:REJECT-TINY,video_ads:true,api_token:
#!arguments-desc=选择广告拦截方式与调试密钥（密钥类参数会写入订阅文件）
[Rule]
DOMAIN-SUFFIX,ads.example.com,{{{block_policy}}}
DOMAIN-SUFFIX,ads-v2.example.com,{{{block_policy}}}
DOMAIN,telemetry.example.com,REJECT
[URL Rewrite]
^https?://ad\.example\.com/splash - reject-200
[MITM]
hostname = %APPEND% ad.example.com, feed-ads.example.com, ads-v2.example.com`

const RAW_REWRITE = `#!name=清理追踪参数
#!desc=自动去掉分享链接里的统计和追踪后缀
#!arguments=redirect_code:302
#!arguments-desc=跳转方式（默认 302）
[URL Rewrite]
^https?://track\.example\.com/item\?(.+)&utm_[^=]+=[^&]+ https://track.example.com/item?$1 {{{redirect_code}}}
[Header Rewrite]
http-request ^https?://clean\.example\.com/ header-del X-Tracking-Id
[MITM]
hostname = %APPEND% track.example.com, clean.example.com`

const RAW_CHECKIN = `#!name=每日自动签到
#!desc=按设定时间自动运行社区签到脚本
#!arguments=cron_expr:0 8 * * *,notify_mode:summary
#!arguments-desc=设置每天自动运行的时间和通知方式
[Script]
daily_checkin = type=cron,cronexp="{{{cron_expr}}}",wake-system=1,timeout=60,script-path=https://scripts.example.com/checkin.js,argument={{{notify_mode}}}`

const RAW_LAB_CONFLICT = `#!name=测试规则（待填参数）
#!desc=示例模块：缺少必填域名，且第 5 行参数名大小写拼错了
#!arguments=target_host,policy:DIRECT
#!arguments-desc=请填好要匹配的域名
[Rule]
DOMAIN,{{{target_host}}},{{{Policy}}}
DOMAIN-SUFFIX,lab.example.com,CustomLabPolicy`

function buildModule(params: {
  id: string
  sourceId: string
  kind: 'url' | 'text' | 'file'
  sourceLabel: string
  maskedUrl?: string
  alias: string
  enabled: boolean
  revision: number
  rawContent: string
  customValues: Record<string, string>
  sensitiveArgs?: string[]
  checkedAt: string
  updatedAt: string
  candidateRaw?: string
  candidateSummary?: string
  candidateFlags?: string[]
}): ModuleInstance {
  const parsed = parseModuleSource(params.rawContent)
  const sha = sha256Hex(parsed.normalizedRaw)
  const mod: ModuleInstance = {
    id: params.id,
    sourceId: params.sourceId,
    kind: params.kind,
    sourceLabel: params.sourceLabel,
    maskedUrl: params.maskedUrl,
    upstreamName: parsed.upstreamName,
    upstreamDesc: parsed.upstreamDesc,
    argumentsDesc: parsed.argumentsDesc,
    system: parsed.system,
    requirement: parsed.requirement,
    alias: params.alias,
    enabled: params.enabled,
    revision: params.revision,
    sha256: sha,
    rawContent: parsed.normalizedRaw,
    argumentDefs: parsed.argumentDefs,
    customValues: { ...params.customValues },
    sensitiveArgs: params.sensitiveArgs ? [...params.sensitiveArgs] : [],
    checkedAt: params.checkedAt,
    updatedAt: params.updatedAt,
  }
  if (params.candidateRaw) {
    const candParsed = parseModuleSource(params.candidateRaw)
    mod.candidateUpdate = {
      versionId: `ver_${sha256Hex(candParsed.normalizedRaw).slice(0, 8)}`,
      sha256: sha256Hex(candParsed.normalizedRaw),
      rawContent: candParsed.normalizedRaw,
      detectedAt: params.checkedAt,
      riskFlags: params.candidateFlags ?? ['EXPAND_MITM'],
      summary: params.candidateSummary ?? '检测到上游更新',
    }
  }
  return mod
}

export function createInitialMockState(): MockState {
  const modules: ModuleInstance[] = [
    buildModule({
      id: 'm_a',
      sourceId: 'src_a',
      kind: 'file',
      sourceLabel: 'testdata/inputs/a.sgmodule',
      alias: '基础分流规则 A',
      enabled: true,
      revision: 3,
      rawContent: RAW_A,
      customValues: { policy: 'REJECT' },
      checkedAt: '2026-12-18T06:00:00Z',
      updatedAt: '2026-12-18T05:30:00Z',
    }),
    buildModule({
      id: 'm_b',
      sourceId: 'src_b',
      kind: 'file',
      sourceLabel: 'testdata/inputs/b.sgmodule',
      alias: '基础分流规则 B',
      enabled: true,
      revision: 1,
      rawContent: RAW_B,
      customValues: {},
      checkedAt: '2026-12-18T06:00:00Z',
      updatedAt: '2026-12-17T14:20:00Z',
    }),
    buildModule({
      id: 'm_a_proxy',
      sourceId: 'src_a',
      kind: 'file',
      sourceLabel: 'testdata/inputs/a.sgmodule',
      alias: '基础分流规则 A（代理版）',
      enabled: true,
      revision: 1,
      rawContent: RAW_A,
      customValues: { policy: 'PROXY' },
      checkedAt: '2026-12-18T06:00:00Z',
      updatedAt: '2026-12-17T16:10:00Z',
    }),
    buildModule({
      id: 'm_adguard',
      sourceId: 'src_adguard',
      kind: 'url',
      sourceLabel: 'https://modules.example.com/surge/ad-clean.sgmodule',
      maskedUrl: 'https://modules.example.com/surge/ad-clean.sgmodule',
      alias: '去广告增强',
      enabled: true,
      revision: 2,
      rawContent: RAW_ADGUARD,
      customValues: { block_policy: 'REJECT-TINY' },
      sensitiveArgs: ['api_token'],
      checkedAt: '2026-12-18T06:15:00Z',
      updatedAt: '2026-12-17T11:00:00Z',
      candidateRaw: RAW_ADGUARD_CANDIDATE,
      candidateSummary: '原作者更新了规则，新增了 1 个需要解密的广告域名（ads-v2.example.com）',
      candidateFlags: ['EXPAND_MITM'],
    }),
    buildModule({
      id: 'm_rewrite',
      sourceId: 'src_rewrite',
      kind: 'url',
      sourceLabel: 'https://modules.example.com/surge/clean-url.sgmodule',
      maskedUrl: 'https://modules.example.com/surge/clean-url.sgmodule',
      alias: '清理追踪参数',
      enabled: true,
      revision: 1,
      rawContent: RAW_REWRITE,
      customValues: {},
      checkedAt: '2026-12-18T06:15:00Z',
      updatedAt: '2026-12-16T09:40:00Z',
    }),
    buildModule({
      id: 'm_checkin',
      sourceId: 'src_checkin',
      kind: 'url',
      sourceLabel: 'https://modules.example.com/surge/checkin.sgmodule',
      maskedUrl: 'https://modules.example.com/surge/checkin.sgmodule',
      alias: '每日自动签到',
      enabled: true,
      revision: 1,
      rawContent: RAW_CHECKIN,
      customValues: { cron_expr: '0 8 * * *' },
      checkedAt: '2026-12-18T06:15:00Z',
      updatedAt: '2026-12-15T18:00:00Z',
    }),
    buildModule({
      id: 'm_lab_conflict',
      sourceId: 'src_lab_conflict',
      kind: 'text',
      sourceLabel: '手动粘贴',
      alias: '测试规则（待填参数）',
      enabled: true,
      revision: 1,
      rawContent: RAW_LAB_CONFLICT,
      customValues: {},
      checkedAt: '2026-12-18T04:00:00Z',
      updatedAt: '2026-12-18T04:00:00Z',
    }),
  ]

  const modulesById = new Map(modules.map((m) => [m.id, m]))
  const policyAllowlist = ['DIRECT', 'REJECT', 'REJECT-TINY', 'REJECT-DROP', 'PROXY', 'Auto', 'Streaming']

  // Build baseline releases for sub_daily
  const subDailyBase: Subscription = {
    id: 'sub_daily',
    slug: 'daily',
    name: '日常使用',
    platform: 'ios',
    coreVersion: '5.24',
    draftRevision: 4,
    activeReleaseId: 'rel_daily_2',
    autoPublishPolicy: 'manual',
    tokenMask: 'sub_tok_••••8f3a',
    downloadUrlPreview: '/sub/sub_tok_••••8f3a/daily.sgmodule',
    members: [
      { instanceId: 'm_a', position: 0, enabled: true, overrides: {} },
      { instanceId: 'm_b', position: 1, enabled: true, overrides: {} },
      { instanceId: 'm_adguard', position: 2, enabled: true, overrides: {} },
      { instanceId: 'm_rewrite', position: 3, enabled: true, overrides: {} },
      { instanceId: 'm_checkin', position: 4, enabled: true, overrides: {} },
    ],
    lastUpstreamCheckAt: '2026-12-18T06:15:00Z',
    lastPublishedAt: '2026-12-17T21:10:00Z',
    lastDownloadedAt: '2026-12-18T05:42:00Z',
    hasPendingDraft: true,
    createdAt: '2026-12-10T10:00:00Z',
    updatedAt: '2026-12-18T05:30:00Z',
  }

  // Release #1: only m_a (DIRECT) + m_b
  const mA_v1 = { ...modulesById.get('m_a')!, customValues: { policy: 'DIRECT' } }
  const rel1Map = new Map(modulesById)
  rel1Map.set('m_a', mA_v1)
  const rel1Preview = compileSubscriptionPreview({
    subscription: {
      ...subDailyBase,
      members: [
        { instanceId: 'm_a', position: 0, enabled: true, overrides: {} },
        { instanceId: 'm_b', position: 1, enabled: true, overrides: {} },
      ],
    },
    modulesById: rel1Map,
    policyAllowlist,
    nowIso: '2026-12-15T12:00:00Z',
  })

  const relDaily1: ReleaseRecord = {
    id: 'rel_daily_1',
    subscriptionId: 'sub_daily',
    seq: 1,
    sha256: rel1Preview.artifactDigest,
    artifact: rel1Preview.artifact,
    inputSnapshot: [
      {
        instanceId: 'm_a',
        alias: '规则模块 A',
        sourceSha256: mA_v1.sha256,
        enabled: true,
        effectiveArgs: { policy: 'DIRECT' },
      },
      {
        instanceId: 'm_b',
        alias: '规则模块 B',
        sourceSha256: modulesById.get('m_b')!.sha256,
        enabled: true,
        effectiveArgs: { policy: 'DIRECT' },
      },
    ],
    pinned: true,
    createdBy: 'admin',
    createdAt: '2026-12-15T12:00:00Z',
  }

  // Release #2: m_a (REJECT) + m_b + m_adguard + m_rewrite (before m_checkin was added to draft!)
  const rel2Preview = compileSubscriptionPreview({
    subscription: {
      ...subDailyBase,
      members: [
        { instanceId: 'm_a', position: 0, enabled: true, overrides: {} },
        { instanceId: 'm_b', position: 1, enabled: true, overrides: {} },
        { instanceId: 'm_adguard', position: 2, enabled: true, overrides: {} },
        { instanceId: 'm_rewrite', position: 3, enabled: true, overrides: {} },
      ],
    },
    modulesById,
    policyAllowlist,
    nowIso: '2026-12-17T21:10:00Z',
  })

  const relDaily2: ReleaseRecord = {
    id: 'rel_daily_2',
    subscriptionId: 'sub_daily',
    seq: 2,
    sha256: rel2Preview.artifactDigest,
    artifact: rel2Preview.artifact,
    inputSnapshot: [
      {
        instanceId: 'm_a',
        alias: '规则模块 A',
        sourceSha256: modulesById.get('m_a')!.sha256,
        enabled: true,
        effectiveArgs: { policy: 'REJECT' },
      },
      {
        instanceId: 'm_b',
        alias: '规则模块 B',
        sourceSha256: modulesById.get('m_b')!.sha256,
        enabled: true,
        effectiveArgs: { policy: 'DIRECT' },
      },
      {
        instanceId: 'm_adguard',
        alias: '去广告增强 · 信息流净化',
        sourceSha256: modulesById.get('m_adguard')!.sha256,
        enabled: true,
        effectiveArgs: { block_policy: 'REJECT-TINY', video_ads: 'true', api_token: '' },
      },
      {
        instanceId: 'm_rewrite',
        alias: '追踪参数清理 · URL Rewrite',
        sourceSha256: modulesById.get('m_rewrite')!.sha256,
        enabled: true,
        effectiveArgs: { redirect_code: '302' },
      },
    ],
    pinned: false,
    createdBy: 'admin',
    createdAt: '2026-12-17T21:10:00Z',
  }

  // Subscription 2: sub_lab (Release #1 published cleanly, current draft includes m_lab_conflict)
  const subLab: Subscription = {
    id: 'sub_lab',
    slug: 'lab-test',
    name: '测试订阅',
    platform: 'ios',
    coreVersion: '5.24',
    draftRevision: 2,
    activeReleaseId: 'rel_lab_1',
    autoPublishPolicy: 'safe',
    tokenMask: 'sub_tok_••••c91d',
    downloadUrlPreview: '/sub/sub_tok_••••c91d/lab-test.sgmodule',
    members: [
      { instanceId: 'm_a', position: 0, enabled: true, overrides: {} },
      { instanceId: 'm_lab_conflict', position: 1, enabled: true, overrides: {} },
    ],
    lastUpstreamCheckAt: '2026-12-18T06:00:00Z',
    lastPublishedAt: '2026-12-16T08:00:00Z',
    lastDownloadedAt: '2026-12-18T03:12:00Z',
    hasPendingDraft: true,
    createdAt: '2026-12-14T10:00:00Z',
    updatedAt: '2026-12-18T04:05:00Z',
  }

  const relLab1Preview = compileSubscriptionPreview({
    subscription: {
      ...subLab,
      members: [{ instanceId: 'm_a', position: 0, enabled: true, overrides: {} }],
    },
    modulesById,
    policyAllowlist,
    nowIso: '2026-12-16T08:00:00Z',
  })

  const relLab1: ReleaseRecord = {
    id: 'rel_lab_1',
    subscriptionId: 'sub_lab',
    seq: 1,
    sha256: relLab1Preview.artifactDigest,
    artifact: relLab1Preview.artifact,
    inputSnapshot: [
      {
        instanceId: 'm_a',
        alias: '规则模块 A',
        sourceSha256: modulesById.get('m_a')!.sha256,
        enabled: true,
        effectiveArgs: { policy: 'REJECT' },
      },
    ],
    pinned: false,
    createdBy: 'admin',
    createdAt: '2026-12-16T08:00:00Z',
  }

  const apiTokens: ApiTokenRecord[] = [
    {
      id: 'tok_agent_1',
      name: '自动化助手密钥',
      mask: 'mod_tok_••••8a2c',
      scopes: ['read', 'write_draft'],
      expiresAt: '2027-06-01T00:00:00Z',
      revokedAt: null,
      lastUsedAt: '2026-12-18T05:20:00Z',
      createdAt: '2026-12-11T09:00:00Z',
    },
    {
      id: 'tok_legacy_0',
      name: '旧版同步密钥',
      mask: 'mod_tok_••••1f09',
      scopes: ['read', 'publish'],
      expiresAt: null,
      revokedAt: '2026-12-14T15:30:00Z',
      lastUsedAt: '2026-12-13T18:10:00Z',
      createdAt: '2026-12-01T08:00:00Z',
    },
  ]

  const auditEvents: AuditEventRecord[] = [
    {
      id: 'aud_6',
      actor: 'admin',
      action: 'source.check_update',
      targetType: 'module',
      targetId: 'm_adguard',
      targetLabel: '去广告增强',
      outcome: 'success',
      requestId: 'req_98f1a2c3',
      detail: '发现新版本：新增了 1 个广告拦截域名',
      createdAt: '2026-12-18T06:15:00Z',
    },
    {
      id: 'aud_5',
      actor: 'admin',
      action: 'subscription.draft_member_add',
      targetType: 'subscription',
      targetId: 'sub_daily',
      targetLabel: '日常使用',
      outcome: 'success',
      requestId: 'req_77b4c901',
      detail: '把「每日自动签到」加入了「日常使用」，等待发布',
      createdAt: '2026-12-18T05:30:00Z',
    },
    {
      id: 'aud_4',
      actor: 'admin',
      action: 'subscription.release_publish',
      targetType: 'subscription',
      targetId: 'sub_daily',
      targetLabel: '日常使用',
      outcome: 'success',
      requestId: 'req_61e20a84',
      detail: '发布了第 2 版（包含 4 个模块）',
      createdAt: '2026-12-17T21:10:00Z',
    },
    {
      id: 'aud_3',
      actor: 'agent:codex',
      action: 'module.arguments_patch',
      targetType: 'module',
      targetId: 'm_a',
      targetLabel: '基础分流规则 A',
      outcome: 'success',
      requestId: 'req_54a09d12',
      detail: '把策略参数改成了 REJECT',
      createdAt: '2026-12-17T19:45:00Z',
    },
    {
      id: 'aud_2',
      actor: 'admin',
      action: 'subscription.release_publish',
      targetType: 'subscription',
      targetId: 'sub_lab',
      targetLabel: '测试订阅',
      outcome: 'success',
      requestId: 'req_31c88b77',
      detail: '发布了第 1 版',
      createdAt: '2026-12-16T08:00:00Z',
    },
    {
      id: 'aud_1',
      actor: 'admin',
      action: 'token.revoke',
      targetType: 'token',
      targetId: 'tok_legacy_0',
      targetLabel: '旧版同步密钥',
      outcome: 'success',
      requestId: 'req_18d44f02',
      detail: '停用了不再使用的旧密钥',
      createdAt: '2026-12-14T15:30:00Z',
    },
  ]

  return {
    modules,
    subscriptions: [subDailyBase, subLab],
    releasesBySub: {
      sub_daily: [relDaily2, relDaily1],
      sub_lab: [relLab1],
    },
    policyAllowlist,
    apiTokens,
    auditEvents,
    authenticated: true,
  }
}
