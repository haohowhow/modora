import type {
  ArgumentDef,
  DiagnosticItem,
  DiffLine,
  ModuleInstance,
  PreviewChangeSummary,
  ReleaseRecord,
  RiskItem,
  Subscription,
  SubscriptionPreview,
} from '../types/domain'

const SUPPORTED_SECTIONS = [
  'General',
  'Rule',
  'URL Rewrite',
  'Header Rewrite',
  'Body Rewrite',
  'Map Local',
  'Host',
  'Script',
  'MITM',
  'Panel',
  'SSID Setting',
] as const

const FORBIDDEN_SECTIONS = new Set(['Proxy', 'Proxy Group'])
const FORBIDDEN_MITM_KEYS = new Set(['ca-p12', 'ca-passphrase'])
const ARG_NAME_RE = /^[^\x00-\x1f\x7f{}:,"'\\=]+$/
const PLACEHOLDER_RE = /\{\{\{([^{}]+)\}\}\}/g

function splitTopLevelComma(s: string): string[] {
  const parts: string[] = []
  let cur = ''
  let quote: string | null = null
  let escaped = false
  let braceDepth = 0
  let atTokenStart = true
  for (const ch of s) {
    if (quote) {
      cur += ch
      if (escaped) {
        escaped = false
        continue
      }
      if (ch === '\\') {
        escaped = true
        continue
      }
      if (ch === quote) quote = null
      continue
    }
    if (escaped) {
      cur += ch
      escaped = false
      atTokenStart = false
      continue
    }
    if (ch === '\\') {
      escaped = true
      cur += ch
      atTokenStart = false
    } else if (ch === '"' || (ch === "'" && atTokenStart)) {
      quote = ch
      cur += ch
      atTokenStart = false
    } else if (ch === '{') {
      braceDepth += 1
      cur += ch
      atTokenStart = false
    } else if (ch === '}') {
      if (braceDepth > 0) braceDepth -= 1
      cur += ch
      atTokenStart = false
    } else if (ch === ',' && braceDepth === 0) {
      parts.push(cur)
      cur = ''
      atTokenStart = true
    } else if (ch === ':' || ch === '=') {
      cur += ch
      atTokenStart = true
    } else if (ch === ' ' || ch === '\t') {
      cur += ch
    } else {
      cur += ch
      atTokenStart = false
    }
  }
  parts.push(cur)
  return parts
}

function unquoteDefaultValue(raw: string): string {
  const trimmed = raw.trim()
  if (trimmed.length < 2) return raw
  const quote = trimmed[0]
  if ((quote !== '"' && quote !== "'") || trimmed[trimmed.length - 1] !== quote) return raw
  let out = ''
  let escaped = false
  for (let i = 1; i < trimmed.length - 1; i += 1) {
    const ch = trimmed[i]
    if (escaped) {
      out += ch === quote || ch === '\\' ? ch : `\\${ch}`
      escaped = false
      continue
    }
    if (ch === '\\') {
      escaped = true
      continue
    }
    if (ch === quote) return raw
    out += ch
  }
  return escaped ? raw : out
}

export interface ParsedLine {
  lineNumber: number
  raw: string
  trimmed: string
  section: string | null
  isComment: boolean
}

export interface PlaceholderRef {
  name: string
  lineNumber: number
  section: string | null
}

export interface ParsedModule {
  normalizedRaw: string
  upstreamName: string
  upstreamDesc: string
  argumentsDesc: string
  system?: string
  requirement?: string
  argumentDefs: ArgumentDef[]
  invalidArgumentDecls: Array<{ raw: string; line: number }>
  placeholders: PlaceholderRef[]
  lines: ParsedLine[]
  sectionsPresent: string[]
}

/**
 * Pure synchronous SHA-256 implementation for deterministic browser & Node digesting.
 */
export function sha256Hex(input: string): string {
  const bytes = new TextEncoder().encode(input)
  const k = [
    0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5,
    0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174,
    0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
    0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967,
    0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
    0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
    0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
    0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2,
  ]
  const h = [
    0x6a09e667, 0xbb67ae85, 0x3c6ef372, 0xa54ff53a, 0x510e527f, 0x9b05688c, 0x1f83d9ab, 0x5be0cd19,
  ]

  const bitLen = bytes.length * 8
  const paddedLen = Math.ceil((bytes.length + 9) / 64) * 64
  const padded = new Uint8Array(paddedLen)
  padded.set(bytes)
  padded[bytes.length] = 0x80
  const view = new DataView(padded.buffer)
  view.setUint32(paddedLen - 8, Math.floor(bitLen / 0x100000000), false)
  view.setUint32(paddedLen - 4, bitLen >>> 0, false)

  const w = new Uint32Array(64)
  for (let offset = 0; offset < paddedLen; offset += 64) {
    for (let i = 0; i < 16; i += 1) {
      w[i] = view.getUint32(offset + i * 4, false)
    }
    for (let i = 16; i < 64; i += 1) {
      const s0 = rotr(w[i - 15], 7) ^ rotr(w[i - 15], 18) ^ (w[i - 15] >>> 3)
      const s1 = rotr(w[i - 2], 17) ^ rotr(w[i - 2], 19) ^ (w[i - 2] >>> 10)
      w[i] = (w[i - 16] + s0 + w[i - 7] + s1) >>> 0
    }

    let [a, b, c, d, e, f, g, hh] = h
    for (let i = 0; i < 64; i += 1) {
      const S1 = rotr(e, 6) ^ rotr(e, 11) ^ rotr(e, 25)
      const ch = (e & f) ^ (~e & g)
      const temp1 = (hh + S1 + ch + k[i] + w[i]) >>> 0
      const S0 = rotr(a, 2) ^ rotr(a, 13) ^ rotr(a, 22)
      const maj = (a & b) ^ (a & c) ^ (b & c)
      const temp2 = (S0 + maj) >>> 0

      hh = g
      g = f
      f = e
      e = (d + temp1) >>> 0
      d = c
      c = b
      b = a
      a = (temp1 + temp2) >>> 0
    }

    h[0] = (h[0] + a) >>> 0
    h[1] = (h[1] + b) >>> 0
    h[2] = (h[2] + c) >>> 0
    h[3] = (h[3] + d) >>> 0
    h[4] = (h[4] + e) >>> 0
    h[5] = (h[5] + f) >>> 0
    h[6] = (h[6] + g) >>> 0
    h[7] = (h[7] + hh) >>> 0
  }

  return h.map((v) => v.toString(16).padStart(8, '0')).join('')
}

function rotr(value: number, bits: number): number {
  return (value >>> bits) | (value << (32 - bits))
}

export function normalizeSourceText(raw: string): string {
  const withoutBom = raw.startsWith('\uFEFF') ? raw.slice(1) : raw
  return withoutBom.replace(/\r\n/g, '\n').replace(/\r/g, '\n')
}

export function parseModuleSource(raw: string): ParsedModule {
  const normalizedRaw = normalizeSourceText(raw)
  const rawLines = normalizedRaw.split('\n')

  let upstreamName = ''
  let upstreamDesc = ''
  let argumentsDesc = ''
  let system: string | undefined
  let requirement: string | undefined
  const argDeclOrder: string[] = []
  const argDeclMap = new Map<string, { hasDefault: boolean; defaultValue?: string }>()
  const invalidArgumentDecls: Array<{ raw: string; line: number }> = []
  const placeholders: PlaceholderRef[] = []
  const lines: ParsedLine[] = []
  const sectionsPresentSet = new Set<string>()
  let currentSection: string | null = null

  rawLines.forEach((lineText, idx) => {
    const lineNumber = idx + 1
    const trimmed = lineText.trim()

    if (trimmed.startsWith('#!')) {
      const directive = trimmed.slice(2)
      const eqIdx = directive.indexOf('=')
      if (eqIdx > 0) {
        const key = directive.slice(0, eqIdx).trim().toLowerCase()
        const value = directive.slice(eqIdx + 1)
        switch (key) {
          case 'name':
            upstreamName = value.trim()
            break
          case 'desc':
            upstreamDesc = value.trim()
            break
          case 'arguments-desc':
            argumentsDesc = value.trim()
            break
          case 'system':
            system = value.trim()
            break
          case 'requirement':
            requirement = value.trim()
            break
          case 'arguments': {
            const parts = splitTopLevelComma(value)
            for (const part of parts) {
              const entry = part.trim()
              if (!entry) continue
              const colonIdx = entry.indexOf(':')
              const name = (colonIdx >= 0 ? entry.slice(0, colonIdx) : entry).trim()
              if (!ARG_NAME_RE.test(name)) {
                invalidArgumentDecls.push({ raw: entry, line: lineNumber })
                continue
              }
              const hasDefault = colonIdx >= 0
              let defaultValue = hasDefault ? entry.slice(colonIdx + 1) : undefined
              if (defaultValue !== undefined) {
                defaultValue = unquoteDefaultValue(defaultValue)
              }
              if (!argDeclMap.has(name)) {
                argDeclOrder.push(name)
              }
              argDeclMap.set(name, { hasDefault, defaultValue })
            }
            break
          }
          default:
            break
        }
      }
      lines.push({
        lineNumber,
        raw: lineText,
        trimmed,
        section: currentSection,
        isComment: true,
      })
      return
    }

    const sectionMatch = trimmed.match(/^\[([^\]]+)\]$/)
    if (sectionMatch) {
      currentSection = sectionMatch[1].trim()
      sectionsPresentSet.add(currentSection)
      lines.push({
        lineNumber,
        raw: lineText,
        trimmed,
        section: currentSection,
        isComment: false,
      })
      return
    }

    const isComment = trimmed === '' || trimmed.startsWith('#') || trimmed.startsWith('//') || trimmed.startsWith(';')
    if (!isComment) {
      let match: RegExpExecArray | null
      PLACEHOLDER_RE.lastIndex = 0
      while ((match = PLACEHOLDER_RE.exec(lineText)) !== null) {
        placeholders.push({
          name: match[1],
          lineNumber,
          section: currentSection,
        })
      }
    }

    lines.push({
      lineNumber,
      raw: lineText,
      trimmed,
      section: currentSection,
      isComment,
    })
  })

  const refsByArg = new Map<string, number[]>()
  for (const ref of placeholders) {
    const arr = refsByArg.get(ref.name) ?? []
    if (!arr.includes(ref.lineNumber)) {
      arr.push(ref.lineNumber)
    }
    refsByArg.set(ref.name, arr)
  }

  const argumentDefs: ArgumentDef[] = argDeclOrder.map((name) => {
    const decl = argDeclMap.get(name)!
    const referencedLines = refsByArg.get(name) ?? []
    const suggestedSensitive = /(token|secret|password|apikey|api_key|cookie|auth)/i.test(name)
    return {
      name,
      hasDefault: decl.hasDefault,
      defaultValue: decl.defaultValue,
      referencedLines,
      required: !decl.hasDefault && referencedLines.length > 0,
      suggestedSensitive,
    }
  })

  return {
    normalizedRaw,
    upstreamName: upstreamName || '未命名模块',
    upstreamDesc,
    argumentsDesc,
    system,
    requirement,
    argumentDefs,
    invalidArgumentDecls,
    placeholders,
    lines,
    sectionsPresent: Array.from(sectionsPresentSet),
  }
}

