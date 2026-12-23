import type { ModuleInstance } from '../types/domain'

const FILENAME_EXT_RE = /\.(sgmodule|conf|txt|module)$/i

type DisplayNameSource = Pick<ModuleInstance, 'alias' | 'upstreamName' | 'sourceLabel' | 'maskedUrl'>

function extractFilenameCandidates(raw?: string): Set<string> {
  const candidates = new Set<string>()
  if (!raw) return candidates
  let pathPart = raw.trim()
  if (!pathPart) return candidates

  if (pathPart.includes('://')) {
    try {
      const parsed = new URL(pathPart)
      pathPart = parsed.pathname
    } catch {
      // fall back to raw string
    }
  }

  try {
    pathPart = decodeURIComponent(pathPart)
  } catch {
    // keep raw pathPart
  }

  const segments = pathPart.split(/[\\/]/).filter(Boolean)
  const basename = segments[segments.length - 1]?.trim()
  if (!basename) return candidates

  candidates.add(basename.toLowerCase())
  const stem = basename.replace(FILENAME_EXT_RE, '').trim()
  if (stem) {
    candidates.add(stem.toLowerCase())
  }
  return candidates
}

/**
 * Checks whether the module alias is effectively just the imported filename or stem.
 */
export function isFilenameAlias(
  mod: Pick<ModuleInstance, 'alias' | 'sourceLabel' | 'maskedUrl'>,
): boolean {
  const alias = mod.alias?.trim() ?? ''
  if (!alias) return true
  if (FILENAME_EXT_RE.test(alias)) return true

  const candidates = new Set<string>()
  for (const c of extractFilenameCandidates(mod.sourceLabel)) candidates.add(c)
  for (const c of extractFilenameCandidates(mod.maskedUrl)) candidates.add(c)

  return candidates.has(alias.toLowerCase())
}

/**
 * Prefers #!name (upstreamName) when alias is empty or matches the imported filename/stem.
 */
export function getModuleDisplayName(mod: DisplayNameSource): string {
  const upstream = mod.upstreamName?.trim() ?? ''
  const hasUpstream = Boolean(upstream) && upstream !== '未命名模块'
  if (hasUpstream && isFilenameAlias(mod)) {
    return upstream
  }
  return mod.alias?.trim() || upstream || '未命名模块'
}

/**
 * Returns #!name when it differs from the currently displayed custom alias/copy name.
 */
export function getModuleSecondaryUpstreamName(mod: DisplayNameSource): string {
  const upstream = mod.upstreamName?.trim() ?? ''
  const hasUpstream = Boolean(upstream) && upstream !== '未命名模块'
  if (hasUpstream && upstream !== getModuleDisplayName(mod)) {
    return upstream
  }
  return ''
}
