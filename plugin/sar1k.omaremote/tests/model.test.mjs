// Run with: node --test plugin/sar1k.omaremote/tests/
import { test } from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const dir = path.join(path.dirname(fileURLToPath(import.meta.url)), '..')
const src = fs.readFileSync(path.join(dir, 'Model.js'), 'utf8').replace(/^\.pragma library\s*$/m, '')
const names = [...src.matchAll(/^function (\w+)/gm)].map(m => m[1])
const M = new Function(`${src}\nreturn { ${names.join(', ')}, GLYPH_ON, GLYPH_OFF, GLYPH_ACTIVE, SERVICE_VERSION }`)()
const qml = fs.readFileSync(path.join(dir, 'Panel.qml'), 'utf8')
const catalogs = Object.fromEntries(['en', 'ru'].map(l => [l, JSON.parse(fs.readFileSync(path.join(dir, 'i18n', `${l}.json`), 'utf8'))]))

test('phase covers every state', () => {
  const st = { configured: true, enabled: true, bot_state: 'online', active: false }
  assert.equal(M.phase(st, true, true), 'missing')
  assert.equal(M.phase(st, false, false), 'down')
  assert.equal(M.phase(null, true, false), 'down')
  assert.equal(M.phase({ ...st, configured: false }, true, false), 'setup')
  assert.equal(M.phase({ ...st, enabled: false }, true, false), 'off')
  assert.equal(M.phase({ ...st, bot_state: 'error' }, true, false), 'error')
  assert.equal(M.phase({ ...st, bot_state: 'starting' }, true, false), 'starting')
  assert.equal(M.phase(st, true, false), 'online')
  assert.equal(M.phase({ ...st, active: true }, true, false), 'active')
})

test('icon state', () => {
  assert.equal(M.glyph('active'), M.GLYPH_ACTIVE)
  assert.equal(M.glyph('online'), M.GLYPH_ON)
  assert.equal(M.glyph('off'), M.GLYPH_OFF)
  assert.ok(M.urgent('active') && M.urgent('error') && !M.urgent('online'))
  assert.ok(M.dimmed('off') && M.dimmed('down') && !M.dimmed('online') && !M.dimmed('active'))
  // The md- glyphs are outside the BMP: each must be a single code point.
  for (const g of [M.GLYPH_ON, M.GLYPH_OFF, M.GLYPH_ACTIVE]) assert.equal([...g].length, 1)
})

test('parseLine accepts status and offline only', () => {
  assert.deepEqual(M.parseLine('{"event":"offline"}'), { kind: 'offline' })
  const s = M.parseLine('{"event":"status","data":{"enabled":true}}\n')
  assert.equal(s.kind, 'status')
  assert.equal(s.data.enabled, true)
  for (const bad of ['', 'garbage', '{"event":"status"}', '{"event":"other","data":{}}', 'null', '[]', '{"event":"status","data":"x"}']) {
    assert.equal(M.parseLine(bad), null, bad)
  }
  assert.equal(M.parseLine('{"event":"status","data":{"x":"' + 'a'.repeat(70000) + '"}}'), null)
})

test('parseResult', () => {
  assert.deepEqual(M.parseResult('{"ok":true,"data":{"username":"bot"}}'), { ok: true, error: '', data: { username: 'bot' } })
  const r = M.parseResult('{"ok":false,"error":"Telegram rejected the token"}\n')
  assert.equal(r.ok, false)
  assert.equal(r.error, 'Telegram rejected the token')
  assert.equal(M.parseResult('').ok, false)
  assert.equal(M.parseResult('panic: boom').ok, false)
})

test('clean strips control and bidi characters and caps length', () => {
  assert.equal(M.clean('a\u0000b\u001b[31mc\u202Ed'), 'ab[31mcd')
  assert.equal(M.clean(null), '')
  assert.equal(M.clean('x'.repeat(500), 10).length, 10)
})

test('validators', () => {
  assert.ok(M.validToken('123456789:AAH-abcdefghijklmnopqrstuvwxyz0123456'))
  assert.ok(M.validToken('  123456789:AAH-abcdefghijklmnopqrstuvwxyz0123456 \n'))
  assert.ok(!M.validToken('123456789:short'))
  assert.ok(!M.validToken('12345678 9:AAH-abcdefghijklmnopqrstuvwxyz0123456'))
  assert.ok(M.validAdmin('123456789') && M.validAdmin('777') && !M.validAdmin('0123') && !M.validAdmin('0') && !M.validAdmin('-5') && !M.validAdmin('12a45') && !M.validAdmin('12345678901234567'))
  assert.ok(M.validPin('2580') && M.validPin('123456789012') && !M.validPin('123') && !M.validPin('1234567890123') && !M.validPin('12 4'))
})

test('webapp url and host are only shown for plain https links', () => {
  const ok = { webapp_url: 'https://abc-def.trycloudflare.com/0123abcd/' }
  assert.equal(M.webappUrl(ok), ok.webapp_url)
  assert.equal(M.webappHost(ok), 'abc-def.trycloudflare.com')
  for (const u of ['http://x.com/a/', 'https://x.com/a/?q=<b>', 'javascript:alert(1)', 'https://x.com/a b/', '']) {
    assert.equal(M.webappUrl({ webapp_url: u }), '', u)
  }
})

test('warnings drop unknown codes', () => {
  assert.deepEqual(M.warnings({ warnings: ['no_second_factor', 'evil<b>', 'no_second_factor', 'cloudflared_missing'] }), ['no_second_factor', 'cloudflared_missing'])
  assert.deepEqual(M.warnings(null), [])
})

