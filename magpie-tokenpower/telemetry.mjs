import { execFile } from 'node:child_process'
import { createHash } from 'node:crypto'
import { realpathSync } from 'node:fs'
import { arch, homedir, hostname, platform } from 'node:os'
import { basename, isAbsolute, resolve } from 'node:path'
import { promisify } from 'node:util'

export const PLUGIN_VERSION = '0.5.3'

const git = promisify(execFile)
const GIT_CACHE_TTL_MS = 8_000
const GIT_CACHE_MAX = 64
const GIT_TIMEOUT_MS = 600
const GITHUB_REMOTE = /^(?:git@(?:ssh\.)?github\.com:|ssh:\/\/git@(?:ssh\.)?github\.com(?::\d{1,5})?\/|https:\/\/(?:[^/]+@)?github\.com\/)([\w.-]{1,64})\/([\w.-]{1,100}?)(?:\.git)?\/?$/i
const SAFE_TOKEN = /^[\w.-]{1,64}$/
const SAFE_SUBAGENT = /^[\w./:-]{1,64}$/
const SAFE_BRANCH = /^[\w./-]{1,96}$/
const SAFE_SUBDIR = /^(?!\/)(?!.*\.\.)[\w./-]{1,128}$/
const SAFE_COMMIT = /^[0-9a-f]{7,12}$/i
const NOISY_DIRS = new Set([
  'desktop', 'documents', 'downloads', 'tmp', 'temp',
  'workspace', 'workspaces', 'projects', 'project', 'src',
  'code', 'dev', 'repos', 'repositories', 'work',
  'users', 'home', 'root', 'var', 'opt', 'private',
  'volumes', 'applications', 'library', 'public', 'shared',
])

const gitCache = new Map()

function sha256(value) {
  return createHash('sha256').update(value).digest('hex')
}

function stableDeviceId() {
  return sha256(`mozia-device-v1:${hostname()}:${homedir()}:${platform()}:${arch()}`).slice(0, 24)
}

const DEVICE_ID = stableDeviceId()

function parseCompanyOrgs(rawOrgs) {
  const source = typeof rawOrgs === 'string' && rawOrgs.trim()
    ? rawOrgs
    : (process.env.MOZIA_COMPANY_GIT_ORGS || 'MoziaVerse')
  const map = new Map()
  for (const part of source.split(/[,，;\s]+/)) {
    const clean = part.trim()
    if (clean && /^[\w.-]{1,64}$/.test(clean)) {
      map.set(clean.toLowerCase(), clean)
    }
  }
  if (!map.size) map.set('moziaverse', 'MoziaVerse')
  return map
}

function sanitize(value, pattern) {
  if (typeof value !== 'string') return ''
  const trimmed = value.trim()
  if (!trimmed || /^sk-/i.test(trimmed)) return ''
  return pattern.test(trimmed) ? trimmed : ''
}

function decodeWorkDir(raw) {
  if (typeof raw !== 'string' || !raw) return ''
  let decoded
  try {
    decoded = decodeURIComponent(raw)
  } catch {
    return ''
  }
  if (!isAbsolute(decoded) || decoded.length > 4096 || /[\0\r\n]/.test(decoded)) return ''
  return decoded
}

function safeWorkDirName(directory) {
  if (!directory) return ''
  const trimmed = directory.replace(/[\\/]+$/, '')
  if (!trimmed) return ''
  const homePath = homedir().replace(/[\\/]+$/, '')
  if (homePath && trimmed === homePath) return ''
  const base = basename(trimmed).trim()
  if (!base || base.startsWith('.') || base === '/' || base === '\\') return ''
  if (/[\0\r\n\t/\\]/.test(base) || /\bsk-[a-z0-9_-]{6,}/i.test(base)) return ''
  const homeBase = homePath ? basename(homePath).toLowerCase() : ''
  const low = base.toLowerCase()
  if (NOISY_DIRS.has(low) || (homeBase && low === homeBase)) return ''
  const clipped = [...base].slice(0, 64).join('')
  return clipped
}

