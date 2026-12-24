// Click-through test of the Omaremote WebApp in headless Chromium, speaking the
// DevTools protocol directly (Node 22+ has WebSocket and fetch built in).
//
// telegram-web-app.js is intercepted and replaced by a stub that signs real
// initData with the test bot token, so the server-side HMAC check runs for
// real. The stub's confirm/popup answer "cancel" unless a step opts in.
import crypto from 'node:crypto'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'

const args = Object.fromEntries(process.argv.slice(2).reduce((a, v, i, arr) => (v.startsWith('--') ? [...a, [v.slice(2), arr[i + 1]]] : a), []))
const { url, token, admin, cdp, out, tg, home } = args
fs.mkdirSync(out, { recursive: true })

// ---------- CDP plumbing ----------
const target = await (await fetch(`http://127.0.0.1:${cdp}/json/new?about:blank`, { method: 'PUT' })).json()
const ws = new WebSocket(target.webSocketDebuggerUrl)
await new Promise((res, rej) => { ws.onopen = res; ws.onerror = rej })
let seq = 0
const pending = new Map()
const listeners = new Map()
ws.onmessage = ev => {
  const m = JSON.parse(ev.data)
  if (m.id && pending.has(m.id)) {
    const { resolve, reject } = pending.get(m.id)
    pending.delete(m.id)
    m.error ? reject(new Error(`${m.error.message} ${m.error.data ?? ''}`)) : resolve(m.result)
  } else if (m.method) {
    for (const fn of listeners.get(m.method) ?? []) fn(m.params)
  }
}
const send = (method, params = {}) => new Promise((resolve, reject) => {
  const id = ++seq
  pending.set(id, { resolve, reject })
  ws.send(JSON.stringify({ id, method, params }))
})
const on = (method, fn) => listeners.set(method, [...(listeners.get(method) ?? []), fn])

// ---------- Telegram stub ----------
function signInitData() {
  const fields = {
    auth_date: String(Math.floor(Date.now() / 1000)),
    query_id: 'AAE2E' + crypto.randomBytes(4).toString('hex'),
    user: JSON.stringify({ id: Number(admin), first_name: 'Admin', username: 'admin', language_code: 'en' }),
  }
  const dcs = Object.keys(fields).sort().map(k => `${k}=${fields[k]}`).join('\n')
  const secret = crypto.createHmac('sha256', 'WebAppData').update(token).digest()
  const hash = crypto.createHmac('sha256', secret).update(dcs).digest('hex')
  const p = new URLSearchParams(fields)
  p.set('hash', hash)
  return p.toString()
}

function stub() {
  return `(() => {
  const initData = ${JSON.stringify(signInitData())};
  const calls = window.__tgCalls = [];
  window.__confirmAnswer = false; window.__popupAnswer = '';
  const theme = {bg_color:'#17212b', secondary_bg_color:'#0e1621', text_color:'#f5f5f5', hint_color:'#708499', link_color:'#6ab3f3',
    button_color:'#5288c1', button_text_color:'#ffffff', section_bg_color:'#17212b', section_header_text_color:'#6ab3f3',
    destructive_text_color:'#ec3942', accent_text_color:'#6ab2f2', subtitle_text_color:'#708499', header_bg_color:'#17212b'};
  for (const [k, v] of Object.entries(theme)) document.documentElement.style.setProperty('--tg-theme-' + k.replaceAll('_', '-'), v);
  const cmp = (a, b) => { const x = a.split('.').map(Number), y = b.split('.').map(Number); for (let i = 0; i < Math.max(x.length, y.length); i++) { const d = (x[i] || 0) - (y[i] || 0); if (d) return d; } return 0; };
  const KEY = 'stub.biometric';
  const bm = {
    isInited: false, isBiometricAvailable: true, biometricType: 'face', isAccessRequested: false, isAccessGranted: false,
    get isBiometricTokenSaved() { return !!localStorage.getItem(KEY); },
    init(cb) { this.isInited = true; setTimeout(() => cb && cb(), 5); },
    requestAccess(p, cb) { calls.push(['bio.requestAccess']); this.isAccessRequested = this.isAccessGranted = true; setTimeout(() => cb && cb(true), 5); },
    authenticate(p, cb) { calls.push(['bio.authenticate']); const t = localStorage.getItem(KEY); setTimeout(() => cb && cb(!!t, t || undefined), 5); },
    updateBiometricToken(t, cb) { calls.push(['bio.update', t ? 'set' : 'clear']); t ? localStorage.setItem(KEY, t) : localStorage.removeItem(KEY); setTimeout(() => cb && cb(true), 5); },
    openSettings() { calls.push(['bio.openSettings']); },
  };
  window.Telegram = { WebApp: {
    initData, initDataUnsafe: { user: { id: ${Number(admin)}, first_name: 'Admin', language_code: 'en' } },
    version: '8.0', platform: 'android', colorScheme: 'dark', isExpanded: true, isFullscreen: false,
    ready() { calls.push(['ready']); }, expand() { calls.push(['expand']); }, close() { calls.push(['close']); },
    isVersionAtLeast(v) { return cmp('8.0', v) >= 0; },
    setHeaderColor() {}, setBackgroundColor() {}, setBottomBarColor() {}, enableClosingConfirmation() {}, disableVerticalSwipes() {},
    requestFullscreen() { this.isFullscreen = true; }, exitFullscreen() { this.isFullscreen = false; },
    showConfirm(msg, cb) { calls.push(['confirm', msg]); setTimeout(() => cb(window.__confirmAnswer), 5); },
    showAlert(msg, cb) { calls.push(['alert', msg]); cb && cb(); },
    showPopup(p, cb) { calls.push(['popup', p.title, p.message]); setTimeout(() => cb && cb(window.__popupAnswer), 5); },
    downloadFile(p, cb) { calls.push(['download', p.url, p.file_name]); cb && cb(true); },
    openLink(u) { calls.push(['openLink', u]); },
    onEvent() {}, offEvent() {},
    HapticFeedback: { impactOccurred() {}, notificationOccurred() {}, selectionChanged() {} },
    BackButton: { isVisible: false, show() { this.isVisible = true; }, hide() { this.isVisible = false; }, onClick(cb) { window.__back = cb; }, offClick() { window.__back = null; } },
    BiometricManager: bm,
  } };
})();`
}

