// Checks a running Omaremote WebApp through its public tunnel URL:
//   node check.mjs <webapp_url> <bot_token> <admin_id> <pin>
import crypto from 'node:crypto'

const [url, token, admin, pin] = process.argv.slice(2)
const base = url.replace(/\/?$/, '/')
const origin = new URL(base).origin
let passed = 0, failed = 0
const results = []

async function step(name, fn) {
  const t0 = performance.now()
  try {
    const note = await fn()
    passed++
    console.log(`  ✓ ${name} (${Math.round(performance.now() - t0)} ms)${note ? ' — ' + note : ''}`)
  } catch (e) {
    failed++
    const cause = e.cause ? ` (${e.cause.code || ""} ${e.cause.message || e.cause})` : ""
    console.log(`  ✗ ${name}: ${e.message}${cause}`)
  }
}
const assert = (ok, msg) => { if (!ok) throw new Error(msg) }

function initData(id, key = token) {
  const fields = {
    auth_date: String(Math.floor(Date.now() / 1000)),
    query_id: 'AAT' + crypto.randomBytes(4).toString('hex'),
    user: JSON.stringify({ id: Number(id), first_name: 'Admin', language_code: 'uz' }),
  }
  const dcs = Object.keys(fields).sort().map(k => `${k}=${fields[k]}`).join('\n')
  const secret = crypto.createHmac('sha256', 'WebAppData').update(key).digest()
  const p = new URLSearchParams(fields)
  p.set('hash', crypto.createHmac('sha256', secret).update(dcs).digest('hex'))
  return p.toString()
}

let session = ''
async function api(method, path, body) {
  const res = await fetch(base + 'api/' + path, {
    method,
    headers: { 'content-type': 'application/json', ...(session ? { authorization: 'Bearer ' + session } : {}) },
    body: body ? JSON.stringify(body) : undefined,
  })
  const text = await res.text()
  let json = null
  try { json = JSON.parse(text) } catch {}
  return { status: res.status, json, text }
}

console.log(`Omaremote WebApp through the tunnel: ${origin}`)

await step('public HTTPS link answers, without the secret path it is 404', async () => {
  const res = await fetch(origin + '/')
  assert(res.status === 404, `root gave ${res.status}`)
  return `TLS by ${origin.split('.').slice(-2).join('.')}`
})

let html = ''
await step('WebApp page loads with CSP', async () => {
  const res = await fetch(base)
  html = await res.text()
  assert(res.status === 200, `status ${res.status}`)
  const csp = res.headers.get('content-security-policy') || ''
  assert(/frame-ancestors/.test(csp), 'no frame-ancestors in CSP')
  assert(html.includes('telegram-web-app.js'), 'not the WebApp page')
})

await step('app script and styles load', async () => {
  const assets = [...html.matchAll(/(?:src|href)="\.?\/?(assets\/[^"]+)"/g)].map(m => m[1])
  assert(assets.length >= 2, 'no assets referenced')
  let bytes = 0
  for (const a of assets) {
    const res = await fetch(base + a)
    assert(res.status === 200, `${a} gave ${res.status}`)
    bytes += (await res.arrayBuffer()).byteLength
  }
  return `${assets.length} files, ${Math.round(bytes / 1024)} KB`
})

await step('forged and stranger logins are refused', async () => {
  const forged = await api('POST', 'auth', { init_data: initData(admin, '1:wrong-token-wrong-token-wrong-token') })
  assert(forged.status >= 400, `forged gave ${forged.status}`)
  const stranger = await api('POST', 'auth', { init_data: initData(Number(admin) + 1) })
  assert(stranger.status === 403, `stranger gave ${stranger.status}`)
  const none = await api('GET', 'system')
  assert(none.status === 401, `no token gave ${none.status}`)
})

await step('admin signs in with Telegram-signed initData', async () => {
  const r = await api('POST', 'auth', { init_data: initData(admin) })
  assert(r.status === 200 && r.json?.token, `status ${r.status} ${r.text.slice(0, 120)}`)
  session = r.json.token
})

await step('the new session is locked: nothing works before the PIN', async () => {
  for (const path of ['system', 'screenshot', 'files']) {
    const r = await api('GET', path)
    assert(r.status === 403 && r.json?.error === 'locked', `${path} gave ${r.status} ${r.json?.error}`)
  }
})

await step('wrong PIN refused, right PIN unlocks', async () => {
  const wrong = await api('POST', 'elevate', { pin: '0000' })
  assert(wrong.status >= 400, `wrong PIN gave ${wrong.status}`)
  const right = await api('POST', 'elevate', { pin })
  assert(right.status === 200 && right.json?.unlocked, `right PIN gave ${right.status} ${right.text.slice(0, 120)}`)
})

await step('API works after unlocking (system info)', async () => {
  const r = await api('GET', 'system')
  assert(r.status === 200 && 'cpu' in (r.json || {}), `status ${r.status}`)
})

await step('terminal over WebSocket (wss) through the tunnel', async () => {
  const t = await api('POST', 'terminals', { cols: 80, rows: 24 })
  assert(t.status === 200 && t.json?.id, `create gave ${t.status}`)
  const wsUrl = base.replace(/^https:/, 'wss:') + 'api/ws/terminal/' + t.json.id
  const ws = new WebSocket(wsUrl, ['omaremote', session])
  ws.binaryType = 'arraybuffer'
  let out = ''
  const t0 = performance.now()
  let rtt = 0
  await new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('no output; got ' + JSON.stringify(out.slice(-200)))), 25000)
    let sent = false
    ws.onopen = () => setTimeout(() => { ws.send(new TextEncoder().encode('echo tunnel-4""2\r')); sent = performance.now() }, 500)
    ws.onerror = () => reject(new Error('websocket error'))
    ws.onmessage = ev => {
      if (typeof ev.data === 'string') return
      const chunk = new TextDecoder().decode(ev.data)
      out += chunk
      if (chunk.includes('\x1b[0c') || chunk.includes('\x1b[c')) ws.send(new TextEncoder().encode('\x1b[?1;2c'))
      if (/tunnel-42\r?\n/.test(out)) { rtt = performance.now() - sent; clearTimeout(timer); resolve() }
    }
  })
  ws.close()
  const del = await api('DELETE', 'terminals/' + t.json.id)
  assert(del.status === 200, `delete gave ${del.status}`)
  return `command round trip ${Math.round(rtt)} ms`
})

await step('sign out all closes the session', async () => {
  const r = await api('DELETE', 'sessions/all')
  assert(r.status === 200, `status ${r.status}`)
  const after = await api('GET', 'system')
  assert(after.status === 401, `after sign-out gave ${after.status}`)
})

console.log(`\n${passed}/${passed + failed} checks passed`)
process.exit(failed ? 1 : 0)
