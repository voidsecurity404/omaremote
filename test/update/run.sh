#!/usr/bin/env bash
# An update started from the panel, from the first request to the message in
# the chat: a good release, a download that was tampered with, and a release
# that does not come up and has to be rolled back.
#
# Everything is a stand-in: its own home, a fake Telegram, a local "GitHub",
# and a systemctl / systemd-run that only know this test's daemon.
#
#   test/update/run.sh [work-dir]
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
OUT=${1:-$(mktemp -d)}; rm -rf "$OUT"; mkdir -p "$OUT"/{home/.local/bin,run,bin,www,omr/config}; OUT=$(realpath "$OUT")
TOKEN=123456789:AAH-update_test_token_00000000000000; SECRET=updatetestsecret0123456789abcdef
read -r TG WEB WWW < <(python3 -c 'import socket
s=[socket.socket() for _ in range(3)]
[x.bind(("127.0.0.1",0)) for x in s]; print(*[x.getsockname()[1] for x in s])')
cd "$ROOT"
build() { go build -ldflags "-X omaremote/internal/version.Version=$1" -o "$2" "${3:-./cmd/omaremote}"; }
build v9.0.0 "$OUT/v9.0.0" & build v9.1.0 "$OUT/v9.1.0" & go build -o "$OUT/faketg" ./tools/faketg & wait
arch=$(uname -m)
release() { # tag, program
  local n=omaremote-$1-linux-$arch d=$OUT/www/download/$1; mkdir -p "$d/$n/bin" "$d/$n/packaging/systemd"
  cp -r scripts "$d/$n/"; cp packaging/systemd/omaremote.service "$d/$n/packaging/systemd/"; cp README.md LICENSE "$d/$n/"
  cp "$2" "$d/$n/bin/omaremote"; tar -C "$d" -czf "$d/$n.tar.gz" "$n"; rm -rf "${d:?}/$n"; (cd "$d" && sha256sum ./*.tar.gz | sed 's| \./| |' >SHA256SUMS)
}
release v9.1.0 "$OUT/v9.1.0"
release v9.2.0 "$OUT/v9.1.0"; echo tampered >>"$OUT/www/download/v9.2.0/omaremote-v9.2.0-linux-$arch.tar.gz"
printf '#!/bin/sh\n[ "$1" = version ] && { echo "omaremote v9.3.0"; exit; }\n[ "$1" = apply-update ] && exec "%s/v9.1.0" "$@"\nexit 1\n' "$OUT" >"$OUT/v9.3.0"; chmod +x "$OUT/v9.3.0"
release v9.3.0 "$OUT/v9.3.0"

cat >"$OUT/bin/systemctl" <<S
#!/bin/bash
echo "\$*" >>"$OUT/systemctl.log"
case "\$*" in *"restart omaremote.service"*)
  p=\$(cat "$OUT/pid"); kill "\$p" 2>/dev/null; while kill -0 "\$p" 2>/dev/null; do sleep 0.05; done; exec "$OUT/bin/start-daemon";; esac
S
cat >"$OUT/bin/start-daemon" <<S
#!/bin/bash
setsid env OMAREMOTE_RELEASES=http://127.0.0.1:$WWW OMAREMOTE_UPDATE_WAIT=6s "$OUT/home/.local/bin/omaremote" daemon </dev/null >>"$OUT/daemon.log" 2>&1 &
echo \$! >"$OUT/pid"
S
cat >"$OUT/bin/systemd-run" <<S
#!/bin/bash
while [[ \$1 == --* ]]; do [[ \$1 == --setenv=* ]] && export "\${1#--setenv=}"; shift; done
setsid "\$@" </dev/null >>"$OUT/helper.log" 2>&1 &
S
printf '#!/bin/sh\n' >"$OUT/bin/cloudflared"; chmod +x "$OUT"/bin/*
cat >"$OUT/omr/config/config.json" <<S
{"admin_id":4242,"language":"en","autostart":true,"telegram_api":"http://127.0.0.1:$TG","tunnel":{"provider":"manual","public_url":"https://127.0.0.1:1","listen_addr":"127.0.0.1:$WEB"},"claude":{"enabled":false},
 "alerts":{"online":false,"power":false,"battery":false,"temperature":false,"disk":false}}
S
printf '{"bot_token":"%s","path_secret":"%s"}' "$TOKEN" "$SECRET" >"$OUT/omr/config/secrets.json"
cp "$OUT/v9.0.0" "$OUT/home/.local/bin/omaremote"; mkdir -p "$OUT/home/.config/systemd/user"; echo "# old unit" >"$OUT/home/.config/systemd/user/omaremote.service"

export HOME=$OUT/home OMAREMOTE_HOME=$OUT/omr XDG_RUNTIME_DIR=$OUT/run PATH=$OUT/bin:/usr/bin:/bin DBUS_SESSION_BUS_ADDRESS=unix:path=/nonexistent DBUS_SYSTEM_BUS_ADDRESS=unix:path=/nonexistent
unset XDG_CONFIG_HOME XDG_STATE_HOME XDG_CACHE_HOME
"$OUT/faketg" -addr "127.0.0.1:$TG" -token "$TOKEN" 2>"$OUT/faketg.log" & A=$!
python3 -c "
import http.server,sys
class H(http.server.SimpleHTTPRequestHandler):
    def log_message(s,*a): pass
    def do_HEAD(s):
        s.send_response(302); s.send_header('Location','/tag/'+open('$OUT/latest').read().strip()); s.end_headers()
import functools
http.server.ThreadingHTTPServer(('127.0.0.1',$WWW),functools.partial(H,directory='$OUT/www')).serve_forever()" & B=$!
trap 'kill $A $B "$(cat "$OUT/pid")" 2>/dev/null || true' EXIT
echo v9.1.0 >"$OUT/latest"; "$OUT/bin/start-daemon"

python3 - "$OUT" "$TG" "$WEB" "$TOKEN" "$SECRET" <<'P'
import sys,json,time,hmac,hashlib,urllib.request,urllib.parse,urllib.error,os
OUT,TG,WEB,TOKEN,SECRET=sys.argv[1:]; base=f"http://127.0.0.1:{WEB}/{SECRET}/api/"; bad=0
def http(m,u,b=None,h={}):
    r=urllib.request.Request(u,method=m,data=None if b is None else json.dumps(b).encode(),headers={"Content-Type":"application/json",**h})
    try:
        with urllib.request.urlopen(r,timeout=30) as x: return x.status,json.loads(x.read() or b"null")
    except urllib.error.HTTPError as e: return e.code,json.loads(e.read() or b"null")
def login(first=False):
    f={"auth_date":str(int(time.time())),"query_id":"q%d"%time.time_ns(),"user":json.dumps({"id":4242})}
    k=hmac.new(b"WebAppData",TOKEN.encode(),hashlib.sha256).digest()
    f["hash"]=hmac.new(k,"\n".join(f"{a}={f[a]}" for a in sorted(f)).encode(),hashlib.sha256).hexdigest()
    for _ in range(100):
        try: t=http("POST",base+"auth",{"init_data":urllib.parse.urlencode(f)})[1]["token"]; break
        except (OSError,KeyError,TypeError): time.sleep(.1)
    h={"Authorization":"Bearer "+t}
    http("POST",base+("pin" if first else "elevate"),{"pin":"4826"},h); return h
def ok(n,c,x=""):
    global bad; bad+=not c; print("  ✓" if c else "  ✗",n,"" if c else x,flush=True)
def msg(want,since,t=25):
    end=time.time()+t
    while time.time()<end:
        for c in http("GET",f"http://127.0.0.1:{TG}/_test/calls?since={since}")[1] or []:
            if c["method"]=="sendMessage" and want in str(c["params"].get("text")): return c["params"]["text"]
        time.sleep(.2)
seq=lambda: max([c.get("seq",0) for c in http("GET",f"http://127.0.0.1:{TG}/_test/calls?since=0")[1] or []]+[0])
exe=lambda: hashlib.sha256(open(OUT+"/home/.local/bin/omaremote","rb").read()).hexdigest()
file=lambda v: hashlib.sha256(open(f"{OUT}/{v}","rb").read()).hexdigest()
unit=lambda: open(OUT+"/home/.config/systemd/user/omaremote.service").read()
h=login(True); time.sleep(1)
u=http("GET",base+"update",h=h)[1]; ok("a newer release is found",u["available"] and u["possible"] and u["latest"]=="v9.1.0",u)
t=http("POST",base+"tasks",{"kind":"shell","command":"sleep 60"},h)[1]
ok("no update while a task runs",http("POST",base+"update",{},h)[0]==400); http("POST",base+f"tasks/{t['id']}/stop",{},h)
s=seq(); ok("update starts",http("POST",base+"update",{},h)[0]==200)
ok("the chat is told",msg("updated to <b>v9.1.0",s),open(OUT+"/helper.log").read()[-600:] if os.path.exists(OUT+"/helper.log") else "")
ok("the new program runs",exe()==file("v9.1.0") and "WatchdogSec" in unit())
h=login(); u=http("GET",base+"update",h=h)[1]; ok("nothing newer now",u["current"]=="v9.1.0" and not u["available"],u)
ok("no update without need",http("POST",base+"update",{},h)[0]==400)

def restart():
    os.system(OUT+"/bin/systemctl --user restart omaremote.service"); return login()
open(OUT+"/latest","w").write("v9.2.0"); h=restart(); http("GET",base+"update",h=h)
http("POST",base+"update",{},h)
for _ in range(50):
    u=http("GET",base+"update",h=h)[1]
    if u["error"]: break
    time.sleep(.1)
ok("a tampered download is refused","checksum" in u["error"] and exe()==file("v9.1.0"),u)

open(OUT+"/latest","w").write("v9.3.0"); h=restart(); http("GET",base+"update",h=h); before=open(OUT+"/omr/config/config.json").read()
s=seq(); http("POST",base+"update",{},h); m=msg("The update to v9.3.0 did not work",s,40)
ok("a release that does not start is rolled back",m and "v9.1.0</b> is back" in m and exe()==file("v9.1.0"),(m,open(OUT+"/helper.log").read()[-600:]))
h=login(); ok("and the old one answers again",http("GET",base+"update",h=h)[1]["current"]=="v9.1.0")
ok("with its settings",open(OUT+"/omr/config/config.json").read()==before)
print("update:", "all passed" if not bad else f"{bad} failed"); sys.exit(bad>0)
P
