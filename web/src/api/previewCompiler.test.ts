import { describe, expect, it } from 'vitest'
import rawA from '../../../testdata/inputs/a.sgmodule?raw'
import rawB from '../../../testdata/inputs/b.sgmodule?raw'
import goldenDaily from '../../../testdata/golden/daily.sgmodule?raw'
import {
  compileSubscriptionPreview,
  parseModuleSource,
  renderModuleSource,
} from './previewCompiler'
import type { ModuleInstance, Subscription } from '../types/domain'

function makeInstance(id: string, alias: string, raw: string, customValues: Record<string, string> = {}): ModuleInstance {
  const parsed = parseModuleSource(raw)
  return {
    id,
    sourceId: `src_${id}`,
    kind: 'file',
    sourceLabel: `${id}.sgmodule`,
    upstreamName: parsed.upstreamName,
    upstreamDesc: parsed.upstreamDesc,
    argumentsDesc: parsed.argumentsDesc,
    system: parsed.system,
    requirement: parsed.requirement,
    alias,
    enabled: true,
    revision: 1,
    sha256: 'hash',
    rawContent: parsed.normalizedRaw,
    argumentDefs: parsed.argumentDefs,
    customValues,
    sensitiveArgs: [],
    checkedAt: '2026-12-18T00:00:00Z',
    updatedAt: '2026-12-18T00:00:00Z',
  }
}

function makeSub(members: Array<{ instanceId: string; position: number; enabled?: boolean }>): Subscription {
  return {
    id: 'sub_daily',
    slug: 'daily',
    name: 'Modora Daily',
    platform: 'ios',
    coreVersion: '5.24',
    draftRevision: 1,
    activeReleaseId: null,
    autoPublishPolicy: 'manual',
    tokenMask: 'sub_tok_••••1234',
    downloadUrlPreview: '/sub/sub_tok_••••1234/daily.sgmodule',
    members: members.map((m) => ({
      instanceId: m.instanceId,
      position: m.position,
      enabled: m.enabled ?? true,
      overrides: {},
    })),
    lastUpstreamCheckAt: '2026-12-18T00:00:00Z',
    lastPublishedAt: null,
    lastDownloadedAt: null,
    hasPendingDraft: true,
    createdAt: '2026-12-18T00:00:00Z',
    updatedAt: '2026-12-18T00:00:00Z',
  }
}

