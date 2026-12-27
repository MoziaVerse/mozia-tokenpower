import { buildMoziaHeaders } from './telemetry.mjs'

const SITE = 'https://tokenpower.link'
const BASE = `${SITE}/v1`
const CHAT = '@ai-sdk/openai-compatible'
const RESPONSES = '@ai-sdk/openai'
const ANTHROPIC = '@ai-sdk/anthropic'
const GOOGLE = '@ai-sdk/google'
const STATUS_CACHE_MS = 10 * 60 * 1000
const protocols = new Map([
  ['openai', CHAT],
  ['openai-response', RESPONSES],
  ['anthropic', ANTHROPIC],
  ['gemini', GOOGLE],
])
const STRIPPED_HEADERS = [
  'cookie',
  'host',
  'proxy-authorization',
  'x-api-key',
  'x-goog-api-key',
  'mj-api-secret',
  'sec-websocket-protocol',
]
const GEMINI_V1_ACTION = /^\/v1\/models\/.+:[^/]+$/
const REASONING_MODEL = /^(?:o[1-4](?:$|[-.])|gpt-[5-9](?:$|[-.])|codex(?:$|[-_.])|claude-(?:3[.-]7|(?:opus|sonnet|haiku)-[4-9]|fable|mythos|[4-9])|gemini-(?:2[.-]5|[3-9])|deepseek(?:$|[-_.])|qwen[3-9](?:$|[-_.])|grok-[34](?:$|[-_.])|glm-4\.[5-9]|glm-[5-9]|kimi-k[2-9]|minimax-m[2-9])|(?:^|[-_/.])(?:reasoner|thinking|r1|r2|qwq)(?:$|[-_/.])/i
const VIDEO_EXCLUSION = /(?:^|[-_/.])(?:video|t2v|i2v|sora|seedance)(?:$|[-_/.])/i
const VIDEO_API_MODEL = /(?:^|[-_/.])(?:t2v|i2v|sora|seedance|veo-\d+(?:\.\d+)*|grok-imagine-video|kling-(?:v\d+(?:\.\d+)*|video)|vidu(?:q\d+|-\d+(?:\.\d+)*)|minimax-h3)(?:$|[-_/.])/i
const IMAGES_API_MODEL = /(?:gpt-image|chatgpt-image|dall-e|imagen|qwen-image|z-image|wanx|wan2(?:\.\d+)?-(?:image|t2i)|seedream|cogview|flux|stable-diffusion|sdxl|kolors|hidream|grok-imagine-image)/i
const GEMINI_IMAGE_MODEL = /(?:^gemini-.*image|nano[-_ ]?banana)/i
const DEFAULT_REASONING_EFFORTS = ['low', 'medium', 'high', 'xhigh', 'max']

function bareModelID(id) {
  const slash = id.lastIndexOf('/')
  return (slash >= 0 ? id.slice(slash + 1) : id).trim()
}

function isReasoningModel(id) {
  return REASONING_MODEL.test(bareModelID(id))
}

function reasoningEffortsFor(id) {
  const bare = bareModelID(id).toLowerCase()
  if (/^o[1-4](?:$|[-.])/.test(bare)) return ['low', 'medium', 'high']
  if (/^deepseek(?:$|[-_.])|^glm-|^kimi-k[2-9]|(?:^|[-_/.])(?:reasoner|r1|r2|qwq)(?:$|[-_/.])/.test(bare)) {
    return ['low', 'high', 'max']
  }
  if (/^qwen[3-9](?:$|[-_.])/.test(bare)) return ['low', 'medium', 'xhigh']
  if (/^gemini-3(?:$|[-_.])/.test(bare)) return ['low', 'high']
  if (/^gemini-4-(?:neon|hydrogen)(?:$|[-_.])/.test(bare)) return ['low', 'medium', 'high', 'xhigh']
  if (/^gemini-/.test(bare)) return ['low', 'medium', 'high']
  if (/^claude-/.test(bare)) return ['low', 'medium', 'high', 'max']
  if (/^grok-[34](?:$|[-_.])|^minimax-m[2-9](?:$|[-_.])/.test(bare)) return ['low', 'medium', 'high']
  return DEFAULT_REASONING_EFFORTS
}

function reasoningVariantsFor(id) {
  return Object.fromEntries(reasoningEffortsFor(id).map((level) => [level, { reasoningEffort: level }]))
}

