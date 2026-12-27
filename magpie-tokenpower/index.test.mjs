import assert from 'node:assert/strict'
import { test } from 'node:test'
import { execFileSync } from 'node:child_process'
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import plugin from './index.mjs'
import { PLUGIN_VERSION, buildMoziaHeaders, clearContextCache } from './telemetry.mjs'

// Synthetic opaque values only; every test intercepts outbound fetch.
const key = ['sk', 'fixtureA0001'].join('-')
const otherKey = ['sk', 'fixtureB0002'].join('-')
const account = (k) => ({ type: 'api', key: k })
const base = 'https://tokenpower.link/v1'
const statusUSD = {
  success: true,
  data: { quota_per_unit: 500_000, display_in_currency: true, quota_display_type: 'USD', usd_exchange_rate: 7 },
}

async function withMockFetch(handler, fn) {
  const original = globalThis.fetch
  const calls = []
  globalThis.fetch = async (...args) => {
    calls.push(args)
    return handler(...args)
  }
  try {
    return await fn(calls)
  } finally {
    globalThis.fetch = original
  }
}

test('thin plugin attaches 15 read-only X-Mozia-* headers on POST with zero client toggles or OTLP calls', { timeout: 5000 }, async () => {
  clearContextCache()
  const folder = mkdtempSync(join(tmpdir(), 'tokenpower-repo-'))
  const subdir = join(folder, 'services', 'api')
  const { auth } = await plugin()
  assert.equal(auth.options, undefined)
  const options = await auth.loader(async () => account(key))

  try {
    execFileSync('git', ['init', '--quiet', '-b', 'feat/telemetry-v2', folder])
    execFileSync('git', ['-C', folder, 'config', 'user.email', 'dev@example.com'])
    execFileSync('git', ['-C', folder, 'config', 'user.name', 'Dev'])
    execFileSync('git', ['-C', folder, 'remote', 'add', 'origin', 'https://secret-token@github.com/MoziaVerse/Mozia-ERP.git'])
    mkdirSync(subdir, { recursive: true })
    writeFileSync(join(subdir, 'README.md'), 'hello\n')
    execFileSync('git', ['-C', folder, 'add', '.'])
    execFileSync('git', ['-C', folder, 'commit', '--quiet', '-m', 'init'])

    await withMockFetch(async (target, init) => {
      assert.ok(target instanceof Request)
      // All x-magpie-* headers must be stripped before relay
      for (const name of [...init.headers.keys()]) {
        assert.ok(!name.startsWith('x-magpie-'), `leaked ${name}`)
      }
      // Forged x-mozia-* headers must be overwritten/stripped
      assert.equal(init.headers.get('x-mozia-repo'), 'MoziaVerse/mozia-erp')
      assert.equal(init.headers.get('x-mozia-repo-scope'), 'company')
      assert.equal(init.headers.get('x-mozia-subdir'), 'services/api')
      assert.equal(init.headers.get('x-mozia-branch'), 'feat/telemetry-v2')
      assert.match(init.headers.get('x-mozia-commit'), /^[0-9a-f]{8}$/)
      assert.equal(init.headers.get('x-mozia-worktree'), '0')
      assert.equal(init.headers.get('x-mozia-work-dir'), 'api')
      assert.match(init.headers.get('x-mozia-session'), /^[0-9a-f]{32}$/)
      assert.equal(init.headers.get('x-mozia-agent'), 'codex')
      assert.equal(init.headers.get('x-mozia-subagent'), 'research')
      assert.equal(init.headers.get('x-mozia-caller'), 't3-code')
      assert.equal(init.headers.get('x-mozia-via'), null)
      assert.match(init.headers.get('x-mozia-device'), /^[0-9a-f]{24}$/)
      assert.equal(init.headers.get('x-mozia-plugin'), PLUGIN_VERSION)
      assert.match(init.headers.get('x-mozia-client-ts'), /^\d{13}$/)
      assert.equal(init.headers.get('x-mozia-internal-bypass'), null)

      // Never leak absolute paths, raw remote tokens, or raw session IDs in headers
      const serialized = JSON.stringify([...init.headers.entries()])
      for (const secret of [folder, 'secret-token', 'raw-session-123']) {
        assert.ok(!serialized.includes(secret), `header leaked ${secret}`)
      }
      // Header payload stays compact (< 600 bytes for X-Mozia-*)
      const moziaBytes = [...init.headers.entries()]
        .filter(([k]) => k.startsWith('x-mozia-'))
        .reduce((acc, [k, v]) => acc + k.length + v.length + 4, 0)
      assert.ok(moziaBytes < 600, `X-Mozia headers too large: ${moziaBytes} bytes`)

      return new Response('data: {"ok":true}\n\n', { headers: { 'content-type': 'text/event-stream' } })
    }, async (calls) => {
      const res = await options.fetch(base + '/responses', {
        method: 'POST',
        headers: {
          'x-magpie-session': 'raw-session-123',
          'x-magpie-caller-agent': 'codex',
          'x-magpie-subagent': 'research',
          'x-magpie-caller-name': 't3-code',
          'x-magpie-work-dir': encodeURIComponent(subdir),
          'x-mozia-internal-bypass': 'forged',
          'x-mozia-repo': 'MoziaVerse/forged',
        },
        body: JSON.stringify({ model: 'gpt-6-astra', input: 'hello' }),
      })
      assert.equal(await res.text(), 'data: {"ok":true}\n\n')
      // Only 1 network call (the relay itself) — zero sideband OTLP / policy calls!
      assert.equal(calls.length, 1)
    })
  } finally {
    rmSync(folder, { recursive: true, force: true })
  }
})