// ---------- diagnostics ----------
const problems = []
const httpErrors = []
on('Runtime.exceptionThrown', p => problems.push('exception: ' + (p.exceptionDetails.exception?.description ?? p.exceptionDetails.text)))
on('Runtime.consoleAPICalled', p => { if (p.type === 'error') problems.push('console.error: ' + p.args.map(a => a.value ?? a.description).join(' ')) })
on('Network.responseReceived', p => { if (p.response.status >= 400) httpErrors.push(`${p.response.status} ${p.response.url.replace(url, '/')}`) })
on('Network.loadingFailed', p => { if (!p.canceled && p.type !== 'WebSocket') problems.push(`load failed: ${p.errorText}`) })
on('Fetch.requestPaused', async p => {
  if (/telegram\.org/.test(p.request.url)) {
    await send('Fetch.fulfillRequest', { requestId: p.requestId, responseCode: 200, responseHeaders: [{ name: 'Content-Type', value: 'application/javascript' }], body: Buffer.from(stub()).toString('base64') })
  } else if (p.request.url.startsWith(url)) {
    // The app itself, served through the tunnel (TUNNEL=1).
    await send('Fetch.continueRequest', { requestId: p.requestId })
  } else {
    problems.push('unexpected external request: ' + p.request.url)
    await send('Fetch.failRequest', { requestId: p.requestId, errorReason: 'BlockedByClient' })
  }
})

await send('Page.enable')
await send('Runtime.enable')
await send('Network.enable')
await send('Fetch.enable', { patterns: [{ urlPattern: 'http*://*telegram.org/*' }, { urlPattern: 'https://*' }] })
await send('Emulation.setDeviceMetricsOverride', { width: 400, height: 860, deviceScaleFactor: 2, mobile: true })
await send('Emulation.setTouchEmulationEnabled', { enabled: false })

// ---------- helpers ----------
const sleep = ms => new Promise(r => setTimeout(r, ms))
async function evaluate(expr) {
  const r = await send('Runtime.evaluate', { expression: expr, awaitPromise: true, returnByValue: true })
  if (r.exceptionDetails) throw new Error('evaluate: ' + (r.exceptionDetails.exception?.description ?? r.exceptionDetails.text))
  return r.result.value
}
async function waitFor(expr, what, timeout = 8000) {
  const end = Date.now() + timeout
  let last
  while (Date.now() < end) {
    try { last = await evaluate(expr); if (last) return last } catch (e) { last = e.message }
    await sleep(80)
  }
  throw new Error(`timed out waiting for ${what}`)
}
const VISIBLE = `(e => { const r = e.getBoundingClientRect(); const s = getComputedStyle(e); return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' && !e.closest('[hidden]') })`
const finder = (text, sel = 'button, [role=tab], label, a, .row-click') =>
  `(() => { const els = [...document.querySelectorAll(${JSON.stringify(sel)})].filter(${VISIBLE}); const t = ${JSON.stringify(text)};
     return els.find(e => e.textContent.trim() === t) || els.find(e => e.textContent.trim().includes(t)) || null })()`
async function clickAt(expr, what) {
  const r = await waitFor(`(() => { const el = ${expr}; if (!el || el.disabled) return null; el.scrollIntoView({ block: 'center', inline: 'center' }); const b = el.getBoundingClientRect(); return { x: b.left + b.width / 2, y: b.top + b.height / 2 } })()`, what)
  await sleep(60)
  for (const type of ['mouseMoved', 'mousePressed', 'mouseReleased']) {
    await send('Input.dispatchMouseEvent', { type, x: r.x, y: r.y, button: 'left', clickCount: type === 'mouseMoved' ? 0 : 1 })
  }
  await sleep(120)
}
const click = (text, sel) => clickAt(finder(text, sel), `"${text}"`)
const clickSel = sel => clickAt(`[...document.querySelectorAll(${JSON.stringify(sel)})].filter(${VISIBLE})[0]`, sel)
const hasText = (text, sel = 'body') => `(() => [...document.querySelectorAll(${JSON.stringify(sel)})].some(e => ${VISIBLE}(e) && e.textContent.includes(${JSON.stringify(text)})))()`
async function typeText(text) { await send('Input.insertText', { text }) }
async function pressEnter() {
  for (const type of ['keyDown', 'keyUp']) await send('Input.dispatchKeyEvent', { type, key: 'Enter', code: 'Enter', windowsVirtualKeyCode: 13, ...(type === 'keyDown' ? { text: '\r' } : {}) })
}
// Screenshots get shared (bug reports, the marketplace preview), so they never
// show this computer's own details: its host name, the open window's title
// and its network addresses are swapped for neutral ones before each shot.
const SCRUB = `(() => {
  const host = ${JSON.stringify(os.hostname())}
  const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT)
  for (let n; (n = walker.nextNode());) {
    if (host.length > 2 && n.nodeValue.includes(host)) n.nodeValue = n.nodeValue.split(host).join('omarchy')
  }
  for (const e of document.querySelectorAll('.hero-sub')) if (e.textContent.startsWith('🪟')) e.textContent = '🪟 Alacritty — ~/Projects'
  for (const e of document.querySelectorAll('.stat-v.mono')) if (/\\d+\\.\\d+\\.\\d+\\.\\d+|[0-9a-f]*:[0-9a-f]*:/i.test(e.textContent)) e.textContent = '192.168.1.20/24'
})()`
let shotN = 0
async function shot(name) {
  await send('Runtime.evaluate', { expression: SCRUB })
  const r = await send('Page.captureScreenshot', { format: 'png' })
  const f = path.join(out, `${String(++shotN).padStart(2, '0')}-${name}.png`)
  fs.writeFileSync(f, Buffer.from(r.data, 'base64'))
  return f
}
// Opens the panel afresh (a new session): it starts on the lock or
// create-PIN screen, or goes straight to the panel once Face ID unlocks it.
async function load() {
  await send('Page.navigate', { url })
  await waitFor(`!!document.querySelector('.lock-screen, .tabbar')`, 'lock screen or app shell')
}
async function pin(digits) {
  for (const d of digits + '✓') await clickAt(`[...document.querySelectorAll('.pin-key')].filter(${VISIBLE}).find(e => e.textContent.trim() === ${JSON.stringify(d)})`, `pin key ${d}`)
}
const appReady = `!!document.querySelector('.tabbar') && !document.querySelector('.lock-screen')`
async function unlock(code = '2580') {
  await waitFor(hasText('Enter your PIN', '.lock-screen'), 'lock screen')
  await pin(code)
  await waitFor(appReady, 'panel after unlock', 10000)
}
const tab = name => click(name, '.tabbtn')
// One finger dragged over the visible terminal by dy pixels.
async function swipe(dy) {
  const p = await evaluate(`(() => { const b = [...document.querySelectorAll('.term-host')].filter(${VISIBLE})[0].getBoundingClientRect(); return { x: b.left + b.width / 2, y: b.top + b.height / 2 } })()`)
  const touch = (type, y) => send('Input.dispatchTouchEvent', { type, touchPoints: type === 'touchEnd' ? [] : [{ x: p.x, y }] })
  await touch('touchStart', p.y - dy / 2)
  for (let i = 1; i <= 10; i++) { await touch('touchMove', p.y - dy / 2 + dy * i / 10); await sleep(16) }
  await touch('touchEnd')
  await sleep(700)
}