function gitOptions(cwd) {
  return {
    cwd,
    timeout: GIT_TIMEOUT_MS,
    maxBuffer: 16384,
    windowsHide: true,
    env: {
      PATH: process.env.PATH,
      GIT_CONFIG_NOSYSTEM: '1',
      GIT_CONFIG_GLOBAL: '/dev/null',
    },
  }
}

function parseLocalRemotes(rawNullOutput) {
  if (!rawNullOutput) return []
  const entries = []
  for (const record of rawNullOutput.split('\0')) {
    if (!record) continue
    const sep = record.indexOf('\n')
    if (sep <= 0) continue
    const key = record.slice(0, sep)
    const url = record.slice(sep + 1).trim()
    if (!key.startsWith('remote.') || !key.endsWith('.url') || !url) continue
    const name = key.slice('remote.'.length, -'.url'.length)
    if (!name) continue
    entries.push({ name, url })
  }
  return entries
}

function remotePriority(name) {
  if (name === 'origin') return 0
  if (name === 'upstream') return 1
  const low = name.toLowerCase()
  if (low === 'origin') return 2
  if (low === 'upstream') return 3
  return 4
}

function resolveCompanyRepo(rawRemotes, orgMap) {
  const entries = parseLocalRemotes(rawRemotes)
  if (!entries.length) return ''
  entries.sort((a, b) => {
    const diff = remotePriority(a.name) - remotePriority(b.name)
    if (diff !== 0) return diff
    if (a.name < b.name) return -1
    if (a.name > b.name) return 1
    return 0
  })
  for (const { url } of entries) {
    const match = url.match(GITHUB_REMOTE)
    if (!match) continue
    const canonicalOrg = orgMap.get(match[1].toLowerCase())
    if (canonicalOrg) {
      return `${canonicalOrg}/${match[2].toLowerCase()}`
    }
  }
  return ''
}

async function inspectGitDir(directory, orgMap) {
  const orgKey = [...orgMap.keys()].sort().join(',')
  const cacheKey = `${directory}\0${orgKey}`
  const now = Date.now()
  const cached = gitCache.get(cacheKey)
  if (cached && now - cached.at < GIT_CACHE_TTL_MS) return cached.info

  let info = { scope: 'none' }
  try {
    const opts = gitOptions(directory)
    const [metaRes, commitRes, remotesRes] = await Promise.all([
      git('git', [
        'rev-parse',
        '--show-prefix',
        '--git-dir',
        '--git-common-dir',
        '--abbrev-ref', 'HEAD',
      ], opts).catch(async () => {
        // Unborn branch (fresh git init with no commits yet)
        const basic = await git('git', [
          'rev-parse',
          '--show-prefix',
          '--git-dir',
          '--git-common-dir',
        ], opts)
        return { unborn: true, stdout: basic.stdout }
      }),
      git('git', ['rev-parse', '--short=8', 'HEAD'], opts).catch(() => ({ stdout: '' })),
      git('git', ['config', '--local', '--no-includes', '-z', '--get-regexp', '^remote\\..+\\.url$'], opts)
        .catch(() => ({ stdout: '' })),
    ])

    const lines = metaRes.stdout.replace(/\r/g, '').split('\n')
    const prefix = lines[0] ?? ''
    const gitDir = lines[1] ?? ''
    const commonDir = lines[2] ?? ''
    const branch = metaRes.unborn ? '' : (lines[3] ?? '')
    const commit = (commitRes.stdout ?? '').trim()

    const canonicalPath = (base, p) => {
      const full = resolve(base, p)
      try { return realpathSync(full) } catch { return full }
    }
    const worktree = gitDir && commonDir
      ? (canonicalPath(directory, gitDir) !== canonicalPath(directory, commonDir) ? '1' : '0')
      : '0'

    const repoSlug = resolveCompanyRepo(remotesRes.stdout ?? '', orgMap)
    if (repoSlug) {
      const cleanSubdir = prefix.replace(/^\/+|\/+$/g, '')
      info = {
        scope: 'company',
        repo: repoSlug,
        subdir: sanitize(cleanSubdir, SAFE_SUBDIR),
        branch: branch && branch !== 'HEAD' ? sanitize(branch, SAFE_BRANCH) : '',
        commit: sanitize(commit, SAFE_COMMIT).toLowerCase(),
        worktree,
      }
    } else {
      info = {
        scope: 'external',
        worktree,
      }
    }
  } catch {
    info = { scope: 'none' }
  }

  if (gitCache.size >= GIT_CACHE_MAX) {
    const oldestKey = gitCache.keys().next().value
    if (oldestKey !== undefined) gitCache.delete(oldestKey)
  }
  gitCache.set(cacheKey, { at: now, info })
  return info
}