/**
 * Single-pass literal replacement of declared {{{arg}}} placeholders.
 */
export function renderModuleSource(raw: string, values: Record<string, string>): string {
  const parsed = parseModuleSource(raw)
  const declared = new Map(parsed.argumentDefs.map((def) => [def.name, def]))
  const lines = parsed.normalizedRaw.split('\n')

  return lines
    .map((line) => {
      const trimmed = line.trim()
      if (trimmed.startsWith('#!') || trimmed.startsWith('#') || trimmed.startsWith('//') || trimmed.startsWith(';')) {
        return line
      }
      return line.replace(PLACEHOLDER_RE, (full, name: string) => {
        const def = declared.get(name)
        if (!def) {
          return full
        }
        if (Object.prototype.hasOwnProperty.call(values, name)) {
          return values[name]
        }
        if (def.hasDefault && def.defaultValue !== undefined) {
          return def.defaultValue
        }
        return full
      })
    })
    .join('\n')
}

export function computeDiff(oldText: string, newText: string): DiffLine[] {
  const oldLines = normalizeSourceText(oldText).split('\n')
  const newLines = normalizeSourceText(newText).split('\n')

  if (oldLines.length === 1 && oldLines[0] === '') {
    oldLines.pop()
  }
  if (newLines.length === 1 && newLines[0] === '') {
    newLines.pop()
  }

  const m = oldLines.length
  const n = newLines.length
  const dp: number[][] = Array.from({ length: m + 1 }, () => new Array<number>(n + 1).fill(0))

  for (let i = m - 1; i >= 0; i -= 1) {
    for (let j = n - 1; j >= 0; j -= 1) {
      if (oldLines[i] === newLines[j]) {
        dp[i][j] = dp[i + 1][j + 1] + 1
      } else {
        dp[i][j] = Math.max(dp[i + 1][j], dp[i][j + 1])
      }
    }
  }

  const result: DiffLine[] = []
  let i = 0
  let j = 0
  let oldNum = 1
  let newNum = 1

  while (i < m && j < n) {
    if (oldLines[i] === newLines[j]) {
      result.push({
        type: 'context',
        oldLine: oldNum,
        newLine: newNum,
        text: oldLines[i],
      })
      i += 1
      j += 1
      oldNum += 1
      newNum += 1
    } else if (dp[i + 1][j] >= dp[i][j + 1]) {
      result.push({
        type: 'remove',
        oldLine: oldNum,
        text: oldLines[i],
      })
      i += 1
      oldNum += 1
    } else {
      result.push({
        type: 'add',
        newLine: newNum,
        text: newLines[j],
      })
      j += 1
      newNum += 1
    }
  }

  while (i < m) {
    result.push({
      type: 'remove',
      oldLine: oldNum,
      text: oldLines[i],
    })
    i += 1
    oldNum += 1
  }

  while (j < n) {
    result.push({
      type: 'add',
      newLine: newNum,
      text: newLines[j],
    })
    j += 1
    newNum += 1
  }

  return result
}