// The WebApp's catalogs, read from its source: every key, and each
// language's own strings (to switch the UI by its labels).
const i18nSrc = fs.readFileSync(new URL('../../webapp/src/i18n.ts', import.meta.url), 'utf8')
const dicts = {}
{
  let cur = null
  for (const line of i18nSrc.split('\n')) {
    const m = line.match(/^const (en|uz|ru): Dict = \{/)
    if (m) { cur = dicts[m[1]] = {}; continue }
    if (cur && line.startsWith('}')) { cur = null; continue }
    const kv = cur && line.match(/^\s*'?([\w.]+)'?:\s*'((?:[^'\\]|\\.)*)',?\s*$/)
    if (kv) cur[kv[1]] = kv[2].replace(/\\'/g, "'")
  }
}
// Visible text of the page, without user data (terminal output, file names,
// log details, media and window titles, input values), checked for untranslated text: a catalog key
// shown as is, or an Uzbek word left behind.
async function untranslated(lang) {
  const text = await evaluate(`(() => {
    const c = document.querySelector('#app, body').cloneNode(true)
    c.querySelectorAll('.xterm, .term, .file-list, .log, .mono, .player-title, .player .muted, .win-title, select.target option:not([value=""]), .hero-sub + .hero-sub, input, textarea, .toasts').forEach(e => e.remove())
    return c.innerText })()`)
  // Only dotted keys: one-word keys ("on", "delete") are ordinary words.
  const keys = Object.keys(dicts.en).filter(k => k.includes('.') && new RegExp('(^|[^\\w.])' + k.replace(/\./g, '\\.') + '($|[^\\w.])').test(text))
  // Uzbek is not a language of the program: no Uzbek word may show up.
  const uzbek = text.match(/\S*[OoGg]‘\S*/g) ?? []
  return [...keys.map(k => 'key ' + k), ...uzbek.map(w => 'uzbek "' + w + '"')]
}
// Opens every tab and every page under More, and collects what is untranslated.
async function sweepPages(lang) {
  const d = dicts[lang]
  const problems = []
  const tabs = await evaluate(`document.querySelectorAll('.tabbtn').length`)
  for (let i = 0; i < tabs; i++) {
    await clickAt(`document.querySelectorAll('.tabbtn')[${i}]`, `tab #${i}`)
    await sleep(700)
    for (const p of await untranslated(lang)) problems.push(`tab ${i}: ${p}`)
  }
  await tab(d['tab.more'])
  const rows = await evaluate(`[...document.querySelectorAll('.row-click')].map(e => e.textContent.trim())`)
  for (let i = 0; i < rows.length; i++) {
    await tab(d['tab.more'])
    await clickAt(`document.querySelectorAll('.row-click')[${i}]`, `more #${i}`)
    await waitFor(`!!document.querySelector('.back')`, `page ${rows[i]}`)
    await sleep(900)
    for (const p of await untranslated(lang)) problems.push(`${rows[i]}: ${p}`)
    await evaluate('window.__back && window.__back()')
  }
  return problems
}
async function switchLanguage(fromLang, label, toLang) {
  await tab(dicts[fromLang]['tab.more'])
  await click(dicts[fromLang]['page.settings'], '.row-click')
  await click(label, '.segmented button')
  await waitFor(`document.querySelector('.save-bar.show') !== null`, 'save bar')
  await click(dicts[fromLang]['save'], '.save-bar button')
  await waitFor(hasText(dicts[toLang]['tab.home'], '.tabbar'), `${toLang} UI`, 10000)
  await evaluate('window.__back && window.__back()')
}
async function openMore(page) {
  await tab('More')
  await click(page, '.row-click')
  await waitFor(`document.querySelector('.topbar-title')?.textContent.includes(${JSON.stringify(page)})`, `page ${page}`)
}
async function tgCalls() { return evaluate('window.__tgCalls') }