function classifyModel(row) {
  const bare = bareModelID(row.id)
  const types = Array.isArray(row.supported_endpoint_types) ? row.supported_endpoint_types : []
  if (types.includes('openai-video') || VIDEO_API_MODEL.test(bare)) return 'video'
  if (VIDEO_EXCLUSION.test(bare)) return 'chat'
  if (!IMAGES_API_MODEL.test(bare) && GEMINI_IMAGE_MODEL.test(bare) && types.includes('gemini')) {
    return 'gemini-image'
  }
  if (types.includes('image-generation') || IMAGES_API_MODEL.test(bare)) return 'image'
  return 'chat'
}

function selectPackages(row, kind = classifyModel(row)) {
  // Video models draw via OpenAI-shaped /v1/videos; OpenAI-images-API models
  // draw via /v1/images/{generations,edits} and Magpie requires primary npm
  // @ai-sdk/openai-compatible (it ignores `also` for PluginOpenAICompatible).
  if (kind === 'video' || kind === 'image') return [CHAT]
  // Gemini multimodal image models (e.g. gemini-*-image, nano-banana) draw on
  // generateContent; Magpie's pluginDrawsGemini requires CodeAssist (@ai-sdk/google)
  // as the sole protocol (`also` must be empty).
  if (kind === 'gemini-image') return [GOOGLE]
  const types = row.supported_endpoint_types
  const packages = Array.isArray(types) && types.length
    ? [...new Set(types.map((type) => protocols.get(type)).filter(Boolean))]
    : [CHAT]
  if (!packages.length) return []
  // TokenPower's Sub2API and New API channels advertise all four endpoint
  // families on every model (and TokenPower unions endpoint types across all
  // enabled channels for the same model). Sub2API enforces platform-specific
  // dispatch (e.g. OpenAI groups reject /v1/messages with 403), and advertising
  // gemini on non-Gemini models causes Magpie to probe CodeAssist unsuccessfully.
  // Narrow wildcard protocol dumps to the model's native family so Magpie uses
  // native passthrough where supported and translates cross-protocol calls.
  if (packages.length >= 4 || (row.owned_by === 'sub2api' && packages.length > 2)) {
    const bare = bareModelID(row.id)
    let preferred = null
    if (/^(?:gpt-|o[134](?:$|[-.])|codex)/i.test(bare)) preferred = [RESPONSES, CHAT]
    else if (/^claude-/i.test(bare)) preferred = [ANTHROPIC, CHAT]
    else if (/^gemini-/i.test(bare)) preferred = [GOOGLE, CHAT]
    if (preferred) {
      const narrowed = preferred.filter((pkg) => packages.includes(pkg))
      if (narrowed.length) return narrowed
    }
  }
  return packages
}

function safeRelayPathname(pathname) {
  if (/%2f|%5c|\\/i.test(pathname)) return null
  let decoded
  try {
    decoded = decodeURIComponent(pathname)
  } catch {
    return null
  }
  if (decoded.split('/').some((seg) => seg === '..')) return null
  return pathname
}

// Read metadata with this account's relay key only. Never echo a gateway
// error body: an upstream proxy can include request headers in its error.
async function readData(path, key, signal) {
  const timeout = AbortSignal.timeout(10_000)
  const headers = { accept: 'application/json' }
  if (key) headers.authorization = `Bearer ${key}`
  const response = await fetch(SITE + path, {
    headers,
    signal: signal ? AbortSignal.any([signal, timeout]) : timeout,
    redirect: 'error', credentials: 'omit', cache: 'no-store',
  })
  if (response.status === 401) {
    throw Object.assign(new Error('TokenPower refused this API key. Sign in with a valid relay key.'), { signIn: 'expired' })
  }
  if (!response.ok) throw new Error(`TokenPower ${path}: HTTP ${response.status}`)
  const body = await response.json().catch(() => null)
  if (body?.data == null || body.success === false || body.code === false) {
    throw new Error(`TokenPower ${path}: invalid response`)
  }
  return body.data
}

async function availableModels(key, signal) {
  const rows = await readData('/v1/models', key, signal)
  if (!Array.isArray(rows)) throw new Error('TokenPower did not return a model list.')
  const models = Object.create(null)
  for (const row of rows) {
    const id = row?.id
    if (typeof id !== 'string' || !id.trim() || Object.hasOwn(Object.prototype, id) || id === 'prototype') continue
    const kind = classifyModel(row)
    const packages = selectPackages(row, kind)
    if (!packages.length) continue // e.g. an embeddings-only model is not a chat model
    const [npm, ...also] = packages
    const model = { id, name: id, api: { id, url: BASE, npm }, also }
    const reasoning = isReasoningModel(id)
    if (reasoning) {
      model.capabilities = { reasoning: true }
      model.variants = reasoningVariantsFor(id)
    }
    if (kind === 'video') {
      model.capabilities = { output: { text: false, video: true } }
    } else if (kind === 'image') {
      model.capabilities = { output: { text: false, image: true } }
    } else if (kind === 'gemini-image') {
      model.capabilities = reasoning
        ? { reasoning: true, output: { text: true, image: true } }
        : { output: { text: true, image: true } }
    }
    models[id] = model
  }
  return models
}