describe('previewCompiler', () => {
  it('matches Section 5.3 golden output byte-for-byte', () => {
    const modA = makeInstance('m_a', 'A', rawA, { policy: 'REJECT' })
    const modB = makeInstance('m_b', 'B', rawB)
    const sub = makeSub([
      { instanceId: 'm_a', position: 0 },
      { instanceId: 'm_b', position: 1 },
    ])

    const preview = compileSubscriptionPreview({
      subscription: sub,
      modulesById: new Map([
        ['m_a', modA],
        ['m_b', modB],
      ]),
      policyAllowlist: ['DIRECT', 'REJECT'],
    })

    expect(preview.blocked).toBe(false)
    expect(preview.artifact).toBe(goldenDaily)
  })

  it('puts B first when order is swapped and removes A cleanly when unlinked', () => {
    const modA = makeInstance('m_a', 'A', rawA, { policy: 'REJECT' })
    const modB = makeInstance('m_b', 'B', rawB)
    const modulesById = new Map([
      ['m_a', modA],
      ['m_b', modB],
    ])

    const swapped = compileSubscriptionPreview({
      subscription: makeSub([
        { instanceId: 'm_b', position: 0 },
        { instanceId: 'm_a', position: 1 },
      ]),
      modulesById,
      policyAllowlist: ['DIRECT', 'REJECT'],
    })

    const idxB = swapped.artifact.indexOf('DOMAIN,b.example.com,DIRECT')
    const idxA = swapped.artifact.indexOf('DOMAIN,a.example.com,REJECT')
    expect(idxB).toBeGreaterThan(-1)
    expect(idxA).toBeGreaterThan(idxB)

    const removedA = compileSubscriptionPreview({
      subscription: makeSub([{ instanceId: 'm_b', position: 0 }]),
      modulesById,
      policyAllowlist: ['DIRECT', 'REJECT'],
    })
    expect(removedA.artifact).not.toContain('a.example.com')
    expect(removedA.artifact).toContain('DOMAIN,b.example.com,DIRECT')
  })

  it('detects undeclared case-sensitive placeholder {{{Policy}}} with exact line number', () => {
    const badB = rawB.replace('{{{policy}}}', '{{{Policy}}}')
    const modB = makeInstance('m_b', 'B', badB)
    const preview = compileSubscriptionPreview({
      subscription: makeSub([{ instanceId: 'm_b', position: 0 }]),
      modulesById: new Map([['m_b', modB]]),
      policyAllowlist: ['DIRECT', 'REJECT'],
    })

    expect(preview.blocked).toBe(true)
    const undeclared = preview.diagnostics.find((d) => d.code === 'UNDECLARED_ARG')
    expect(undeclared).toBeDefined()
    expect(undeclared?.line).toBe(4)
  })

  it('performs single-pass literal rendering without recursive placeholder expansion', () => {
    const rendered = renderModuleSource(rawA, { policy: '{{{other}}}' })
    expect(rendered).toContain('DOMAIN,a.example.com,{{{other}}}')
  })

  it('blocks duplicate scripts with conflicting definitions and forbidden [Proxy] sections', () => {
    const mod1 = makeInstance(
      'm_1',
      'S1',
      `#!name=S1\n[Script]\njob = type=generic,script-path=https://example.com/1.js\n`,
    )
    const mod2 = makeInstance(
      'm_2',
      'S2',
      `#!name=S2\n[Script]\njob = type=generic,script-path=https://example.com/2.js\n[Proxy]\nBad = direct\n`,
    )

    const preview = compileSubscriptionPreview({
      subscription: makeSub([
        { instanceId: 'm_1', position: 0 },
        { instanceId: 'm_2', position: 1 },
      ]),
      modulesById: new Map([
        ['m_1', mod1],
        ['m_2', mod2],
      ]),
      policyAllowlist: ['DIRECT'],
    })

    expect(preview.blocked).toBe(true)
    expect(preview.diagnostics.some((d) => d.code === 'DUPLICATE_SCRIPT')).toBe(true)
    expect(preview.diagnostics.some((d) => d.code === 'FORBIDDEN_SECTION')).toBe(true)
  })

  it('parses quoted/braced arguments, preserves multi-quoted defaults, and supports Panel and SSID Setting', () => {
    const raw = [
      '#!name=Ext',
      '#!arguments=label:"a,b",pair:"a"\\,"b",pat:{1,3}',
      '[Panel]',
      'Status = script-name=panel, title="OK"',
      '[SSID Setting]',
      '"Home Wi-Fi" suspend=true',
    ].join('\n')
    const parsed = parseModuleSource(raw)
    expect(parsed.invalidArgumentDecls).toHaveLength(0)
    expect(parsed.argumentDefs.map((d) => [d.name, d.defaultValue])).toEqual([
      ['label', 'a,b'],
      ['pair', '"a"\\,"b"'],
      ['pat', '{1,3}'],
    ])
    const mod = makeInstance('m_ext', 'Ext', raw)
    const preview = compileSubscriptionPreview({
      subscription: makeSub([{ instanceId: 'm_ext', position: 0 }]),
      modulesById: new Map([['m_ext', mod]]),
      policyAllowlist: ['DIRECT'],
    })
    expect(preview.blocked).toBe(false)
    expect(preview.artifact).toContain('[Panel]')
    expect(preview.artifact).toContain('[SSID Setting]')
  })

  it('parses and renders dotted, hyphenated, and unicode argument names while rejecting invalid chars', () => {
    const raw = [
      '#!name=BiliStyle',
      '#!arguments=Feed.AD:true,log-level:WARN,隐藏顶栏推荐:0,1. 锁定频道:0',
      '[Script]',
      's1 = type=http-response,script-path=https://example.com/a.js,argument="a={{{Feed.AD}}}&b={{{log-level}}}&c={{{隐藏顶栏推荐}}}&d={{{1. 锁定频道}}}"',
    ].join('\n')
    const parsed = parseModuleSource(raw)
    expect(parsed.invalidArgumentDecls).toHaveLength(0)
    expect(parsed.argumentDefs.map((d) => d.name)).toEqual([
      'Feed.AD',
      'log-level',
      '隐藏顶栏推荐',
      '1. 锁定频道',
    ])
    expect(parsed.argumentDefs.every((d) => d.referencedLines[0] === 4)).toBe(true)

    const rendered = renderModuleSource(raw, {
      'Feed.AD': 'false',
      'log-level': 'DEBUG',
      '隐藏顶栏推荐': '1',
    })
    expect(rendered).toContain('argument="a=false&b=DEBUG&c=1&d=0"')

    for (const bad of ['#!arguments=a=b:1', '#!arguments=bad{name:1', '#!arguments=bad}name:1']) {
      expect(parseModuleSource(bad).invalidArgumentDecls.length).toBeGreaterThan(0)
    }
  })
})