const results = []
async function step(name, fn) {
  const t0 = Date.now()
  try {
    await fn()
    results.push({ name, ok: true, ms: Date.now() - t0 })
    console.log(`  ✓ ${name} (${Date.now() - t0} ms)`)
  } catch (e) {
    const f = await shot('FAIL-' + name.replace(/\W+/g, '_')).catch(() => '')
    results.push({ name, ok: false, error: e.message })
    console.log(`  ✗ ${name}: ${e.message}\n    screenshot: ${f}`)
  }
}

// ---------- the walk ----------
console.log('Omaremote WebApp e2e')

await step('first open: create a PIN (mismatch rejected), Face ID offered, then dashboard', async () => {
  await load()
  await waitFor(hasText('Create a PIN', '.lock-screen'), 'create-PIN screen')
  if (await evaluate(`!!document.querySelector('.tabbar')`)) throw new Error('panel visible before a PIN exists')
  await shot('setup-pin')
  await pin('1357')
  await waitFor(hasText('Repeat the PIN', '.lock-screen'), 'repeat step')
  await pin('2468')
  await waitFor(hasText('do not match', '.lock-screen'), 'mismatch error')
  await pin('2580')
  await pin('2580')
  await waitFor(hasText('Turn on Face ID / fingerprint?', '.lock-screen'), 'Face ID offer', 10000)
  await shot('setup-biometric-offer')
  await click('Later')
  await waitFor(`document.querySelector('.hero h1')?.textContent.length > 0`, 'hostname')
  await waitFor(hasText('CPU', '.card'), 'CPU meter')
  const calls = await tgCalls()
  if (!calls.some(c => c[0] === 'ready')) throw new Error('Telegram.WebApp.ready() not called')
  await shot('dashboard')
})

await step('screenshot tile shows the real screen', async () => {
  await click('Screenshot', '.tile')
  await waitFor(`(() => { const i = document.querySelector('img.shot'); return i && i.complete && i.naturalWidth > 100 })()`, 'screenshot image', 15000)
  await shot('dashboard-screenshot')
})

await step('terminal: create, run a command, see output', async () => {
  await tab('Terminal')
  await click('New terminal')
  await waitFor(hasText('Connected', '.term-state'), 'terminal connected', 10000)
  await clickSel('.term-host')
  await sleep(300)
  await typeText('echo e2e-4""2 && tput cols')
  await pressEnter()
  await waitFor(`document.querySelector('.xterm-rows')?.textContent.includes('e2e-42')`, 'command output', 10000)
  await shot('terminal')
  // Special-keys bar: Ctrl then c sends ^C.
  await click('Ctrl', '.key')
  await waitFor(`document.querySelector('.key.on')?.textContent === 'Ctrl'`, 'Ctrl latched')
  await typeText('c')
  await waitFor(`!document.querySelector('.key.on')`, 'Ctrl released')
})

await step('terminal: a finger scrolls the output up and down', async () => {
  await clickSel('.term-host')
  await typeText('clear; seq 1 300')
  await pressEnter()
  const rows = `[...document.querySelectorAll('.xterm-rows')].filter(${VISIBLE})[0].textContent`
  await waitFor(`${rows}.includes('300')`, 'long output')
  await swipe(250)
  if (await evaluate(`${rows}.includes('300')`)) throw new Error('did not scroll up')
  await swipe(-300); await swipe(-300)
  await waitFor(`${rows}.includes('300')`, 'back at the end', 2000)
  await typeText('clear; echo e2e-4""2')
  await pressEnter()
})

await step('terminal survives tab switches (stays attached)', async () => {
  await tab('Home')
  await tab('Terminal')
  await waitFor(`document.querySelector('.xterm-rows')?.textContent.includes('e2e-42')`, 'scrollback kept')
  await waitFor(hasText('Connected', '.term-state'), 'still connected')
})

await step('claude tab: attaches to the running session, sends a message, restarts', async () => {
  const screen = `[...document.querySelectorAll('.xterm-rows')].at(-1)?.textContent`
  await tab('Claude')
  await waitFor(`${screen}.includes('fake-claude ready')`, 'session started before the tab was opened', 10000)
  await clickSel('.composer textarea')
  await typeText('hello-claude')
  await clickSel('.composer .send')
  await waitFor(`${screen}.includes('got:[200~hello-claude[201~')`, 'message arrived as one paste, then Enter', 10000)
  await waitFor(`document.querySelector('.composer textarea').value === ''`, 'message box cleared')
  await shot('claude')
  // Claude scrolls its own screen on mouse wheel reports: 64 up, 65 down.
  await swipe(200)
  await waitFor(`${screen}.includes('[<64;')`, 'finger down scrolls Claude up', 2000)
  if (await evaluate(`${screen}.includes('[<65;')`)) throw new Error('scrolled the wrong way')
  await swipe(-200)
  await waitFor(`${screen}.includes('[<65;')`, 'finger up scrolls Claude down', 2000)
  await tab('Terminal')
  await waitFor(`document.querySelectorAll('.term-tab:not(.add)').length === 1`, 'not listed among the terminals')
  await tab('Claude')
  await waitFor(`${screen}.includes('hello-claude')`, 'still attached')
  // Restart asks first, then a fresh session takes its place by itself.
  await clickSel('.icon-btn[title="Restart"]')
  await sleep(300)
  await waitFor(`${screen}.includes('hello-claude')`, 'cancelled restart changes nothing')
  await evaluate(`window.__popupAnswer = 'fresh'`)
  await clickSel('.icon-btn[title="Restart"]')
  await waitFor(`${screen}?.includes('fake-claude ready') && !${screen}.includes('hello-claude')`, 'new session', 15000)
  await evaluate(`window.__popupAnswer = ''`)
})