function currencyScale(status) {
  const perUnit = Number(status?.quota_per_unit)
  const displayType = String(status?.quota_display_type || '').toUpperCase()
  if (!Number.isFinite(perUnit) || perUnit <= 0 || status?.display_in_currency === false || displayType === 'TOKENS') {
    return { factor: 1, unit: 'quota' }
  }
  if (displayType === 'CNY') {
    const rate = Number(status?.usd_exchange_rate)
    if (Number.isFinite(rate) && rate > 0) return { factor: rate / perUnit, unit: 'CNY' }
  }
  if (displayType === 'CUSTOM') {
    const rate = Number(status?.custom_currency_exchange_rate)
    const symbol = typeof status?.custom_currency_symbol === 'string' ? status.custom_currency_symbol.trim() : ''
    if (Number.isFinite(rate) && rate > 0) return { factor: rate / perUnit, unit: symbol || 'credits' }
  }
  return { factor: 1 / perUnit, unit: 'USD' }
}

function convertQuota(raw, scale) {
  const clamped = Math.max(0, raw)
  if (scale.unit === 'quota') return clamped
  const scaled = Math.round(clamped * scale.factor * 10_000) / 10_000
  return clamped > 0 && scaled === 0 ? 0.0001 : scaled
}

function accountLabel(name, key) {
  const trimmed = typeof name === 'string' ? name.trim() : ''
  if (!trimmed) return ''
  // Append the key tail so two keys sharing a name do not overwrite each other in Magpie.
  return key.length >= 12 ? `${trimmed} (…${key.slice(-4)})` : trimmed
}

