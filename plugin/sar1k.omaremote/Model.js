.pragma library

// Pure helpers for the Omaremote bar widget. No QML types here, so the file
// can be unit-tested with plain Node (see tests/model.test.mjs).

var GLYPH_ON = "\u{F0454}"   // md-remote
var GLYPH_OFF = "\u{F0EC4}"  // md-remote_off
var GLYPH_ACTIVE = "\u{F1483}" // md-monitor_share

// The service release install-service.sh installs (pinned there with its
// SHA-256 sums; `make release` updates both).
var SERVICE_VERSION = "0.1.2"

// The x.y.z of a version string such as "v0.1.2 (fecfa76)", or null.
function versionParts(v) {
  var m = /^v?(\d+)\.(\d+)\.(\d+)/.exec(String(v || ""))
  return m ? [Number(m[1]), Number(m[2]), Number(m[3])] : null
}

// Whether the running service is older than the one install-service.sh
// installs. Unknown or development versions are never called outdated.
function serviceOutdated(running) {
  var have = versionParts(running)
  var want = versionParts(SERVICE_VERSION)
  if (!have || !want) return false
  for (var i = 0; i < 3; i++) {
    if (have[i] !== want[i]) return have[i] < want[i]
  }
  return false
}

// Daemon output is untrusted text: strip control characters and cap length.
function clean(value, max) {
  var s = String(value === undefined || value === null ? "" : value)
  s = s.replace(/[\u0000-\u0008\u000B-\u001F\u007F-\u009F‪-‮⁦-⁩]/g, "")
  var limit = max || 300
  return s.length > limit ? s.slice(0, limit - 1) + "…" : s
}

// One line of `omaremote watch`. Returns {kind: "status", data} or
// {kind: "offline"} or null for anything unrecognised.
function parseLine(line) {
  var text = String(line || "").trim()
  if (text === "" || text.length > 65536) return null
  var msg
  try { msg = JSON.parse(text) } catch (e) { return null }
  if (!msg || typeof msg !== "object") return null
  if (msg.event === "offline") return { kind: "offline" }
  if (msg.event === "status" && msg.data && typeof msg.data === "object") return { kind: "status", data: msg.data }
  return null
}

// Result of `omaremote <cmd> --json`: {ok, error, data}.
function parseResult(text) {
  var lines = String(text || "").trim().split("\n")
  for (var i = lines.length - 1; i >= 0; i--) {
    try {
      var r = JSON.parse(lines[i])
      if (r && typeof r === "object" && "ok" in r) return { ok: !!r.ok, error: clean(r.error || "", 400), data: r.data }
    } catch (e) {}
  }
  return { ok: false, error: clean(text || "no response", 400), data: null }
}

// The widget's coarse state.
//   missing   the omaremote binary is not installed
//   down      the daemon is not running
//   setup     token or admin id missing
//   off       configured but switched off
//   starting  bot connecting / tunnel coming up
//   error     bot rejected (bad token, conflict…)
//   online    ready, nobody connected
//   active    someone is using it right now
function phase(st, daemonUp, cliMissing) {
  if (cliMissing) return "missing"
  if (!daemonUp || !st) return "down"
  if (!st.configured) return "setup"
  if (!st.enabled) return "off"
  if (st.bot_state === "error") return "error"
  if (st.bot_state !== "online") return "starting"
  if (st.active) return "active"
  return "online"
}

function glyph(p) {
  if (p === "active") return GLYPH_ACTIVE
  if (p === "online" || p === "starting") return GLYPH_ON
  return GLYPH_OFF
}

// Whether the bar icon should be drawn in the urgent colour.
function urgent(p) {
  return p === "active" || p === "error"
}

// Whether the bar icon should be dimmed.
function dimmed(p) {
  return p === "off" || p === "setup" || p === "down" || p === "missing" || p === "starting"
}

function validToken(s) {
  return /^[0-9]{5,16}:[A-Za-z0-9_-]{30,64}$/.test(String(s || "").trim())
}

function validAdmin(s) {
  // Same rule as the daemon: any positive number (old accounts have short IDs).
  return /^[1-9][0-9]{0,15}$/.test(String(s || "").trim())
}

function validPin(s) {
  return /^[0-9]{4,12}$/.test(String(s || ""))
}

// "@name" for a bot username, "" when unknown.
function botHandle(st) {
  var u = st && st.bot_username ? clean(st.bot_username, 64).replace(/[^A-Za-z0-9_]/g, "") : ""
  return u ? "@" + u : ""
}

// Minutes since an ISO time, or -1.
function minutesAgo(iso, nowMs) {
  if (!iso) return -1
  var t = Date.parse(iso)
  if (!isFinite(t)) return -1
  return Math.max(0, Math.floor(((nowMs || Date.now()) - t) / 60000))
}

// "HH:MM" of an ISO time in local time.
function clock(iso) {
  var t = Date.parse(iso || "")
  if (!isFinite(t)) return ""
  var d = new Date(t)
  var h = d.getHours(), m = d.getMinutes()
  return (h < 10 ? "0" : "") + h + ":" + (m < 10 ? "0" : "") + m
}

// Known warning codes; unknown ones are dropped rather than shown raw.
var WARNINGS = ["not_configured", "cloudflared_missing", "no_second_factor"]

function warnings(st) {
  var out = []
  var list = st && st.warnings instanceof Array ? st.warnings : []
  for (var i = 0; i < list.length; i++) {
    if (WARNINGS.indexOf(list[i]) !== -1 && out.indexOf(list[i]) === -1) out.push(list[i])
  }
  return out
}

// The public WebApp link, only if it is a plain https URL.
function webappUrl(st) {
  var u = st && st.webapp_url ? String(st.webapp_url) : ""
  return /^https:\/\/[A-Za-z0-9.-]+(:[0-9]+)?\/[A-Za-z0-9_\-\/]*$/.test(u) ? u : ""
}

// Host part of the WebApp link for display (the secret path stays hidden).
function webappHost(st) {
  var u = webappUrl(st)
  var m = u.match(/^https:\/\/([^\/]+)/)
  return m ? m[1] : ""
}