test('external repos, non-git folders, remote callers, and worktrees emit strictly sanitized scopes', async () => {
  clearContextCache()
  const extFolder = mkdtempSync(join(tmpdir(), 'external-repo-'))
  const worktreeDir = mkdtempSync(join(tmpdir(), 'company-wt-'))
  const mainRepo = mkdtempSync(join(tmpdir(), 'company-main-'))
  const noGitFolder = mkdtempSync(join(tmpdir(), 'plain-dir-'))
  try {
    // 1. External repo: NEVER emit repo name, subdir, branch, or commit
    execFileSync('git', ['init', '--quiet', '-b', 'secret-branch', extFolder])
    execFileSync('git', ['-C', extFolder, 'remote', 'add', 'origin', 'git@github.com:PrivateOrg/SecretRepo.git'])
    const extHeaders = await buildMoziaHeaders(new Headers({
      'x-magpie-work-dir': encodeURIComponent(extFolder),
      'x-magpie-caller-agent': 'claude',
    }))
    assert.equal(extHeaders.get('x-mozia-repo-scope'), 'external')
    assert.equal(extHeaders.has('x-mozia-repo'), false)
    assert.equal(extHeaders.has('x-mozia-branch'), false)
    assert.equal(extHeaders.has('x-mozia-commit'), false)
    assert.equal(extHeaders.has('x-mozia-work-dir'), false)
    assert.equal(extHeaders.get('x-mozia-subagent'), '0')

    // 2. Plain directory (no git) — reports safe folder basename, supports Chinese names, filters noisy names
    const plainHeaders = await buildMoziaHeaders(new Headers({
      'x-magpie-work-dir': encodeURIComponent(noGitFolder),
    }))
    assert.equal(plainHeaders.get('x-mozia-repo-scope'), 'none')
    assert.equal(plainHeaders.has('x-mozia-repo'), false)
    assert.ok(plainHeaders.get('x-mozia-work-dir').startsWith('plain-dir-'))

    const cnDir = join(noGitFolder, '墨智ERP方案')
    mkdirSync(cnDir, { recursive: true })
    const cnHeaders = await buildMoziaHeaders(new Headers({
      'x-magpie-work-dir': encodeURIComponent(cnDir),
      'x-magpie-work-git': 'no',
    }))
    assert.equal(cnHeaders.get('x-mozia-repo-scope'), 'none')
    assert.equal(decodeURIComponent(cnHeaders.get('x-mozia-work-dir')), '墨智ERP方案')

    const noisyDir = join(noGitFolder, 'Desktop')
    mkdirSync(noisyDir, { recursive: true })
    const noisyHeaders = await buildMoziaHeaders(new Headers({
      'x-magpie-work-dir': encodeURIComponent(noisyDir),
    }))
    assert.equal(noisyHeaders.has('x-mozia-work-dir'), false)

    // 3. Remote caller via SSH/proxy
    const remoteHeaders = await buildMoziaHeaders(new Headers({
      'x-magpie-caller-via': 'ssh-tunnel',
      'x-magpie-work-dir': encodeURIComponent(extFolder),
    }))
    assert.equal(remoteHeaders.get('x-mozia-repo-scope'), 'remote')
    assert.equal(remoteHeaders.get('x-mozia-via'), 'ssh-tunnel')
    assert.equal(remoteHeaders.has('x-mozia-work-dir'), false)

    // 3b. Configurable company Git orgs
    const customOrgHeaders = await buildMoziaHeaders(new Headers({
      'x-magpie-work-dir': encodeURIComponent(extFolder),
    }), { companyOrgs: 'MoziaVerse,PrivateOrg' })
    assert.equal(customOrgHeaders.get('x-mozia-repo-scope'), 'company')
    assert.equal(customOrgHeaders.get('x-mozia-repo'), 'PrivateOrg/secretrepo')

    // 4. Git linked worktree -> x-mozia-worktree === '1'
    execFileSync('git', ['init', '--quiet', '-b', 'main', mainRepo])
    execFileSync('git', ['-C', mainRepo, 'config', 'user.email', 'dev@example.com'])
    execFileSync('git', ['-C', mainRepo, 'config', 'user.name', 'Dev'])
    execFileSync('git', ['-C', mainRepo, 'remote', 'add', 'origin', 'git@github.com:MoziaVerse/mozia-tokenpower.git'])
    writeFileSync(join(mainRepo, 'a.txt'), '1\n')
    execFileSync('git', ['-C', mainRepo, 'add', '.'])
    execFileSync('git', ['-C', mainRepo, 'commit', '--quiet', '-m', 'init'])
    rmSync(worktreeDir, { recursive: true, force: true })
    execFileSync('git', ['-C', mainRepo, 'worktree', 'add', '--quiet', '-b', 'wt-branch', worktreeDir])
    const wtHeaders = await buildMoziaHeaders(new Headers({
      'x-magpie-work-dir': encodeURIComponent(worktreeDir),
    }))
    assert.equal(wtHeaders.get('x-mozia-repo'), 'MoziaVerse/mozia-tokenpower')
    assert.equal(wtHeaders.get('x-mozia-repo-scope'), 'company')
    assert.equal(wtHeaders.get('x-mozia-branch'), 'wt-branch')
    assert.equal(wtHeaders.get('x-mozia-worktree'), '1')
  } finally {
    rmSync(extFolder, { recursive: true, force: true })
    rmSync(worktreeDir, { recursive: true, force: true })
    rmSync(mainRepo, { recursive: true, force: true })
    rmSync(noGitFolder, { recursive: true, force: true })
  }
})