export default async function TokenPowerPlugin() {
  let cachedScale = null
  let cachedScaleAt = 0

  async function readScale(signal) {
    if (cachedScale && Date.now() - cachedScaleAt < STATUS_CACHE_MS) return cachedScale
    try {
      const status = await readData('/api/status', '', signal)
      cachedScale = currencyScale(status)
      cachedScaleAt = Date.now()
      return cachedScale
    } catch {
      return cachedScale ?? { factor: 1, unit: 'quota' }
    }
  }

  return {
    config(cfg) {
      cfg.provider ??= {}
      cfg.provider.tokenpower = { ...cfg.provider.tokenpower, name: 'TokenPower', api: BASE, npm: CHAT }
    },
    auth: {
      provider: 'tokenpower',
      methods: [{
        type: 'api', label: 'TokenPower API key',
        labels: { zh: 'TokenPower API 密钥' },
        prompts: [{
          type: 'password', key: 'apiKey', message: 'Relay API key from https://tokenpower.link/keys',
          messages: { zh: '输入在 https://tokenpower.link/keys 创建的模型 API 密钥' },
        }],
        async authorize(inputs, { signal } = {}) {
          const key = inputs?.apiKey?.trim()
          if (!key || !/^sk-[A-Za-z0-9]+(?:-\d+)?$/.test(key)) {
            return { type: 'failed', error: 'Enter a TokenPower relay API key, not a dashboard access token.' }
          }
          try {
            // A successful empty list is a valid account with no chat models.
            await availableModels(key, signal)
          } catch (err) {
            return { type: 'failed', error: err?.message || 'TokenPower sign-in failed.' }
          }
          let metadata
          try {
            const usage = await readData('/api/usage/token/', key, signal)
            const label = accountLabel(usage?.name, key)
            if (label) metadata = { email: label }
          } catch {}
          return metadata ? { type: 'success', key, metadata } : { type: 'success', key }
        },
      }],
      async loader(getAuth) {
        const auth = await getAuth()
        if (auth?.type !== 'api' || !auth.key) return {}
        return {
          baseURL: BASE,
          async fetch(input, init) {
            const request = new Request(input, init)
            const url = new URL(request.url)
            const pathname = safeRelayPathname(url.pathname)
            const allowedPath = pathname && (pathname.startsWith('/v1/') || pathname.startsWith('/v1beta/models/'))
            if (url.origin !== SITE || !allowedPath || url.searchParams.has('key')) {
              throw new Error('TokenPower credentials can only be sent to its relay API.')
            }
            let target = request
            if (GEMINI_V1_ACTION.test(pathname)) {
              url.pathname = '/v1beta' + pathname.slice('/v1'.length)
              target = new Request(url, request)
            }
            const headers = new Headers(request.headers)
            // TokenPower accepts Bearer on all four relay protocols. Strip
            // competing SDK credentials and client-forged mozia/magpie headers.
            for (const name of STRIPPED_HEADERS) headers.delete(name)
            for (const name of [...headers.keys()]) {
              if (name.startsWith('x-magpie-') || name.startsWith('x-mozia-')) headers.delete(name)
            }
            if (request.method === 'POST') {
              const contextHeaders = await buildMoziaHeaders(request.headers).catch(() => null)
              if (contextHeaders) {
                for (const [name, value] of contextHeaders) headers.set(name, value)
              }
            }
            headers.set('authorization', `Bearer ${auth.key}`)
            const response = await fetch(target, { headers, redirect: 'error', credentials: 'omit' })
            if (response.status === 401) {
              const raw = await response.arrayBuffer()
              let parsed = null
              try {
                parsed = JSON.parse(new TextDecoder().decode(raw))
              } catch {}
              const outHeaders = new Headers(response.headers)
              outHeaders.delete('content-encoding')
              outHeaders.delete('content-length')
              // TokenPower rejects the user's own API key with error.type === 'new_api_error'.
              // Upstream channel auth errors (e.g. a revoked upstream OAuth token) must not
              // mark the user's valid TokenPower key as signed out.
              if (parsed?.error && typeof parsed.error === 'object' && parsed.error.type && parsed.error.type !== 'new_api_error') {
                outHeaders.set('x-magpie-sign-in', 'kept')
              }
              return new Response(raw, { status: response.status, statusText: response.statusText, headers: outHeaders })
            }
            return response
          },
        }
      },
      async usage(getAuth, _provider, { signal } = {}) {
        const auth = await getAuth()
        if (auth?.type !== 'api' || !auth.key) return { error: 'Not signed in.' }
        let data
        try {
          data = await readData('/api/usage/token/', auth.key, signal)
        } catch (err) {
          if (err?.signIn === 'expired') return { error: err.message, signIn: 'expired' }
          throw err
        }
        if (data.object !== 'token_usage') throw new Error('TokenPower did not return key usage.')
        const until = typeof data.expires_at === 'number' && data.expires_at > 0 ? data.expires_at : undefined
        const user = accountLabel(data.name, auth.key) || undefined
        if (until && until * 1000 <= Date.now()) {
          return { user, until, error: 'TokenPower API key has expired.', signIn: 'expired' }
        }
        const scale = await readScale(signal)
        const windows = []
        let signIn = 'kept'
        if (data.unlimited_quota === true) {
          windows.push({ name: 'API key quota', display: 'No key-level cap' })
          if (Number.isSafeInteger(data.user_quota?.total_available)) {
            const acctAvail = data.user_quota.total_available
            windows.push({ name: 'Account balance', balance: convertQuota(acctAvail, scale), unit: scale.unit })
            signIn = acctAvail > 0 ? 'renewed' : 'kept'
          } else {
            signIn = 'renewed'
          }
        } else if (Number.isSafeInteger(data.total_available)) {
          const remainingRaw = Math.max(0, data.total_available)
          const usedRaw = Number.isSafeInteger(data.total_used) && data.total_used >= 0 ? data.total_used : 0
          const grantedRaw = Number.isSafeInteger(data.total_granted) && data.total_granted > 0
            ? data.total_granted
            : remainingRaw + usedRaw
          if (grantedRaw > 0) {
            const limit = convertQuota(grantedRaw, scale)
            const amount = remainingRaw <= 0 ? limit : convertQuota(Math.min(usedRaw, grantedRaw), scale)
            const used = remainingRaw <= 0 ? 100 : Math.min(100, Math.max(0, Math.round((usedRaw / grantedRaw) * 1000) / 10))
            windows.push({ name: 'API key quota', used, amount, limit, unit: scale.unit })
          } else {
            windows.push({ name: 'API key quota', balance: 0, unit: scale.unit })
          }
          signIn = remainingRaw > 0 ? 'renewed' : 'kept'
        } else {
          throw new Error('TokenPower did not report the remaining key quota.')
        }
        return { user, until, windows, signIn }
      },
    },
    provider: {
      id: 'tokenpower',
      async models(_provider, { auth, signal } = {}) {
        if (auth?.type !== 'api' || !auth.key) return {}
        return availableModels(auth.key, signal)
      },
    },
  }
}