await step('claude: attach a file, keep the draft, copy the answer, message in the chat only when away', async () => {
  const notices = async () => (await (await fetch(`${tg}/_test/calls?since=0`)).json()).filter(c => c.method === 'sendMessage' && String(c.params.text).includes('Claude has finished'))
  fs.writeFileSync(path.join(home, 'e2e photo.png'), Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==', 'base64'))
  const { root } = await send('DOM.getDocument')
  const { nodeId } = await send('DOM.querySelector', { nodeId: root.nodeId, selector: '.composer input[type=file]' })
  await send('DOM.setFileInputFiles', { nodeId, files: [path.join(home, 'e2e photo.png')] })
  const value = `document.querySelector('.composer textarea')?.value`
  await waitFor(`${value}?.startsWith('"/') && ${value}.includes('e2e photo') && ${value}.endsWith('.png" ')`, 'path of the uploaded file in the message', 10000)
  await load() // the phone closed the panel
  await unlock()
  await tab('Claude')
  await waitFor(`${value}?.includes('e2e photo')`, 'draft kept')
  await waitFor(hasText('Connected', '.term-state'), 'connected', 10000)
  await clickSel('.composer textarea')
  await typeText('answer')
  await clickSel('.composer .send')
  await waitFor(`localStorage.getItem('omaremote.claudeDraft') === null`, 'draft gone once sent')
  await sleep(800)
  await clickSel('.icon-btn[title="Text to copy"]')
  await waitFor(hasText('e2e final answer', '.sheet pre'), 'last answer as text')
  await waitFor(hasText('fake-claude ready', '.sheet pre'), 'screen as text')
  await shot('claude-text')
  await evaluate(`document.querySelector('.sheet-backdrop').click()`)
  if ((await notices()).length) throw new Error('message in the chat although the tab is open')
  await clickSel('.composer textarea')
  await typeText('later answer')
  await clickSel('.composer .send')
  await sleep(300)
  await tab('Home')
  await sleep(4000)
  const got = await notices()
  if (got.length !== 1 || !got[0].params.text.includes('e2e final answer') || !JSON.stringify(got[0].params).includes('?tab=claude')) throw new Error('notices: ' + JSON.stringify(got))
})

await step('files: lists home and opens a folder', async () => {
  await tab('Files')
  await click('🏠', '.files-actions button')
  await waitFor(`document.querySelectorAll('.file').length > 2`, 'file list', 10000)
  const dir = await evaluate(`[...document.querySelectorAll('.file')].find(e => e.textContent.includes('📂'))?.querySelector('.file-name')?.textContent`)
  await shot('files-home')
  if (dir) {
    await clickAt(`[...document.querySelectorAll('.file')].find(e => e.querySelector('.file-name')?.textContent === ${JSON.stringify(dir)})`, dir)
    await waitFor(`document.querySelector('.crumb:last-child')?.textContent === ${JSON.stringify(dir)}`, 'breadcrumb updated')
  }
})

await step('files: download makes a one-time link via Telegram.downloadFile', async () => {
  fs.writeFileSync(path.join(home, 'e2e-download.txt'), 'download me')
  await evaluate(`localStorage.setItem('omaremote.filesPath', ${JSON.stringify(home)})`)
  await load()
  await unlock()
  await tab('Files')
  await waitFor(hasText('e2e-download.txt', '.file-list'), 'test file listed', 10000)
  await click('e2e-download.txt', '.file')
  await click('Download', '.sheet button')
  const calls = await waitFor(`(c => c.length ? c : null)((window.__tgCalls || []).filter(c => c[0] === 'download'))`, 'downloadFile call', 10000)
  const [, link, name] = calls[0]
  if (name !== 'e2e-download.txt') throw new Error('file name ' + name)
  const body = await (await fetch(link)).text()
  if (body !== 'download me') throw new Error('downloaded ' + JSON.stringify(body))
  if ((await fetch(link)).status !== 404) throw new Error('link was reusable')
  await shot('files-sheet')
  await send('Input.dispatchKeyEvent', { type: 'keyDown', key: 'Escape', code: 'Escape', windowsVirtualKeyCode: 27 })
})

const type = async (sel, text) => { await clickSel(sel); await typeText(text) }
const more = async name => { await tab('More'); await click(name, '.row-title') }

await step('tasks: run in the background, watch its output, plan one for later', async () => {
  await more('Tasks')
  await click('New task', '.btn')
  await type('.sheet textarea', 'echo first-line; sleep 2; echo last-line')
  await shot('task-new')
  await click('Start', '.sheet .btn')
  await click('first-line', '.row-title')
  await waitFor(`document.querySelector('.task-output')?.textContent.trim() === 'first-line'`, 'output while running')
  await waitFor(hasText('last-line', '.task-output'), 'the rest', 10000)
  await waitFor(hasText('Again', '.sheet .btn'), 'finished')
  await shot('task-done')
  await evaluate(`document.querySelector('.sheet-backdrop').click()`)
  await click('New task', '.btn')
  await click('Claude', '.sheet .segmented button')
  await type('.sheet textarea', 'Run the tests and fix what fails')
  await click('Repeat', '.sheet .segmented button')
  await click('Sun', '.sheet .days .btn')
  await shot('task-plan')
  await click('Save', '.sheet .btn')
  await waitFor(hasText('Run the tests and fix what fails', '.plan .row-title'), 'planned')
  await waitFor(`/Mon Tue Wed Thu Fri Sat \\d\\d:\\d\\d · next/.test(document.querySelector('.plan .row-hint')?.textContent)`, 'its days')
  await shot('tasks')
})

await step('history and health pages', async () => {
  await more('History')
  await waitFor(`document.querySelectorAll('.chart-line').length >= 5`, 'charts')
  await sleep(3000) // the last message has to leave the picture
  const { x, y } = await evaluate(`(() => { const r = document.querySelector('.chart').getBoundingClientRect(); return { x: r.left + r.width / 2, y: r.top + 40 } })()`)
  await send('Input.dispatchMouseEvent', { type: 'mouseMoved', x, y })
  await waitFor(`!!document.querySelector('.chart-cross')`, 'value under the finger')
  await shot('history')
  await more('Health')
  await waitFor(hasText('Telegram bot', '.row-title'), 'checks', 15000)
  await shot('health')
})

await step('connection: a lost computer is shown, and found again', async () => {
  await tab('Home')
  await evaluate(`(() => { const f = window.__fetch = window.fetch; window.fetch = () => Promise.reject(new TypeError('Failed to fetch')) })()`)
  await waitFor(`!!document.querySelector('.offline')`, 'banner', 10000)
  await shot('offline')
  await evaluate(`window.fetch = window.__fetch`)
  await waitFor(`!document.querySelector('.offline')`, 'banner gone', 10000)
})

await step('claude: questions get big buttons, ⏹ stops it, commands in one tap', async () => {
  const screen = `[...document.querySelectorAll('.xterm-rows')].at(-1)?.textContent`
  const say = async text => { await clickSel('.composer textarea'); await typeText(text); await clickSel('.composer .send') }
  await tab('Claude')
  await waitFor(hasText('Connected', '.term-state'), 'connected', 10000)
  await say('ask-numbers')
  await waitFor(`document.querySelectorAll('.ask-option').length === 3`, 'three answers')
  if (!await evaluate(`document.querySelector('.ask-title').textContent.includes('Do you want to proceed?')`)) throw new Error('no question')
  await sleep(500)
  await waitFor(hasText('rm old.txt', '.ask-detail'), 'the command itself')
  await shot('claude-ask')
  await clickSel('.ask-title')
  await waitFor(`!document.querySelector('.ask-option')`, 'folded')
  await clickSel('.ask-title')
  await click('Yes, and always allow', '.ask-option')
  await waitFor(`${screen}.includes('picked:2')`, 'the second answer')
  await waitFor(`!document.querySelector('.ask')`, 'buttons gone')
  await say('ask-arrows')
  await waitFor(`document.querySelectorAll('.ask-option').length === 2`, 'two answers')
  await sleep(500)
  await click('Yes, I trust', '.ask-option')
  await waitFor(`${screen}.includes('chose:Yes, I trust')`, 'moved there, then Enter')
  await say('work-long')
  await clickSel('.composer .stop')
  await waitFor(`${screen}.includes('interrupted')`, 'stopped')
  await waitFor(`!document.querySelector('.composer .stop')`, 'send button back')
  await clickSel('.attach[title="Ready messages"]')
  await waitFor(hasText('/compact', '.commands b'), 'commands')
  await shot('claude-commands')
  await click('/compact', '.commands button')
  await waitFor(`${screen}.includes('[200~/compact[201~')`, 'command sent')
})

await step('claude: its changes are shown, taken back and brought back', async () => {
  const f = n => path.join(home, 'e2e-edit', n)
  const read = n => fs.existsSync(f(n)) ? fs.readFileSync(f(n), 'utf8') : null
  await clickSel('.composer textarea')
  await typeText('edit-files')
  await clickSel('.composer .send')
  await waitFor(`document.querySelector('.changes-btn')?.textContent.includes('2')`, 'two files', 10000)
  await clickSel('.changes-btn')
  await click('notes.md', '.change-head')
  await waitFor(`document.querySelector('.diff .add')?.textContent === '+new line' && document.querySelector('.diff .del')?.textContent === '-old line'`, 'the difference')
  await shot('claude-changes')
  await evaluate(`window.__confirmAnswer = true`)
  await click('Take back', '.change .btn')
  await waitFor(`!!document.querySelector('.change.undone')`, 'marked')
  if (read('notes.md') !== 'title\nold line\nend\n') throw new Error('not taken back: ' + read('notes.md'))
  await click('made.txt', '.change-head')
  await click('Take back', '.change .btn')
  await waitFor(`document.querySelectorAll('.change.undone').length === 2`, 'both marked')
  if (read('made.txt') !== null) throw new Error('new file still there')
  await click('notes.md', '.change-head')
  await click('Bring back', '.change .btn')
  await waitFor(`document.querySelectorAll('.change.undone').length === 1`, 'one marked')
  if (!read('notes.md').includes('new line')) throw new Error('not brought back')
  await click('Keep everything', '.btn')
  await waitFor(`!document.querySelector('.changes-btn') && !document.querySelector('.sheet')`, 'list cleared')
  if (!read('notes.md').includes('new line')) throw new Error('keeping changed the file')
  await evaluate(`window.__confirmAnswer = false`)
})

await step('claude: ready messages and another folder', async () => {
  await tab('Claude')
  await waitFor(hasText('Connected', '.term-state'), 'connected', 10000)
  await clickSel('.icon-btn[title="Ready messages"], .attach[title="Ready messages"]')
  await waitFor(hasText('Continue.', '.prompt'), 'messages')
  await shot('claude-prompts')
  await click('Continue.', '.prompt button')
  await waitFor(`document.querySelector('.composer textarea').value === 'Continue.'`, 'inserted')
  await evaluate(`localStorage.removeItem('omaremote.claudeDraft')`)
  fs.mkdirSync(path.join(home, 'Projects', 'e2e-proj'), { recursive: true })
  await clickSel('button.claude-dir')
  await waitFor(`document.querySelectorAll('.dir-list .row-title').length > 0`, 'folders')
  await type('.sheet input', path.join(home, 'Projects', 'e2e-proj'))
  await click('▶', '.sheet .btn')
  await sleep(1500)
  await waitFor(hasText("Connected", ".term-state"), "started there", 15000)
  await waitFor(hasText('e2e-proj', '.claude-dir'), 'folder shown')
})

await step('files: search below a folder', async () => {
  const p = path.join(home, 'e2e-find', 'a', 'b')
  fs.mkdirSync(p, { recursive: true })
  fs.writeFileSync(path.join(p, 'needle one.txt'), 'x')
  await evaluate(`localStorage.setItem('omaremote.filesPath', ${JSON.stringify(path.join(home, 'e2e-find'))})`)
  await load()
  await unlock()
  await tab('Files')
  await type('.files .inline-form input', 'one needle')
  await click('🔎', '.btn')
  await waitFor(hasText('needle one.txt', '.file-name'), 'found')
  await shot('search')
  await click('needle one.txt', '.file')
  await click('Show in its folder', '.sheet .btn')
  await waitFor(hasText('b', '.crumb'), 'its folder')
})

await step('files: view a text and a picture', async () => {
  const p = path.join(home, 'e2e-view')
  fs.mkdirSync(p, { recursive: true })
  fs.writeFileSync(path.join(p, 'note.txt'), 'read me here')
  fs.copyFileSync(path.join(home, 'e2e photo.png'), path.join(p, 'pic.png'))
  await evaluate(`localStorage.setItem('omaremote.filesPath', ${JSON.stringify(p)})`)
  await load()
  await unlock()
  await tab('Files')
  await click('note.txt', '.file')
  await click('View', '.sheet button')
  await waitFor(hasText('read me here', '.sheet pre'), 'text shown')
  await evaluate(`document.querySelector('.sheet-backdrop').click()`)
  await click('pic.png', '.file')
  await click('View', '.sheet button')
  await waitFor(`document.querySelector('.sheet img')?.naturalWidth === 1`, 'picture shown')
  await evaluate(`document.querySelector('.sheet-backdrop').click()`)
})

await step('files: rename; a name left half-typed never reaches the next file', async () => {
  fs.rmSync(path.join(home, 'e2e-renamed.txt'), { force: true }) // from an earlier run
  fs.writeFileSync(path.join(home, 'e2e-other.txt'), 'x')
  const field = `document.querySelector('.sheet .field input')`
  const setField = v => evaluate(`(e => { e.value = ${JSON.stringify(v)}; e.dispatchEvent(new Event('input', { bubbles: true })) })(${field})`)
  await evaluate(`localStorage.setItem('omaremote.filesPath', ${JSON.stringify(home)})`)
  await load()
  await unlock()
  await tab('Files')
  await click('e2e-download.txt', '.file')
  await waitFor(`${field}?.value === 'e2e-download.txt'`, 'current name in the field')
  await setField('')
  await sleep(150)
  if (await evaluate(`${field}.value`) !== '') throw new Error('the name field cannot be emptied')
  await setField('half-typed.txt')
  await evaluate('window.__confirmAnswer = false')
  await evaluate(`document.querySelector('.sheet-backdrop').click()`)
  await click('e2e-other.txt', '.file')
  await waitFor(`${field}?.value === 'e2e-other.txt'`, 'own name of the next file')
  await setField('e2e-renamed.txt')
  await click('✏️', '.sheet button')
  await waitFor(hasText('e2e-renamed.txt', '.file-list'), 'renamed file listed', 10000)
  if (!fs.existsSync(path.join(home, 'e2e-renamed.txt')) || !fs.existsSync(path.join(home, 'e2e-download.txt'))) throw new Error('wrong file renamed')
})

await step('screen: leaving the page while live view starts leaves no stream', async () => {
  await tab('Screen')
  await waitFor(finder('Live', '.btn') + ' !== null', 'live button')
  await evaluate(`(() => { ${finder('Live', '.btn')}.click(); ${finder('Files', '.tabbtn')}.click() })()`)
  await sleep(2500)
  const frames = await evaluate(`new Promise(r => { let n = 0; const o = URL.createObjectURL; URL.createObjectURL = b => { n++; return o.call(URL, b) }; setTimeout(() => { URL.createObjectURL = o; r(n) }, 2000) })`)
  if (frames) throw new Error(frames + ' frames still arriving')
})

await step('security: change the PIN with the pin pad (twice)', async () => {
  await openMore('Security')
  await click('Change PIN')
  await waitFor(hasText('New PIN', '.sheet'), 'new PIN sheet')
  await pin('1357')
  await waitFor(hasText('Repeat the PIN', '.sheet'), 'confirm sheet')
  await pin('2468')
  await waitFor(hasText('do not match', '.sheet'), 'mismatch error')
  await pin('2580')
  await pin('2580')
  await waitFor(hasText('PIN saved', '.toasts'), 'PIN saved toast', 10000)
  await waitFor(hasText('🔓', '.topbar'), 'unlocked indicator')
  await shot('security-pin-set')
})

await step('reopening shows the lock screen; wrong PIN rejected, right PIN opens the panel', async () => {
  await load()
  await waitFor(hasText('Enter your PIN', '.lock-screen'), 'lock screen')
  if (await evaluate(`!!document.querySelector('.tabbar')`)) throw new Error('panel visible while locked')
  await shot('lock-screen')
  await pin('0000')
  await waitFor(hasText('Wrong PIN', '.pin-error'), 'wrong PIN error')
  await pin('2580')
  await waitFor(appReady, 'panel after unlock', 10000)
  await tab('Files')
  await waitFor(`document.querySelectorAll('.file').length > 0`, 'files after unlock', 10000)
  await waitFor(hasText('🔓', '.topbar'), 'unlocked')
})

await step('security: register Face ID (stubbed BiometricManager)', async () => {
  await openMore('Security')
  await click('Enable', '.card-actions button')
  await waitFor(hasText('Biometrics enabled', '.toasts'), 'biometric saved', 10000)
  const calls = await tgCalls()
  if (!calls.some(c => c[0] === 'bio.update' && c[1] === 'set')) throw new Error('token not stored on device')
  await shot('security-biometric')
})

await step('reopening unlocks with Face ID automatically', async () => {
  await load()
  await waitFor(appReady, 'panel after Face ID', 10000)
  await tab('Files')
  await waitFor(`document.querySelectorAll('.file').length > 0`, 'files after biometric unlock', 10000)
  const calls = await tgCalls()
  if (!calls.some(c => c[0] === 'bio.authenticate')) throw new Error('biometric prompt not used')
})

await step('sessions list shows this panel; processes load', async () => {
  await openMore('Security')
  await waitFor(hasText('this', '.badge'), 'current session badge')
  await openMore('Processes')
  await waitFor(`document.querySelectorAll('.proc:not(.head)').length > 5`, 'process rows', 10000)
  await click('RAM', '.segmented button')
  await waitFor(`document.querySelector('.segmented .active')?.textContent === 'RAM'`, 'sorted by RAM')
  await shot('processes')
})

await step('quick command and macro run', async () => {
  await openMore('Quick command')
  await clickSel('.field input')
  await typeText('echo quick-$((3*3))')
  await pressEnter()
  await waitFor(hasText('quick-9', 'pre.output'), 'quick command output', 10000)
  await openMore('Macros')
  await waitFor(`document.querySelectorAll('.macro').length >= 1`, 'macros')
  await clickSel('.macro-run')
  await waitFor(`document.querySelector('pre.output')?.textContent.length > 0`, 'macro output', 20000)
  await shot('macros')
})

await step('read-only pages render (power, media, windows, omarchy, log)', async () => {
  await openMore('Power')
  await waitFor(hasText('Shut', '.tile'), 'power tiles')
  await shot('power')
  await openMore('Sound & media')
  await waitFor(`document.querySelector('.card') !== null`, 'media card', 10000)
  await openMore('Windows')
  await waitFor(`document.querySelector('.ws-grid, .empty') !== null`, 'windows', 10000)
  await shot('windows')
  await openMore('Omarchy')
  await waitFor(`document.querySelector('.theme-grid, .empty') !== null`, 'omarchy', 10000)
  await shot('omarchy')
  await openMore('Activity log')
  await waitFor(`document.querySelectorAll('.log-row').length > 3`, 'log rows', 10000)
  await waitFor(hasText('elevate', '.log'), 'elevate entry logged')
  await shot('log')
})

await step('power popup cancelled does nothing', async () => {
  await openMore('Power')
  await evaluate("window.__popupAnswer = ''")
  await click('Sleep', '.tile')
  const calls = await waitFor(`(window.__tgCalls || []).filter(c => c[0] === 'popup')`, 'confirmation popup')
  if (!calls.length) throw new Error('no popup')
  await sleep(400)
  if (await evaluate(hasText('the computer is executing it', '.toasts'))) throw new Error('action ran without confirmation')
})

await step('English: every page fully translated', async () => {
  const problems = await sweepPages('en')
  await shot('more-en')
  if (problems.length) throw new Error(problems.slice(0, 8).join('; '))
})

await step('Russian: switch, every page fully translated', async () => {
  await switchLanguage('en', 'Русский', 'ru')
  const problems = await sweepPages('ru')
  await shot('more-ru')
  if (problems.length) throw new Error(problems.slice(0, 8).join('; '))
})

await step('the language picker has only Russian and English; back to English', async () => {
  await tab(dicts.ru['tab.more'])
  await click(dicts.ru['page.settings'], '.row-click')
  // The settings load over the network first: wait for the picker.
  const options = await waitFor(`(s => s ? [...s.querySelectorAll('button')].map(b => b.textContent.trim()) : null)(document.querySelector('.segmented'))`, 'language picker', 10000)
  if (JSON.stringify(options) !== JSON.stringify(['Русский', 'English'])) throw new Error('language options ' + JSON.stringify(options))
  await shot('settings-languages')
  await evaluate('window.__back && window.__back()')
  await switchLanguage('ru', 'English', 'en')
})

await step('screen: live view streams frames, then stops', async () => {
  await tab('Screen')
  await click('Live', '.btn')
  await waitFor(`/[0-9.]+ fps/.test(document.querySelector('.live-badge')?.textContent || '')`, 'fps counter', 15000)
  await shot('live')
  await click('Stop', '.btn')
  await waitFor(`!document.querySelector('.live-badge')`, 'live stopped')
})

await step('back button and bot side effects', async () => {
  await openMore('Settings')
  const back = await evaluate('window.Telegram.WebApp.BackButton.isVisible')
  if (!back) throw new Error('Telegram BackButton not shown on a sub page')
  await evaluate('window.__back && window.__back()')
  await waitFor(`!document.querySelector('.back')`, 'back to root')
  const calls = await (await fetch(`${tg}/_test/calls?since=0`)).json()
  const menu = calls.find(c => c.method === 'setChatMenuButton' && JSON.stringify(c.params).includes('web_app'))
  if (!menu) throw new Error('bot never set the WebApp menu button')
  const alerts = calls.filter(c => c.method === 'sendMessage').map(c => String(c.params.text))
  if (!alerts.some(t => t.includes('PIN'))) throw new Error('PIN change was not announced in the chat')
  if (!alerts.some(t => /Face ID|biometri/i.test(t))) throw new Error('biometric registration was not announced in the chat')
})

// ---------- report ----------
const unexpectedHttp = httpErrors.filter(e => !/^(403|401) /.test(e))
const failed = results.filter(r => !r.ok)
console.log(`\n${results.length - failed.length}/${results.length} steps passed`)
if (problems.length) console.log('page problems:\n  ' + [...new Set(problems)].join('\n  '))
if (unexpectedHttp.length) console.log('HTTP errors:\n  ' + [...new Set(unexpectedHttp)].join('\n  '))
console.log('screenshots: ' + out)
ws.close()
await fetch(`http://127.0.0.1:${cdp}/json/close/${target.id}`).catch(() => {})
process.exit(failed.length || problems.length || unexpectedHttp.length ? 1 : 0)