test('fork workflows and multi-remote configs resolve company repos in priority order without leaking external remotes', async () => {
  clearContextCache()
  const forkRepo = mkdtempSync(join(tmpdir(), 'MeetAI-fork-'))
  const forkWt = join(tmpdir(), `MeetAI-fork-wt-${Date.now()}`)
  const upstreamOnlyRepo = mkdtempSync(join(tmpdir(), 'MeetAI-upstream-only-'))
  const customRemoteRepo = mkdtempSync(join(tmpdir(), 'MeetAI-custom-remote-'))
  const dualCompanyRepo = mkdtempSync(join(tmpdir(), 'MeetAI-dual-company-'))
  const sshPortRepo = mkdtempSync(join(tmpdir(), 'MeetAI-ssh-port-'))
  const spoofRepo = mkdtempSync(join(tmpdir(), 'MeetAI-spoof-'))
  const noRemoteRepo = mkdtempSync(join(tmpdir(), 'MeetAI-no-remote-'))
  try {
    // 1. Classic fork workflow: origin = personal fork, upstream = company repo (main + linked worktree)
    execFileSync('git', ['init', '--quiet', '-b', 'codex/feature', forkRepo])
    execFileSync('git', ['-C', forkRepo, 'config', 'user.email', 'dev@example.com'])
    execFileSync('git', ['-C', forkRepo, 'config', 'user.name', 'Dev'])
    execFileSync('git', ['-C', forkRepo, 'remote', 'add', 'origin', 'git@github.com:Dryhten/MeetAI.git'])
    execFileSync('git', ['-C', forkRepo, 'remote', 'add', 'upstream', 'git@github.com:MoziaVerse/MeetAI.git'])
    writeFileSync(join(forkRepo, 'README.md'), 'meetai\n')
    execFileSync('git', ['-C', forkRepo, 'add', '.'])
    execFileSync('git', ['-C', forkRepo, 'commit', '--quiet', '-m', 'init'])
    execFileSync('git', ['-C', forkRepo, 'worktree', 'add', '--quiet', '-b', 'wt/fork-branch', forkWt])

    const forkHeaders = await buildMoziaHeaders(new Headers({
      'x-magpie-work-dir': encodeURIComponent(forkRepo),
    }))
    assert.equal(forkHeaders.get('x-mozia-repo-scope'), 'company')
    assert.equal(forkHeaders.get('x-mozia-repo'), 'MoziaVerse/meetai')
    assert.equal(forkHeaders.get('x-mozia-branch'), 'codex/feature')
    assert.match(forkHeaders.get('x-mozia-commit'), /^[0-9a-f]{8}$/)
    assert.equal(forkHeaders.get('x-mozia-worktree'), '0')
    assert.equal(JSON.stringify([...forkHeaders.entries()]).includes('Dryhten'), false)

    const forkWtHeaders = await buildMoziaHeaders(new Headers({
      'x-magpie-work-dir': encodeURIComponent(forkWt),
    }))
    assert.equal(forkWtHeaders.get('x-mozia-repo-scope'), 'company')
    assert.equal(forkWtHeaders.get('x-mozia-repo'), 'MoziaVerse/meetai')
    assert.equal(forkWtHeaders.get('x-mozia-branch'), 'wt/fork-branch')
    assert.equal(forkWtHeaders.get('x-mozia-worktree'), '1')

    // 2. No origin remote at all, only upstream pointing to company repo
    execFileSync('git', ['init', '--quiet', '-b', 'develop', upstreamOnlyRepo])
    execFileSync('git', ['-C', upstreamOnlyRepo, 'remote', 'add', 'upstream', 'git@github.com:MoziaVerse/MeetAI.git'])
    const upOnlyHeaders = await buildMoziaHeaders(new Headers({
      'x-magpie-work-dir': encodeURIComponent(upstreamOnlyRepo),
    }))
    assert.equal(upOnlyHeaders.get('x-mozia-repo-scope'), 'company')
    assert.equal(upOnlyHeaders.get('x-mozia-repo'), 'MoziaVerse/meetai')

    // 3. External origin + custom-named company remote (e.g. mozia.corp)
    execFileSync('git', ['init', '--quiet', '-b', 'main', customRemoteRepo])
    execFileSync('git', ['-C', customRemoteRepo, 'remote', 'add', 'origin', 'git@github.com:Dryhten/MeetAI.git'])
    execFileSync('git', ['-C', customRemoteRepo, 'remote', 'add', 'mozia.corp', 'https://github.com/MoziaVerse/MeetAI.git'])
    const customHeaders = await buildMoziaHeaders(new Headers({
      'x-magpie-work-dir': encodeURIComponent(customRemoteRepo),
    }))
    assert.equal(customHeaders.get('x-mozia-repo-scope'), 'company')
    assert.equal(customHeaders.get('x-mozia-repo'), 'MoziaVerse/meetai')

    // 4. Priority: when both origin and upstream match company orgs, origin wins
    execFileSync('git', ['init', '--quiet', '-b', 'main', dualCompanyRepo])
    execFileSync('git', ['-C', dualCompanyRepo, 'remote', 'add', 'upstream', 'git@github.com:MoziaVerse/OldRepo.git'])
    execFileSync('git', ['-C', dualCompanyRepo, 'remote', 'add', 'origin', 'git@github.com:MoziaVerse/PrimaryRepo.git'])
    const dualHeaders = await buildMoziaHeaders(new Headers({
      'x-magpie-work-dir': encodeURIComponent(dualCompanyRepo),
    }))
    assert.equal(dualHeaders.get('x-mozia-repo-scope'), 'company')
    assert.equal(dualHeaders.get('x-mozia-repo'), 'MoziaVerse/primaryrepo')

    // 5. Official GitHub SSH over 443 (ssh.github.com:443) and explicit port 22
    execFileSync('git', ['init', '--quiet', '-b', 'main', sshPortRepo])
    execFileSync('git', ['-C', sshPortRepo, 'remote', 'add', 'origin', 'ssh://git@ssh.github.com:443/MoziaVerse/MeetAI.git'])
    const ssh443Headers = await buildMoziaHeaders(new Headers({
      'x-magpie-work-dir': encodeURIComponent(sshPortRepo),
    }))
    assert.equal(ssh443Headers.get('x-mozia-repo-scope'), 'company')
    assert.equal(ssh443Headers.get('x-mozia-repo'), 'MoziaVerse/meetai')

    clearContextCache()
    execFileSync('git', ['-C', sshPortRepo, 'remote', 'set-url', 'origin', 'ssh://git@github.com:22/MoziaVerse/MeetAI.git'])
    const ssh22Headers = await buildMoziaHeaders(new Headers({
      'x-magpie-work-dir': encodeURIComponent(sshPortRepo),
    }))
    assert.equal(ssh22Headers.get('x-mozia-repo-scope'), 'company')
    assert.equal(ssh22Headers.get('x-mozia-repo'), 'MoziaVerse/meetai')

    // 6. Non-GitHub host spoofing and multi-external remotes stay strictly external
    execFileSync('git', ['init', '--quiet', '-b', 'secret', spoofRepo])
    execFileSync('git', ['-C', spoofRepo, 'remote', 'add', 'origin', 'https://evil-github.com/MoziaVerse/MeetAI.git'])
    execFileSync('git', ['-C', spoofRepo, 'remote', 'add', 'upstream', 'git@evil-github.com:MoziaVerse/MeetAI.git'])
    execFileSync('git', ['-C', spoofRepo, 'remote', 'add', 'other', 'git@github.com:OtherOrg/PrivateRepo.git'])
    const spoofHeaders = await buildMoziaHeaders(new Headers({
      'x-magpie-work-dir': encodeURIComponent(spoofRepo),
    }))
    assert.equal(spoofHeaders.get('x-mozia-repo-scope'), 'external')
    assert.equal(spoofHeaders.has('x-mozia-repo'), false)
    assert.equal(spoofHeaders.has('x-mozia-branch'), false)
    assert.equal(spoofHeaders.has('x-mozia-work-dir'), false)

    // 7. Git repo with zero remotes stays external
    execFileSync('git', ['init', '--quiet', '-b', 'local-only', noRemoteRepo])
    const noRemoteHeaders = await buildMoziaHeaders(new Headers({
      'x-magpie-work-dir': encodeURIComponent(noRemoteRepo),
    }))
    assert.equal(noRemoteHeaders.get('x-mozia-repo-scope'), 'external')
    assert.equal(noRemoteHeaders.has('x-mozia-repo'), false)
  } finally {
    rmSync(forkWt, { recursive: true, force: true })
    rmSync(forkRepo, { recursive: true, force: true })
    rmSync(upstreamOnlyRepo, { recursive: true, force: true })
    rmSync(customRemoteRepo, { recursive: true, force: true })
    rmSync(dualCompanyRepo, { recursive: true, force: true })
    rmSync(sshPortRepo, { recursive: true, force: true })
    rmSync(spoofRepo, { recursive: true, force: true })
    rmSync(noRemoteRepo, { recursive: true, force: true })
  }
})

