import type { ArgumentDef } from '../types/domain'

export interface ParsedArgDoc {
  summary: string
  detail: string
  fullText: string
  options: string[]
}

export interface ParsedArgumentsDesc {
  fullText: string
  generalNotes: string
  byArg: Record<string, ParsedArgDoc>
  matchedCount: number
}

const TREE_LINE_RE = /^\s*[├└│├─]/
const TREE_OPTION_RE = /^\s*[├└│├─]+\s*([^\s:：]+)\s*[:：]/
const ALLOWED_VALUES_RE = /可选值\s*[:：]\s*(.+)$/
const NUMERIC_PREFIX_RE = /^\d+[.、)\s]+/

/**
 * Single-pass decoder for Surge single-line directive escapes (\n, \r\n, \t, \\).
 */
export function decodeSurgeText(raw: string): string {
  if (!raw) return ''
  let out = ''
  for (let i = 0; i < raw.length; i += 1) {
    const ch = raw[i]
    if (ch === '\\' && i + 1 < raw.length) {
      const next = raw[i + 1]
      if (next === 'r' && raw[i + 2] === '\\' && raw[i + 3] === 'n') {
        out += '\n'
        i += 3
        continue
      }
      if (next === 'n' || next === 'r') {
        out += '\n'
        i += 1
        continue
      }
      if (next === 't') {
        out += '  '
        i += 1
        continue
      }
      if (next === '\\') {
        out += '\\'
        i += 1
        continue
      }
    }
    out += ch
  }

  return out
    .replace(/\r\n/g, '\n')
    .replace(/\r/g, '\n')
    .replace(/\n{3,}/g, '\n\n')
    .trim()
}

/**
 * Collapses a Surge description (including literal \n escapes) into a single-line subtitle.
 */
export function formatSingleLineDesc(raw: string): string {
  const decoded = decodeSurgeText(raw)
  if (!decoded) return ''
  return decoded
    .split('\n')
    .map((line) => line.trim())
    .filter(Boolean)
    .join(' · ')
}

function trimBlankEdges(lines: string[]): string[] {
  let start = 0
  let end = lines.length
  while (start < end && lines[start].trim() === '') start += 1
  while (end > start && lines[end - 1].trim() === '') end -= 1
  return lines.slice(start, end)
}

function matchArgHeader(
  line: string,
  sortedNames: string[],
): { name: string; rest: string } | null {
  const trimmed = line.trim()
  if (!trimmed || TREE_LINE_RE.test(trimmed)) return null

  const candidates = [trimmed]
  const stripped = trimmed.replace(NUMERIC_PREFIX_RE, '')
  if (stripped !== trimmed && stripped.length > 0) {
    candidates.push(stripped)
  }

  for (const candidate of candidates) {
    for (const name of sortedNames) {
      if (!candidate.startsWith(name)) continue
      const after = candidate.slice(name.length)
      const m = after.match(/^\s*[:：]\s*(.*)$/)
      if (m) {
        return { name, rest: m[1].trim() }
      }
    }
  }
  return null
}

function extractOptions(lines: string[]): string[] {
  const rawOptions: string[] = []
  for (const line of lines) {
    const treeMatch = line.match(TREE_OPTION_RE)
    if (treeMatch) {
      rawOptions.push(treeMatch[1].trim())
      continue
    }
    const allowedMatch = line.match(ALLOWED_VALUES_RE)
    if (allowedMatch) {
      const rhs = allowedMatch[1].split(/[。\n]/)[0] ?? ''
      for (const part of rhs.split(/[,，/]/)) {
        const val = part.trim()
        if (val) rawOptions.push(val)
      }
    }
  }

  const deduped: string[] = []
  const seen = new Set<string>()
  for (const opt of rawOptions) {
    if (!seen.has(opt)) {
      seen.add(opt)
      deduped.push(opt)
    }
  }

  if (deduped.length < 2 || deduped.length > 8) return []
  if (!deduped.every((opt) => opt.length >= 1 && opt.length <= 24 && !/\s/.test(opt))) {
    return []
  }
  return deduped
}

/**
 * Decodes #!arguments-desc and matches sections against declared argument names.
 */
export function parseArgumentsDesc(rawDesc: string, argNames: string[]): ParsedArgumentsDesc {
  const fullText = decodeSurgeText(rawDesc)
  if (!fullText) {
    return { fullText: '', generalNotes: '', byArg: {}, matchedCount: 0 }
  }

  const sortedNames = Array.from(
    new Set(argNames.map((n) => n.trim()).filter(Boolean)),
  ).sort((a, b) => b.length - a.length)

  const lines = fullText.split('\n')
  const generalLines: string[] = []
  const buckets = new Map<string, string[]>()
  let currentArg: string | null = null

  for (const line of lines) {
    const header = sortedNames.length > 0 ? matchArgHeader(line, sortedNames) : null
    if (header) {
      currentArg = header.name
      if (!buckets.has(currentArg)) {
        buckets.set(currentArg, [])
      }
      if (header.rest) {
        buckets.get(currentArg)!.push(header.rest)
      }
      continue
    }
    if (currentArg) {
      buckets.get(currentArg)!.push(line.trim())
    } else {
      generalLines.push(line.trim())
    }
  }

  const byArg: Record<string, ParsedArgDoc> = {}
  for (const [name, rawLines] of buckets.entries()) {
    const cleaned = trimBlankEdges(rawLines)
    const firstNonEmptyIdx = cleaned.findIndex((l) => l !== '')
    const summary = firstNonEmptyIdx >= 0 ? cleaned[firstNonEmptyIdx] : ''
    const detail =
      firstNonEmptyIdx >= 0
        ? cleaned
            .slice(firstNonEmptyIdx + 1)
            .join('\n')
            .replace(/\n{3,}/g, '\n\n')
            .trim()
        : ''
    const docFullText = cleaned.join('\n').replace(/\n{3,}/g, '\n\n').trim()
    byArg[name] = {
      summary,
      detail,
      fullText: docFullText,
      options: extractOptions(cleaned),
    }
  }

  const generalNotes = trimBlankEdges(generalLines)
    .join('\n')
    .replace(/\n{3,}/g, '\n\n')
    .trim()

  return {
    fullText,
    generalNotes,
    byArg,
    matchedCount: Object.keys(byArg).length,
  }
}

/**
 * Returns quick-pick chip options for an argument based on parsed docs or boolean defaults.
 */
export function getQuickOptionsForArg(def: ArgumentDef, doc?: ParsedArgDoc): string[] {
  if (doc && doc.options.length > 0) {
    return doc.options
  }
  if (def.hasDefault && (def.defaultValue === 'true' || def.defaultValue === 'false')) {
    return ['true', 'false']
  }
  return []
}