test('bot handle is sanitised', () => {
  assert.equal(M.botHandle({ bot_username: 'my_bot' }), '@my_bot')
  assert.equal(M.botHandle({ bot_username: '<img src=x>' }), '@imgsrcx')
  assert.equal(M.botHandle({}), '')
})

test('time helpers', () => {
  const now = Date.parse('2026-12-08T12:30:00Z')
  assert.equal(M.minutesAgo('2026-12-08T12:00:00Z', now), 30)
  assert.equal(M.minutesAgo('nope', now), -1)
  assert.match(M.clock('2026-12-08T12:05:00Z'), /^\d\d:\d\d$/)
})

// --- QML safety: every Text renders plain text -------------------------------

test('every Text in Panel.qml sets textFormat: Text.PlainText', () => {
  const lines = qml.split('\n')
  const offenders = []
  lines.forEach((line, i) => {
    if (!/(^|[\s:])Text\s*\{/.test(line) || /TextField|TextMetrics/.test(line)) return
    // Look ahead within the block for the textFormat line.
    const block = lines.slice(i, i + 8).join('\n')
    if (!/textFormat:\s*Text\.PlainText/.test(block)) offenders.push(`${i + 1}: ${line.trim()}`)
  })
  assert.deepEqual(offenders, [])
})

test('no secret ever goes on a command line', () => {
  // set-token and pin set pass the value as the third run() argument (stdin).
  assert.match(qml, /root\.run\("set-token", \["set-token"\], tokenField\.text\.trim\(\)\)/)
  assert.match(qml, /root\.run\("pin-set", \["pin", "set"\], pinField\.text\)/)
  assert.doesNotMatch(qml, /\["set-token",\s*tokenField/)
  assert.doesNotMatch(qml, /\["pin",\s*"set",\s*pinField/)
})

// --- translations --------------------------------------------------------------

test('catalogs have the same keys and plural shapes', () => {
  const keys = Object.keys(catalogs.en).sort()
  for (const [lang, cat] of Object.entries(catalogs)) {
    assert.deepEqual(Object.keys(cat).sort(), keys, lang)
    for (const k of keys) {
      const plural = typeof catalogs.en[k] === 'object'
      assert.equal(typeof cat[k] === 'object', plural, `${lang} ${k} plural mismatch`)
      if (plural) assert.ok('other' in cat[k], `${lang} ${k} needs "other"`)
      if (plural && lang === 'ru') for (const c of ['one', 'few', 'many']) assert.ok(c in cat[k], `ru ${k} needs "${c}"`)
      const placeholders = s => (JSON.stringify(s).match(/%\d/g) || []).sort().filter((v, i, a) => a.indexOf(v) === i).join()
      assert.equal(placeholders(cat[k]), placeholders(catalogs.en[k]), `${lang} ${k} placeholders`)
    }
  }
})

test('every key used in Panel.qml exists', () => {
  const used = new Set([...qml.matchAll(/strings\.tn?\("([a-zA-Z.\-]+)"/g)].map(m => m[1]))
  const dynamic = {
    'phase.': ['missing', 'down', 'setup', 'off', 'starting', 'error', 'online', 'active', 'onlineBot', 'activeBot'],
    'notice.': ['enable', 'disable', 'set-token', 'set-admin', 'pin-set', 'pin-clear', 'biometric-reset', 'revoke', 'restart-tunnel', 'cancel', 'autostart', 'panic'],
    'warning.': ['not_configured', 'cloudflared_missing', 'no_second_factor'],
    'tunnel.': ['off', 'starting', 'ready', 'error', 'missing'],
    'power.': ['shutdown', 'reboot', 'suspend', 'hibernate', 'lock', 'logout'],
    'source.': ['bot', 'webapp', 'panel', 'system'],
  }
  for (const [prefix, list] of Object.entries(dynamic)) for (const k of list) used.add(prefix + k)
  // run("<action>", ...) actions all need a notice.
  for (const m of qml.matchAll(/root\.run\("([a-z\-]+)"/g)) if (m[1] !== 'test') used.add('notice.' + m[1])
  const missing = [...used].filter(k => !(k in catalogs.en) && !k.endsWith('.'))
  assert.deepEqual(missing, [])
})

test('the widget offers the service version its installer pins', () => {
  const sh = fs.readFileSync(path.join(dir, 'install-service.sh'), 'utf8')
  const pinned = /^version=v(\d+\.\d+\.\d+)$/m.exec(sh)
  assert.ok(pinned, 'install-service.sh pins a version')
  assert.equal(M.SERVICE_VERSION, pinned[1])
  for (const arch of ['x86_64', 'aarch64']) {
    assert.match(sh, new RegExp(`^sha256_${arch}=[0-9a-f]{64}$`, 'm'), `pinned sum for ${arch}`)
  }
})

test('serviceOutdated compares x.y.z and ignores unknown versions', () => {
  const [a, b, c] = M.SERVICE_VERSION.split('.').map(Number)
  assert.equal(M.serviceOutdated(`v${a}.${b}.${c} (abc1234)`), false)
  assert.equal(M.serviceOutdated(`v${a}.${b}.${c + 1}`), false)
  assert.equal(M.serviceOutdated(`v${a + 1}.0.0-dev`), false)
  assert.equal(M.serviceOutdated(c > 0 ? `v${a}.${b}.${c - 1} (abc1234)` : `v${a}.${b - 1}.9`), true)
  assert.equal(M.serviceOutdated('dev'), false)
  assert.equal(M.serviceOutdated(''), false)
  assert.equal(M.serviceOutdated(undefined), false)
})