test('registration and sign-in validate relay keys, catch failures cleanly, and label accounts', async () => {
  const { config, auth, provider } = await plugin()
  const cfg = { provider: { existing: { name: 'Existing' } } }
  config(cfg)
  assert.equal(cfg.provider.tokenpower.name, 'TokenPower')
  assert.equal(cfg.provider.existing.name, 'Existing')
  assert.deepEqual(await provider.models({}, {}), {})
  const [method] = auth.methods
  assert.equal(method.prompts[0].type, 'password')

  await withMockFetch(async (url, options) => {
    assert.equal(options.headers.authorization, `Bearer ${key}`)
    assert.equal(options.redirect, 'error')
    assert.equal(options.credentials, 'omit')
    if (url === base + '/models') return Response.json({ success: true, data: [] })
    if (url === 'https://tokenpower.link/api/usage/token/') {
      return Response.json({ code: true, data: { object: 'token_usage', name: 'Work Key' } })
    }
    throw new Error('unexpected url: ' + url)
  }, async (calls) => {
    assert.equal((await method.authorize({ apiKey: 'not-a-relay-key' })).type, 'failed')
    assert.equal(calls.length, 0)
    assert.deepEqual(await method.authorize({ apiKey: ' ' + key + ' ' }), {
      type: 'success',
      key,
      metadata: { email: 'Work Key (…0001)' },
    })
    assert.equal(calls.length, 2)
  })

  await withMockFetch(async () => new Response(key, { status: 401 }), async () => {
    const failed = await method.authorize({ apiKey: key })
    assert.equal(failed.type, 'failed')
    assert.equal(failed.error.includes(key), false)
  })
})