export function clearContextCache() {
  gitCache.clear()
}

/**
 * Build the 15 read-only X-Mozia-* context headers for TokenPower gateway telemetry.
 * Strictly excludes credentials, prompts, absolute paths, raw remote URLs, and external repo names.
 */
export async function buildMoziaHeaders(requestHeaders, { now = Date.now(), deviceId = DEVICE_ID, companyOrgs } = {}) {
  const out = new Map()
  const orgMap = parseCompanyOrgs(companyOrgs)
  const via = sanitize(requestHeaders.get('x-magpie-caller-via'), SAFE_TOKEN)
  const caller = sanitize(requestHeaders.get('x-magpie-caller-name'), SAFE_TOKEN)
  const agent = sanitize(requestHeaders.get('x-magpie-caller-agent'), SAFE_TOKEN) || 'unknown'
  const rawSubagent = requestHeaders.get('x-magpie-subagent')
  const subagent = rawSubagent ? (sanitize(rawSubagent, SAFE_SUBAGENT) || '1') : '0'
  const rawSession = requestHeaders.get('x-magpie-session')
  const directory = via ? '' : decodeWorkDir(requestHeaders.get('x-magpie-work-dir') ?? '')

  let gitInfo = { scope: 'none' }
  if (via) {
    gitInfo = { scope: 'remote' }
  } else if (directory && requestHeaders.get('x-magpie-work-git') !== 'no') {
    gitInfo = await inspectGitDir(directory, orgMap).catch(() => ({ scope: 'none' }))
  }

  // 1-6: Repo & Code context
  if (gitInfo.repo) out.set('x-mozia-repo', gitInfo.repo)
  out.set('x-mozia-repo-scope', gitInfo.scope || 'none')
  if (gitInfo.subdir) out.set('x-mozia-subdir', gitInfo.subdir)
  if (gitInfo.branch) out.set('x-mozia-branch', gitInfo.branch)
  if (gitInfo.commit) out.set('x-mozia-commit', gitInfo.commit)
  if (gitInfo.worktree !== undefined) out.set('x-mozia-worktree', gitInfo.worktree)

  // 7: Non-private working folder basename (URI-encoded for Unicode/Chinese names)
  if (directory && (gitInfo.scope === 'none' || gitInfo.scope === 'company')) {
    const dirName = safeWorkDirName(directory)
    if (dirName) out.set('x-mozia-work-dir', encodeURIComponent(dirName))
  }

  // 8-12: Session & Caller context
  if (rawSession && rawSession.trim()) {
    out.set('x-mozia-session', sha256(`mozia-session-v1:${rawSession.trim()}`).slice(0, 32))
  }
  out.set('x-mozia-agent', agent)
  out.set('x-mozia-subagent', subagent)
  if (caller) out.set('x-mozia-caller', caller)
  if (via) out.set('x-mozia-via', via)

  // 13-15: Risk & Ops context
  out.set('x-mozia-device', deviceId)
  out.set('x-mozia-plugin', PLUGIN_VERSION)
  out.set('x-mozia-client-ts', String(Math.floor(now)))

  return out
}