interface CompileParams {
  subscription: Subscription
  modulesById: Map<string, ModuleInstance>
  activeRelease?: ReleaseRecord | null
  policyAllowlist: string[]
  previewId?: string
  nowIso?: string
}

interface ScriptSeen {
  rhs: string
  instanceId: string
  alias: string
  line: number
}

interface HostSeen {
  value: string
  instanceId: string
  alias: string
  line: number
}

interface GeneralSeen {
  value: string
  instanceId: string
  alias: string
  line: number
}

function extractRulePolicy(line: string): string | null {
  const withoutInlineComment = line.split('//')[0]?.trim() ?? ''
  if (!withoutInlineComment) return null
  const parts = withoutInlineComment.split(',').map((p) => p.trim())
  if (parts.length < 2) return null
  if (parts[0].toUpperCase() === 'FINAL') {
    return parts[1] || null
  }
  if (parts.length >= 3) {
    return parts[2] || null
  }
  return null
}

function extractArtifactSets(artifact: string): {
  rules: string[]
  mitmHostnames: string[]
  scripts: Array<{ name: string; isCron: boolean; line: string }>
} {
  const rules: string[] = []
  const mitmHostnames: string[] = []
  const scripts: Array<{ name: string; isCron: boolean; line: string }> = []

  let section: string | null = null
  for (const rawLine of normalizeSourceText(artifact).split('\n')) {
    const line = rawLine.trim()
    if (!line || line.startsWith('#') || line.startsWith('//') || line.startsWith(';')) continue
    const secMatch = line.match(/^\[([^\]]+)\]$/)
    if (secMatch) {
      section = secMatch[1].trim()
      continue
    }
    if (section === 'Rule' || section === 'URL Rewrite' || section === 'Header Rewrite' || section === 'Body Rewrite' || section === 'Map Local') {
      rules.push(line)
    } else if (section === 'MITM') {
      const m = line.match(/^hostname\s*=\s*(?:%APPEND%\s*|%INSERT%\s*)?(.+)$/i)
      if (m) {
        for (const host of m[1].split(',')) {
          const h = host.trim()
          if (h && !mitmHostnames.includes(h)) mitmHostnames.push(h)
        }
      }
    } else if (section === 'Script') {
      const eqIdx = line.indexOf('=')
      if (eqIdx > 0) {
        const name = line.slice(0, eqIdx).trim()
        const rhs = line.slice(eqIdx + 1)
        const isCron = /\btype\s*=\s*cron\b/i.test(rhs)
        scripts.push({ name, isCron, line })
      }
    }
  }

  return { rules, mitmHostnames, scripts }
}