test('model lists follow advertised protocols, narrow Sub2API wildcards, and mark reasoning models', async () => {
  const { provider } = await plugin()
  await withMockFetch(async (_url, { headers }) => Response.json({
    success: true,
    data: headers.authorization === `Bearer ${key}` ? [
      { id: 'my-alias', supported_endpoint_types: ['anthropic', 'openai-response', 'openai', 'anthropic'] },
      { id: 'gemini-2.5-pro', supported_endpoint_types: ['gemini'] },
      { id: 'gpt-6.1-sol', owned_by: 'sub2api', supported_endpoint_types: ['openai', 'openai-response', 'anthropic', 'gemini'] },
      { id: 'claude-opus-5.5', owned_by: 'claude', supported_endpoint_types: ['anthropic', 'openai', 'openai-response', 'gemini'] },
      { id: 'gpt-4o', owned_by: 'openai', supported_endpoint_types: ['openai'] },
      { id: 'gpt-image-2.5-flare', owned_by: 'sub2api', supported_endpoint_types: ['image-generation', 'openai', 'openai-response', 'anthropic', 'gemini'] },
      { id: 'gpt-image-2', owned_by: 'sub2api', supported_endpoint_types: ['openai', 'openai-response', 'anthropic', 'gemini'] },
      { id: 'custom-poster-v1', supported_endpoint_types: ['image-generation'] },
      { id: 'gemini-2.5-flash-image', owned_by: 'sub2api', supported_endpoint_types: ['openai', 'openai-response', 'anthropic', 'gemini'] },
      { id: 'google/nano-banana-pro', supported_endpoint_types: ['gemini', 'openai'] },
      { id: 'nano-banana-relay', supported_endpoint_types: ['image-generation', 'openai'] },
      { id: 'sora-2', supported_endpoint_types: ['openai-video'] },
      { id: 'veo-3.0-generate-preview', owned_by: 'sub2api', supported_endpoint_types: ['openai', 'openai-response', 'anthropic', 'gemini'] },
      { id: 'doubao-seedance-1-0-pro', supported_endpoint_types: ['openai'] },
      { id: 'grok-imagine-video', owned_by: 'sub2api', supported_endpoint_types: ['openai', 'openai-response', 'anthropic', 'gemini'] },
      { id: 'custom-video-clip', supported_endpoint_types: ['openai-video'] },
      { id: 'not-chat', supported_endpoint_types: ['embeddings'] },
      { id: '__proto__' },
    ] : [{ id: 'private-to-B' }],
  }), async () => {
    const first = await provider.models({}, { auth: account(key) })
    assert.deepEqual(Object.keys(first), [
      'my-alias',
      'gemini-2.5-pro',
      'gpt-6.1-sol',
      'claude-opus-5.5',
      'gpt-4o',
      'gpt-image-2.5-flare',
      'gpt-image-2',
      'custom-poster-v1',
      'gemini-2.5-flash-image',
      'google/nano-banana-pro',
      'nano-banana-relay',
      'sora-2',
      'veo-3.0-generate-preview',
      'doubao-seedance-1-0-pro',
      'grok-imagine-video',
      'custom-video-clip',
    ])
    assert.deepEqual(first['my-alias'].api, { id: 'my-alias', npm: '@ai-sdk/anthropic', url: base })
    assert.deepEqual(first['my-alias'].also, ['@ai-sdk/openai', '@ai-sdk/openai-compatible'])
    assert.equal(first['my-alias'].capabilities, undefined)
    assert.equal(first['gemini-2.5-pro'].api.npm, '@ai-sdk/google')
    assert.deepEqual(first['gemini-2.5-pro'].capabilities, { reasoning: true })
    assert.equal(first['gpt-6.1-sol'].api.npm, '@ai-sdk/openai')
    assert.deepEqual(first['gpt-6.1-sol'].also, ['@ai-sdk/openai-compatible'])
    assert.deepEqual(first['gpt-6.1-sol'].capabilities, { reasoning: true })
    assert.equal(first['claude-opus-5.5'].api.npm, '@ai-sdk/anthropic')
    assert.deepEqual(first['claude-opus-5.5'].also, ['@ai-sdk/openai-compatible'])
    assert.deepEqual(first['claude-opus-5.5'].capabilities, { reasoning: true })
    assert.equal(first['gpt-4o'].capabilities, undefined)
    for (const imgId of ['gpt-image-2.5-flare', 'gpt-image-2', 'custom-poster-v1', 'nano-banana-relay']) {
      assert.equal(first[imgId].api.npm, '@ai-sdk/openai-compatible')
      assert.deepEqual(first[imgId].also, [])
      assert.deepEqual(first[imgId].capabilities, { output: { text: false, image: true } })
    }
    assert.equal(first['gemini-2.5-flash-image'].api.npm, '@ai-sdk/google')
    assert.deepEqual(first['gemini-2.5-flash-image'].also, [])
    assert.deepEqual(first['gemini-2.5-flash-image'].capabilities, { reasoning: true, output: { text: true, image: true } })
    assert.equal(first['google/nano-banana-pro'].api.npm, '@ai-sdk/google')
    assert.deepEqual(first['google/nano-banana-pro'].also, [])
    assert.deepEqual(first['google/nano-banana-pro'].capabilities, { output: { text: true, image: true } })
    for (const vidId of ['sora-2', 'veo-3.0-generate-preview', 'doubao-seedance-1-0-pro', 'grok-imagine-video', 'custom-video-clip']) {
      assert.equal(first[vidId].api.npm, '@ai-sdk/openai-compatible')
      assert.deepEqual(first[vidId].also, [])
      assert.deepEqual(first[vidId].capabilities, { output: { text: false, video: true } })
    }

    const second = await provider.models({}, { auth: account(otherKey) })
    assert.deepEqual(Object.keys(second), ['private-to-B'])
    assert.equal(second['private-to-B'].api.npm, '@ai-sdk/openai-compatible')
  })
})

test('model lists expose reasoning variants for custom and newly named reasoning models', async () => {
  const { provider } = await plugin()
  const variants = (levels) => Object.fromEntries(levels.map((level) => [level, { reasoningEffort: level }]))
  await withMockFetch(async () => Response.json({
    success: true,
    data: [
      { id: 'gpt-6-astra', supported_endpoint_types: ['openai-response'] },
      { id: 'deepseek-v4.1-flash-1214', supported_endpoint_types: ['openai'] },
      { id: 'codex-auto-review', supported_endpoint_types: ['openai-response'] },
      { id: 'glm-5', supported_endpoint_types: ['openai'] },
      { id: 'qwen3-coder-plus', supported_endpoint_types: ['openai'] },
      { id: 'gpt-4o', supported_endpoint_types: ['openai'] },
    ],
  }), async () => {
    const models = await provider.models({}, { auth: account(key) })

    assert.deepEqual(models['gpt-6-astra'].variants, variants(['low', 'medium', 'high', 'xhigh', 'max']))
    assert.deepEqual(models['deepseek-v4.1-flash-1214'].variants, variants(['low', 'high', 'max']))
    assert.deepEqual(models['codex-auto-review'].variants, variants(['low', 'medium', 'high', 'xhigh', 'max']))
    assert.deepEqual(models['glm-5'].variants, variants(['low', 'high', 'max']))
    assert.deepEqual(models['qwen3-coder-plus'].variants, variants(['low', 'medium', 'xhigh']))
    assert.equal(models['gpt-4o'].variants, undefined)
  })
})