export function compileSubscriptionPreview(params: CompileParams): SubscriptionPreview {
  const { subscription, modulesById, activeRelease, policyAllowlist } = params
  const now = params.nowIso ?? new Date().toISOString()
  const expiresAt = new Date(Date.parse(now) + 15 * 60 * 1000).toISOString()

  const diagnostics: DiagnosticItem[] = []
  const risks: RiskItem[] = []
  const sectionBuckets = new Map<string, string[]>()
  for (const sec of SUPPORTED_SECTIONS) {
    sectionBuckets.set(sec, [])
  }

  const mitmAppendHosts: string[] = []
  const mitmAppendSet = new Set<string>()
  const mitmOtherLines: string[] = []
  let sawMitmAppend = false
  let sawMitmNonAppendHostname = false

  const seenScripts = new Map<string, ScriptSeen>()
  const seenHosts = new Map<string, HostSeen>()
  const seenGeneral = new Map<string, GeneralSeen>()

  const orderedMembers = [...subscription.members].sort((a, b) => a.position - b.position)
  const snapshotInputs: Array<{
    instanceId: string
    alias: string
    sourceSha256: string
    enabled: boolean
    effectiveArgs: Record<string, string>
  }> = []

  const changedArguments: PreviewChangeSummary['changedArguments'] = []
  const prevSnapMap = new Map(
    (activeRelease?.inputSnapshot ?? []).map((item) => [item.instanceId, item]),
  )

  let activeMemberCount = 0

  for (const member of orderedMembers) {
    const instance = modulesById.get(member.instanceId)
    if (!instance) continue

    const effectiveArgs: Record<string, string> = {}
    const parsed = parseModuleSource(instance.rawContent)
    const declaredMap = new Map(parsed.argumentDefs.map((def) => [def.name, def]))

    for (const def of parsed.argumentDefs) {
      if (Object.prototype.hasOwnProperty.call(member.overrides, def.name)) {
        effectiveArgs[def.name] = member.overrides[def.name]
      } else if (Object.prototype.hasOwnProperty.call(instance.customValues, def.name)) {
        effectiveArgs[def.name] = instance.customValues[def.name]
      } else if (def.hasDefault && def.defaultValue !== undefined) {
        effectiveArgs[def.name] = def.defaultValue
      }
    }

    snapshotInputs.push({
      instanceId: instance.id,
      alias: instance.alias,
      sourceSha256: instance.sha256,
      enabled: member.enabled && instance.enabled,
      effectiveArgs,
    })

    if (!member.enabled || !instance.enabled) {
      continue
    }
    activeMemberCount += 1

    const prevSnap = prevSnapMap.get(instance.id)
    if (prevSnap) {
      const allArgNames = new Set([
        ...Object.keys(prevSnap.effectiveArgs),
        ...Object.keys(effectiveArgs),
      ])
      for (const argName of allArgNames) {
        if (prevSnap.effectiveArgs[argName] !== effectiveArgs[argName]) {
          changedArguments.push({
            instanceAlias: instance.alias,
            argName,
            from: prevSnap.effectiveArgs[argName],
            to: effectiveArgs[argName],
          })
        }
      }
    }

    // Check invalid argument declarations
    for (const badDecl of parsed.invalidArgumentDecls) {
      diagnostics.push({
        id: `diag-${instance.id}-badarg-${badDecl.line}`,
        code: 'INVALID_ARG_DECL',
        severity: 'error',
        instanceId: instance.id,
        instanceAlias: instance.alias,
        section: 'Metadata',
        line: badDecl.line,
        message: `参数声明「${badDecl.raw}」格式不对，参数名不能为空且不能包含花括号、引号、等号或控制字符，且不能有未闭合的引号或花括号。`,
        suggestion: '等待模块作者修复，或联系作者确认参数名称。',
      })
    }

    // Validate effective values against newline / NUL
    for (const [argName, val] of Object.entries(effectiveArgs)) {
      if (/[\r\n\0]/.test(val)) {
        diagnostics.push({
          id: `diag-${instance.id}-badval-${argName}`,
          code: 'INVALID_ARG_VALUE',
          severity: 'error',
          instanceId: instance.id,
          instanceAlias: instance.alias,
          section: 'Arguments',
          line: declaredMap.get(argName)?.referencedLines[0] ?? 1,
          message: `参数「${argName}」里包含换行或特殊控制字符，不能写入配置。`,
          suggestion: '去掉多余的换行符后再重新保存。',
        })
      }
    }

    // Validate placeholder references
    const reportedMissing = new Set<string>()
    for (const ref of parsed.placeholders) {
      const def = declaredMap.get(ref.name)
      if (!def) {
        diagnostics.push({
          id: `diag-${instance.id}-undeclared-${ref.name}-${ref.lineNumber}`,
          code: 'UNDECLARED_ARG',
          severity: 'error',
          instanceId: instance.id,
          instanceAlias: instance.alias,
          section: ref.section ?? 'Body',
          line: ref.lineNumber,
          message: `第 ${ref.lineNumber} 行写成了 {{{${ref.name}}}}，和模块声明的参数名对不上（注意区分大小写）。`,
          suggestion: '点击「看源码」检查拼写，或先暂时关闭此模块。',
        })
        continue
      }
      if (!Object.prototype.hasOwnProperty.call(effectiveArgs, ref.name) && !reportedMissing.has(ref.name)) {
        reportedMissing.add(ref.name)
        diagnostics.push({
          id: `diag-${instance.id}-missing-${ref.name}`,
          code: 'MISSING_REQUIRED_ARG',
          severity: 'error',
          instanceId: instance.id,
          instanceAlias: instance.alias,
          section: ref.section ?? 'Body',
          line: ref.lineNumber,
          message: `必填参数「${ref.name}」还没有填写，且模块没有提供默认值。`,
          suggestion: `点击「去填参数」补上 ${ref.name}，不需要值时可点“留空”。`,
        })
      }
    }

    // Check sensitive value leakage into artifact
    for (const sensName of instance.sensitiveArgs) {
      if (
        Object.prototype.hasOwnProperty.call(effectiveArgs, sensName) &&
        effectiveArgs[sensName] !== '' &&
        declaredMap.get(sensName)?.referencedLines.length
      ) {
        risks.push({
          id: `risk-sens-${instance.id}-${sensName}`,
          code: 'SENSITIVE_ARG_IN_ARTIFACT',
          title: `含密钥类参数：${instance.alias} · ${sensName}`,
          detail: '这个参数会明文写进订阅文件里，请勿把订阅链接发给他人。',
          instanceAlias: instance.alias,
        })
      }
    }

    // Render and inspect lines per section
    const renderedText = renderModuleSource(instance.rawContent, effectiveArgs)
    const renderedLines = renderedText.split('\n')

    let currentSec: string | null = null
    for (let idx = 0; idx < renderedLines.length; idx += 1) {
      const lineNum = idx + 1
      const rawLine = renderedLines[idx]
      const trimmed = rawLine.trim()
      if (!trimmed || trimmed.startsWith('#') || trimmed.startsWith('//') || trimmed.startsWith(';')) {
        continue
      }
      const secMatch = trimmed.match(/^\[([^\]]+)\]$/)
      if (secMatch) {
        currentSec = secMatch[1].trim()
        if (FORBIDDEN_SECTIONS.has(currentSec)) {
          diagnostics.push({
            id: `diag-${instance.id}-forbid-${currentSec}-${lineNum}`,
            code: 'FORBIDDEN_SECTION',
            severity: 'error',
            instanceId: instance.id,
            instanceAlias: instance.alias,
            section: currentSec,
            line: lineNum,
            message: `模块里包含了不允许合并的 [${currentSec}] 节点。`,
            suggestion: '订阅模块不能自带代理或策略组，请先关闭或移出该模块。',
          })
        } else if (!SUPPORTED_SECTIONS.includes(currentSec as (typeof SUPPORTED_SECTIONS)[number])) {
          diagnostics.push({
            id: `diag-${instance.id}-unsup-${currentSec}-${lineNum}`,
            code: 'UNSUPPORTED_SECTION',
            severity: 'error',
            instanceId: instance.id,
            instanceAlias: instance.alias,
            section: currentSec,
            line: lineNum,
            message: `暂不支持合并 [${currentSec}] 节点。`,
            suggestion: '目前支持常规规则、重写、Map Local、脚本、Host、MITM 和 General 配置。',
          })
        }
        continue
      }

      if (!currentSec || FORBIDDEN_SECTIONS.has(currentSec)) continue
      if (!SUPPORTED_SECTIONS.includes(currentSec as (typeof SUPPORTED_SECTIONS)[number])) continue

      if (currentSec === 'Rule') {
        const policy = extractRulePolicy(trimmed)
        if (policy && policyAllowlist.length > 0 && !policyAllowlist.includes(policy)) {
          diagnostics.push({
            id: `diag-${instance.id}-policy-${lineNum}`,
            code: 'UNKNOWN_POLICY',
            severity: 'warning',
            instanceId: instance.id,
            instanceAlias: instance.alias,
            section: 'Rule',
            line: lineNum,
            message: `规则用到的策略「${policy}」不在你的常用策略清单里。`,
            suggestion: '如果 Surge 主配置里已有这个策略可忽略此提醒，也可以去「设置 → 常用策略名」里加上它。',
          })
        }
        sectionBuckets.get('Rule')!.push(trimmed)
      } else if (currentSec === 'Script') {
        const eqIdx = trimmed.indexOf('=')
        if (eqIdx > 0) {
          const scriptName = trimmed.slice(0, eqIdx).trim()
          const rhs = trimmed.slice(eqIdx + 1).trim()
          const prev = seenScripts.get(scriptName)
          if (prev && prev.rhs !== rhs) {
            diagnostics.push({
              id: `diag-${instance.id}-script-${scriptName}-${lineNum}`,
              code: 'DUPLICATE_SCRIPT',
              severity: 'error',
              instanceId: instance.id,
              instanceAlias: instance.alias,
              section: 'Script',
              line: lineNum,
              related: `和「${prev.alias}」第 ${prev.line} 行同名冲突`,
              message: `脚本「${scriptName}」在两个模块里都有定义且内容不同，为防互相覆盖已暂停发布。`,
              suggestion: '去「包含的模块」里暂时关闭其中一个模块即可。',
            })
          } else if (!prev) {
            seenScripts.set(scriptName, {
              rhs,
              instanceId: instance.id,
              alias: instance.alias,
              line: lineNum,
            })
            sectionBuckets.get('Script')!.push(trimmed)
          }
        } else {
          sectionBuckets.get('Script')!.push(trimmed)
        }
      } else if (currentSec === 'Host') {
        const eqIdx = trimmed.indexOf('=')
        if (eqIdx > 0) {
          const hostKey = trimmed.slice(0, eqIdx).trim()
          const hostVal = trimmed.slice(eqIdx + 1).trim()
          const prev = seenHosts.get(hostKey)
          if (prev && prev.value !== hostVal) {
            diagnostics.push({
              id: `diag-${instance.id}-host-${hostKey}-${lineNum}`,
              code: 'HOST_CONFLICT',
              severity: 'error',
              instanceId: instance.id,
              instanceAlias: instance.alias,
              section: 'Host',
              line: lineNum,
              related: `和「${prev.alias}」第 ${prev.line} 行指向不一致`,
              message: `域名「${hostKey}」在两个模块里指向了不同的 IP/目标：${prev.value} 与 ${hostVal}。`,
              suggestion: '关闭其中冲突的模块即可继续发布。',
            })
          } else if (!prev) {
            seenHosts.set(hostKey, {
              value: hostVal,
              instanceId: instance.id,
              alias: instance.alias,
              line: lineNum,
            })
            sectionBuckets.get('Host')!.push(trimmed)
          }
        } else {
          sectionBuckets.get('Host')!.push(trimmed)
        }
      } else if (currentSec === 'General') {
        const eqIdx = trimmed.indexOf('=')
        if (eqIdx > 0) {
          const genKey = trimmed.slice(0, eqIdx).trim()
          const genVal = trimmed.slice(eqIdx + 1).trim()
          const prev = seenGeneral.get(genKey)
          if (prev && prev.value !== genVal) {
            diagnostics.push({
              id: `diag-${instance.id}-general-${genKey}-${lineNum}`,
              code: 'GENERAL_CONFLICT',
              severity: 'error',
              instanceId: instance.id,
              instanceAlias: instance.alias,
              section: 'General',
              line: lineNum,
              related: `和「${prev.alias}」第 ${prev.line} 行设置冲突`,
              message: `通用设置「${genKey}」在两个模块里写了不同值，无法自动合并。`,
              suggestion: '关闭其中冲突的模块即可继续发布。',
            })
          } else if (!prev) {
            seenGeneral.set(genKey, {
              value: genVal,
              instanceId: instance.id,
              alias: instance.alias,
              line: lineNum,
            })
            sectionBuckets.get('General')!.push(trimmed)
          }
        }
      } else if (currentSec === 'MITM') {
        const eqIdx = trimmed.indexOf('=')
        if (eqIdx > 0) {
          const key = trimmed.slice(0, eqIdx).trim().toLowerCase()
          const rhs = trimmed.slice(eqIdx + 1).trim()
          if (FORBIDDEN_MITM_KEYS.has(key)) {
            diagnostics.push({
              id: `diag-${instance.id}-mitm-ca-${lineNum}`,
              code: 'MITM_FORBIDDEN_FIELD',
              severity: 'error',
              instanceId: instance.id,
              instanceAlias: instance.alias,
              section: 'MITM',
              line: lineNum,
              message: `模块不允许修改 HTTPS 根证书字段「${key}」。`,
              suggestion: '根证书请在手机 Surge 本机设置中管理，请关闭或移出该模块。',
            })
            continue
          }
          if (key === 'hostname') {
            if (rhs.startsWith('%APPEND%')) {
              sawMitmAppend = true
              const listStr = rhs.slice('%APPEND%'.length).trim()
              for (const item of listStr.split(',')) {
                const host = item.trim()
                if (host && !mitmAppendSet.has(host)) {
                  mitmAppendSet.add(host)
                  mitmAppendHosts.push(host)
                }
              }
            } else {
              sawMitmNonAppendHostname = true
              mitmOtherLines.push(trimmed)
            }
            if (sawMitmAppend && sawMitmNonAppendHostname) {
              diagnostics.push({
                id: `diag-${instance.id}-mitm-mix-${lineNum}`,
                code: 'MITM_MIXED_OPERATOR',
                severity: 'error',
                instanceId: instance.id,
                instanceAlias: instance.alias,
                section: 'MITM',
                line: lineNum,
                message: '两个模块的 MITM 域名写法不兼容（一个追加、一个覆盖），无法安全合并。',
                suggestion: '暂时关闭其中使用非 %APPEND% 写法的模块即可。',
              })
            }
          } else {
            mitmOtherLines.push(trimmed)
          }
        }
      } else {
        sectionBuckets.get(currentSec)!.push(trimmed)
      }
    }
  }

  if (mitmAppendHosts.length > 0) {
    sectionBuckets.get('MITM')!.push(`hostname = %APPEND% ${mitmAppendHosts.join(', ')}`)
  }
  for (const extra of mitmOtherLines) {
    if (!sectionBuckets.get('MITM')!.includes(extra)) {
      sectionBuckets.get('MITM')!.push(extra)
    }
  }

  // Build deterministic artifact matching testdata/golden/daily.sgmodule byte-for-byte
  const outBlocks: string[] = [`#!name=${subscription.name}`]
  for (const sec of SUPPORTED_SECTIONS) {
    const entries = sectionBuckets.get(sec) ?? []
    if (entries.length === 0) continue
    outBlocks.push('')
    outBlocks.push(`[${sec}]`)
    outBlocks.push(...entries)
  }
  const artifact = `${outBlocks.join('\n')}\n`

  if (activeMemberCount === 0 || outBlocks.length === 1) {
    risks.push({
      id: 'risk-empty-module',
      code: 'EMPTY_MODULE',
      title: '当前订阅为空（没有任何启用的规则）',
      detail: '清空发布前，建议确认你的 Surge 版本支持空模块，或先在手机 Surge 里关闭这个聚合模块。',
    })
  }

  const prevArtifact = activeRelease?.artifact ?? ''
  const diffLines = computeDiff(prevArtifact, artifact)

  const prevSets = extractArtifactSets(prevArtifact)
  const nextSets = extractArtifactSets(artifact)

  const prevRuleSet = new Set(prevSets.rules)
  const nextRuleSet = new Set(nextSets.rules)
  const prevMitmSet = new Set(prevSets.mitmHostnames)
  const nextMitmSet = new Set(nextSets.mitmHostnames)
  const prevScriptMap = new Map(prevSets.scripts.map((s) => [s.name, s]))
  const nextScriptMap = new Map(nextSets.scripts.map((s) => [s.name, s]))

  const addedRules = nextSets.rules.filter((r) => !prevRuleSet.has(r))
  const removedRules = prevSets.rules.filter((r) => !nextRuleSet.has(r))
  const addedMitmHostnames = nextSets.mitmHostnames.filter((h) => !prevMitmSet.has(h))
  const removedMitmHostnames = prevSets.mitmHostnames.filter((h) => !nextMitmSet.has(h))
  const addedScripts = nextSets.scripts.filter((s) => !prevScriptMap.has(s.name)).map((s) => s.name)
  const removedScripts = prevSets.scripts.filter((s) => !nextScriptMap.has(s.name)).map((s) => s.name)
  const cronScripts = nextSets.scripts.filter((s) => s.isCron).map((s) => s.name)

  if (addedMitmHostnames.length > 0 && activeRelease) {
    risks.push({
      id: 'risk-expand-mitm',
      code: 'EXPAND_MITM',
      title: `新增了 ${addedMitmHostnames.length} 个需要 HTTPS 解密的域名`,
      detail: `涉及域名：${addedMitmHostnames.join(', ')}`,
    })
  }
  if (addedScripts.length > 0 && activeRelease) {
    risks.push({
      id: 'risk-new-script',
      code: 'NEW_SCRIPT',
      title: `新增了可执行脚本（${addedScripts.join(', ')}）`,
      detail: '新脚本会修改匹配到的请求或响应，请确认你信任该模块来源。',
    })
  }
  const addedCron = nextSets.scripts
    .filter((s) => s.isCron && !prevScriptMap.has(s.name))
    .map((s) => s.name)
  if (addedCron.length > 0 && activeRelease) {
    risks.push({
      id: 'risk-new-cron',
      code: 'NEW_CRON',
      title: `新增了定时后台任务（${addedCron.join(', ')}）`,
      detail: '定时脚本会按周期在后台自动运行。',
    })
  }

  const inputDigest = sha256Hex(
    JSON.stringify({
      subscriptionId: subscription.id,
      name: subscription.name,
      draftRevision: subscription.draftRevision,
      policyAllowlist,
      snapshotInputs,
    }),
  )
  const artifactDigest = sha256Hex(artifact)
  const blocked = diagnostics.some((d) => d.severity === 'error')
  const unchangedFromActive = Boolean(activeRelease && activeRelease.sha256 === artifactDigest)

  return {
    id: params.previewId ?? `prev_${inputDigest.slice(0, 12)}`,
    subscriptionId: subscription.id,
    draftRevision: subscription.draftRevision,
    inputDigest,
    artifactDigest,
    artifact,
    diffLines,
    changeSummary: {
      addedRules,
      removedRules,
      addedMitmHostnames,
      removedMitmHostnames,
      addedScripts,
      removedScripts,
      cronScripts,
      changedArguments,
    },
    diagnostics,
    risks,
    unchangedFromActive,
    blocked,
    expiresAt,
    createdAt: now,
  }
}