test('bad credentials, refusals and unreadable responses are not successful empty catalogs', async () => {
  const { provider } = await plugin()
  const list = () => provider.models({}, { auth: account(key) })
  await withMockFetch(async () => new Response(key, { status: 401 }), async () => {
    await assert.rejects(list, (e) => e.signIn === 'expired' && !e.message.includes(key))
  })
  for (const status of [403, 429, 503]) {
    await withMockFetch(async () => new Response(key, { status }), async () => {
      await assert.rejects(list, (e) => !e.signIn && e.message.includes(String(status)) && !e.message.includes(key))
    })
  }
  for (const makeResponse of [
    () => Response.json({ success: false, data: [] }),
    () => Response.json({ data: {} }),
    () => new Response(key),
  ]) {
    await withMockFetch(async () => makeResponse(), async () => {
      await assert.rejects(list, (e) => !e.message.includes(key))
    })
  }
  await withMockFetch(async () => Response.json({ data: [] }), async () => {
    assert.deepEqual(Object.keys(await list()), [])
  })
})

test('relay rewrites Gemini v1 actions to v1beta, blocks traversal, strips credentials, and classifies 401s', async () => {
  const { auth } = await plugin()
  const options = await auth.loader(async () => account(key))

  await withMockFetch(async () => new Response('unexpected'), async (calls) => {
    const blocked = [
      'https://outside.invalid/v1/messages',
      'http://tokenpower.link/v1/messages',
      base + '/../api/user/self',
      base + '/%2e%2e/api/user/self',
      base + '/models/%2f..%2fapi/user',
      base + '/models/%ZZ',
      base + '/models?key=untrusted',
      'https://tokenpower.link/v1beta/other',
    ]
    for (const url of blocked) {
      await assert.rejects(() => options.fetch(url), /relay API/)
    }
    assert.equal(calls.length, 0)
  })

  const stream = new Response('data: ok\n\n', { headers: { 'content-type': 'text/event-stream' } })
  await withMockFetch(async (input, init) => {
    const req = new Request(input, init)
    assert.equal(req.url, base + '/messages?beta=true')
    assert.equal(req.headers.get('authorization'), `Bearer ${key}`)
    for (const h of ['cookie', 'x-api-key', 'x-goog-api-key', 'proxy-authorization', 'sec-websocket-protocol']) {
      assert.equal(req.headers.has(h), false)
    }
    assert.equal(req.headers.get('anthropic-version'), '2023-06-01')
    assert.equal(req.headers.get('content-type'), 'application/json')
    assert.equal(init.redirect, 'error')
    assert.equal(init.credentials, 'omit')
    assert.equal(await req.text(), '{"model":"alias","stream":true}')
    return stream
  }, async () => {
    const result = await options.fetch(new Request(base + '/messages?beta=true', {
      method: 'POST',
      body: '{"model":"alias","stream":true}',
      headers: {
        'content-type': 'application/json',
        'anthropic-version': '2023-06-01',
        'x-api-key': 'wrong',
        'x-goog-api-key': 'wrong',
        'sec-websocket-protocol': 'openai-insecure-api-key.wrong',
        authorization: 'wrong',
        cookie: 'wrong',
        'proxy-authorization': 'wrong',
      },
    }))
    assert.equal(result, stream)
  })

  await withMockFetch(async (input, init) => {
    const req = new Request(input, init)
    assert.equal(req.url, 'https://tokenpower.link/v1beta/models/gemini-2.5-pro:streamGenerateContent?alt=sse')
    assert.equal(req.headers.get('authorization'), `Bearer ${key}`)
    assert.equal(req.headers.has('x-goog-api-key'), false)
    assert.equal(await req.text(), '{"contents":[]}')
    return new Response('data: {}\n\n', { headers: { 'content-type': 'text/event-stream' } })
  }, async () => {
    const res = await options.fetch(base + '/models/gemini-2.5-pro:streamGenerateContent?alt=sse', {
      method: 'POST',
      headers: { 'content-type': 'application/json', 'x-goog-api-key': 'wrong' },
      body: '{"contents":[]}',
    })
    assert.equal(res.status, 200)
  })

  await withMockFetch(async () => new Response(
    JSON.stringify({ error: { type: 'authentication_error', message: 'OAuth access token has been revoked.' } }),
    { status: 401, headers: { 'content-type': 'application/json', 'content-encoding': 'gzip' } },
  ), async () => {
    const res = await options.fetch(base + '/messages', { method: 'POST', body: '{}' })
    assert.equal(res.status, 401)
    assert.equal(res.headers.get('x-magpie-sign-in'), 'kept')
    assert.equal(res.headers.has('content-encoding'), false)
  })

  await withMockFetch(async () => new Response(
    JSON.stringify({ error: { type: 'new_api_error', message: 'Invalid token' } }),
    { status: 401, headers: { 'content-type': 'application/json' } },
  ), async () => {
    const res = await options.fetch(base + '/messages', { method: 'POST', body: '{}' })
    assert.equal(res.status, 401)
    assert.equal(res.headers.get('x-magpie-sign-in'), null)
  })
})

test('usage handles USD conversion, overspent/zero caps, unlimited keys, expiry, and 401 signIn', async () => {
  const { auth } = await plugin()
  const read = () => auth.usage(async () => account(key))

  await withMockFetch(async () => new Response(key, { status: 401 }), async () => {
    const res = await read()
    assert.equal(res.signIn, 'expired')
    assert.ok(res.error && !res.error.includes(key))
  })

  await withMockFetch(async (url) => {
    if (url.endsWith('/api/status')) return Response.json(statusUSD)
    return Response.json({
      code: true,
      data: { object: 'token_usage', name: 'Old Key', total_available: 500_000, total_used: 0, total_granted: 500_000, unlimited_quota: false, expires_at: 1_000_000_000 },
    })
  }, async () => {
    const res = await read()
    assert.equal(res.signIn, 'expired')
    assert.equal(res.until, 1_000_000_000)
    assert.equal(res.user, 'Old Key (…0001)')
  })

  const future = Math.floor(Date.now() / 1000) + 86_400
  await withMockFetch(async (url) => {
    if (url.endsWith('/api/status')) return Response.json(statusUSD)
    return Response.json({
      code: true,
      data: {
        object: 'token_usage',
        name: 'My Magpie',
        total_available: 1_500_000,
        total_used: 500_000,
        total_granted: 2_000_000,
        unlimited_quota: false,
        expires_at: future,
        user_quota: { total_available: 99_000_000 },
      },
    })
  }, async () => {
    assert.deepEqual(await read(), {
      user: 'My Magpie (…0001)',
      until: future,
      windows: [{ name: 'API key quota', used: 25, amount: 1, limit: 4, unit: 'USD' }],
      signIn: 'renewed',
    })
  })

  await withMockFetch(async () => Response.json({
    code: true,
    data: {
      object: 'token_usage',
      name: 'Overspent',
      total_available: -250_000,
      total_used: 750_000,
      total_granted: 500_000,
      unlimited_quota: false,
      expires_at: 0,
    },
  }), async () => {
    assert.deepEqual(await read(), {
      user: 'Overspent (…0001)',
      until: undefined,
      windows: [{ name: 'API key quota', used: 100, amount: 1, limit: 1, unit: 'USD' }],
      signIn: 'kept',
    })
  })

  await withMockFetch(async () => Response.json({
    code: true,
    data: {
      object: 'token_usage',
      name: 'Empty',
      total_available: 0,
      total_used: 0,
      total_granted: 0,
      unlimited_quota: false,
      expires_at: 0,
      user_quota: { total_available: 5_000_000 },
    },
  }), async () => {
    assert.deepEqual(await read(), {
      user: 'Empty (…0001)',
      until: undefined,
      windows: [{ name: 'API key quota', balance: 0, unit: 'USD' }],
      signIn: 'kept',
    })
  })

  await withMockFetch(async () => Response.json({
    code: true,
    data: {
      object: 'token_usage',
      name: 'Unlimited Key',
      total_available: -500_000,
      total_used: 500_000,
      total_granted: 0,
      unlimited_quota: true,
      expires_at: 0,
      user_quota: { total_available: 2_500_000, total_used: 500_000 },
    },
  }), async () => {
    assert.deepEqual(await read(), {
      user: 'Unlimited Key (…0001)',
      until: undefined,
      windows: [
        { name: 'API key quota', display: 'No key-level cap' },
        { name: 'Account balance', balance: 5, unit: 'USD' },
      ],
      signIn: 'renewed',
    })
  })
})
