#!/usr/bin/env python3
"""Every API action, chat command and chat button, once, against a real daemon.

Nothing real is touched: the daemon gets its own home and runtime folder, a
fake Telegram, a fake Hyprland socket, no system bus, and stand-ins for every
desktop program (power, lock, clipboard, typing, camera, volume...) that only
write down how they were called. So even shutdown and panic are safe to test.

    test/functions/run.py [work-dir]
"""
import hashlib, hmac, json, os, re, shutil, signal, socket, subprocess, sys, tempfile, threading, time
import urllib.error, urllib.parse, urllib.request, zipfile, io

ROOT = os.path.realpath(os.path.join(os.path.dirname(__file__), "../.."))
OUT = os.path.realpath(sys.argv[1] if len(sys.argv) > 1 else tempfile.mkdtemp(prefix="omaremote-fn."))
TOKEN, ADMIN, SECRET, PIN = "123456789:AAH-functions_test_token_00000000000", 4242, "functionstestsecret0123456789abc", "4826"
HOME, RUN, BIN, LOG = (os.path.join(OUT, d) for d in ("home", "run", "bin", "calls.log"))
for d in (HOME, RUN, BIN, OUT + "/cfg"):
    shutil.rmtree(d, ignore_errors=True); os.makedirs(d, mode=0o700)
open(LOG, "w").close()


def port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0)); return s.getsockname()[1]


TG, WEB = port(), port()
subprocess.run(["go", "build", "-o", OUT + "/omaremote", "./cmd/omaremote"], cwd=ROOT, check=True)
subprocess.run(["go", "build", "-o", OUT + "/faketg", "./tools/faketg"], cwd=ROOT, check=True)

# --- stand-ins ---------------------------------------------------------------
STUBS = {
    "omarchy": 'case "$*" in "theme list") printf "Tokyo Night\\nGruvbox\\n";; "theme current") echo "Tokyo Night";; *status) echo "{\\"enabled\\":false}";; esac',
    "omarchy-shell": "echo off", "omarchy-system-lock": "", "uwsm": "", "uwsm-app": "", "systemctl": "", "loginctl": "",
    "notify-send": "", "xdg-open": "", "wtype": "cat >/dev/null", "wl-copy": f'cat >"{OUT}/clip"',
    "wl-paste": f'case "$*" in *list-types*) echo text/plain;; *) cat "{OUT}/clip";; esac',
    "wpctl": 'case "$1" in get-volume) echo "Volume: 0.45";; esac',
    "brightnessctl": 'case "$*" in *-m*) echo "bl,backlight,120,50%,240";; esac',
    "powerprofilesctl": 'case "$1" in get) echo balanced;; list) printf "* balanced:\\n  power-saver:\\n";; esac',
    "grim": 'case "$*" in *jpeg*) printf "\\377\\330\\377JPEG";; *) printf "\\211PNG";; esac',
    "ffmpeg": 'printf "\\377\\330\\377CAMERA"',
    "gpu-screen-recorder": 'while [ $# -gt 1 ]; do [ "$1" = -o ] && f=$2; shift; done; trap \'echo video >"$f"; exit 0\' INT; while :; do sleep 0.05; done',
    "nvidia-smi": "exit 1", "ydotool": "",
}
for name, body in STUBS.items():
    p = os.path.join(BIN, name)
    with open(p, "w") as f:
        f.write(f'#!/bin/bash\nprintf "%s\\n" "{name} $*" >>"{LOG}"\n{body}\n')
    os.chmod(p, 0o755)

hypr = os.path.join(RUN, "hypr", "fake"); os.makedirs(hypr)
WIN = {"address": "0xabc", "mapped": True, "at": [0, 0], "size": [800, 600], "workspace": {"id": 1, "name": "1"}, "class": "foot", "title": "shell", "focusHistoryID": 0}
MON = {"id": 0, "name": "eDP-1", "width": 1920, "height": 1080, "scale": 1, "focused": True, "activeWorkspace": {"id": 1, "name": "1"}}
HY = {"j/clients": [WIN], "j/activewindow": WIN, "j/monitors": [MON], "j/workspaces": [{"id": 1, "name": "1", "windows": 1}]}


def hyprland():
    s = socket.socket(socket.AF_UNIX); s.bind(hypr + "/.socket.sock"); s.listen(16)
    while True:
        c, _ = s.accept()
        req = c.recv(65536).decode()
        if req.startswith("dispatch"):
            with open(LOG, "a") as f: f.write("hyprland " + req + "\n")
        c.sendall(json.dumps(HY[req]).encode() if req in HY else b"ok"); c.close()


threading.Thread(target=hyprland, daemon=True).start()

json.dump({
    "admin_id": ADMIN, "language": "en", "autostart": True, "telegram_api": f"http://127.0.0.1:{TG}",
    "tunnel": {"provider": "manual", "public_url": "https://127.0.0.1:1", "listen_addr": f"127.0.0.1:{WEB}"},
    "alerts": {"online": False, "power": False, "battery": False, "temperature": False, "disk": False, "unauthorized": True, "forward_notifications": False},
    "claude": {"enabled": False}, "files": {"upload_dir": HOME + "/up", "camera_device": "/dev/video0"},
}, open(OUT + "/cfg.json", "w"))
os.makedirs(OUT + "/omr/config", mode=0o700, exist_ok=True)
shutil.rmtree(OUT + "/omr/state", ignore_errors=True)
shutil.move(OUT + "/cfg.json", OUT + "/omr/config/config.json")
json.dump({"bot_token": TOKEN, "path_secret": SECRET}, open(OUT + "/omr/config/secrets.json", "w"))
for f in ("config", "secrets"): os.chmod(f"{OUT}/omr/config/{f}.json", 0o600)

env = {"PATH": BIN + ":/usr/bin:/bin", "HOME": HOME, "XDG_RUNTIME_DIR": RUN, "HYPRLAND_INSTANCE_SIGNATURE": "fake", "LANG": "C.UTF-8",
       "OMAREMOTE_HOME": OUT + "/omr", "OMAREMOTE_RELEASES": "http://127.0.0.1:1", "DBUS_SYSTEM_BUS_ADDRESS": "unix:path=/nonexistent", "DBUS_SESSION_BUS_ADDRESS": "unix:path=/nonexistent", "USER": os.environ.get("USER", "")}
procs = [subprocess.Popen([OUT + "/faketg", "-addr", f"127.0.0.1:{TG}", "-token", TOKEN], stderr=open(OUT + "/faketg.log", "w")),
         subprocess.Popen([OUT + "/omaremote", "daemon"], env=env, stderr=open(OUT + "/daemon.log", "w"), stdin=subprocess.DEVNULL)]
base = f"http://127.0.0.1:{WEB}/{SECRET}"

# --- helpers -------------------------------------------------------------------
tok, results = "", []


def api(method, path, body=None, raw=None, ctype="application/json", anon=False):
    data = raw if raw is not None else (json.dumps(body).encode() if body is not None else (b"{}" if method != "GET" else None))
    r = urllib.request.Request(base + "/api/" + path, data=data, method=method, headers={"Content-Type": ctype})
    if not anon: r.add_header("Authorization", "Bearer " + tok)
    try:
        with urllib.request.urlopen(r, timeout=40) as res: code, out = res.status, res.read()
    except urllib.error.HTTPError as e: code, out = e.code, e.read()
    try: return code, json.loads(out)
    except ValueError: return code, out


def ran(want, since, wait=4):
    end = time.time() + wait
    while time.time() < end:
        got = since_mark(since)
        if want in got: return True
        time.sleep(0.05)
    return False


def since_mark(n): return open(LOG, "rb").read()[n:].decode()


def mark(): return os.path.getsize(LOG)


def check(name, ok, info=""):
    results.append(bool(ok)); print(("  ✓ " if ok else "  ✗ ") + name + ("" if ok else f"   {str(info)[:300]}"), flush=True)


def act(name, method, path, body=None, runs=None, code=200):
    m = mark(); c, r = api(method, path, body)
    good = (c == code if isinstance(code, int) else c in code) and (runs is None or ran(runs, m))
    check(name, good, f"{c} {r} ran={since_mark(m)!r}"); return r


def tg_calls(since=0):
    return json.load(urllib.request.urlopen(f"http://127.0.0.1:{TG}/_test/calls?since={since}")) or []


def tg_send(kind, **kw):
    urllib.request.urlopen(urllib.request.Request(f"http://127.0.0.1:{TG}/_test/{kind}", data=json.dumps({"user": ADMIN, **kw}).encode()))


def seq():
    c = tg_calls(); return max([x.get("seq", x.get("Seq", 0)) for x in c], default=0)


def g(c, k): return c.get(k.lower(), c.get(k.capitalize()))


def bot(name, want, runs=None, wait=8, bad=("⚠️", "Unknown command"), **send):
    s, m = seq(), mark(); tg_send("callback" if "data" in send else "text", **send)
    end, got = time.time() + wait, []
    while time.time() < end:
        got = [(g(c, "method"), json.dumps(g(c, "params"), ensure_ascii=False)) for c in tg_calls(s) if g(c, "method") not in ("getUpdates", "sendChatAction")]
        text = " ".join(a + b for a, b in got)
        if want in text: break
        time.sleep(0.05)
    else: text = " ".join(a + b for a, b in got)
    ok = want in text and not any(b in text for b in bad) and (runs is None or ran(runs, m))
    check("chat " + name, ok, f"{got} ran={since_mark(m)!r}"); return text


def main():
    global tok
    for _ in range(100):
        try: urllib.request.urlopen(base + "/healthz"); break
        except OSError: time.sleep(0.1)
    print("Sign-in and lock")
    fields = {"auth_date": str(int(time.time())), "user": json.dumps({"id": ADMIN})}
    key = hmac.new(b"WebAppData", TOKEN.encode(), hashlib.sha256).digest()
    fields["hash"] = hmac.new(key, "\n".join(f"{k}={v}" for k, v in sorted(fields.items())).encode(), hashlib.sha256).hexdigest()
    c, r = api("POST", "auth", {"init_data": urllib.parse.urlencode(fields)}, anon=True)
    tok = r.get("token", ""); check("sign in", c == 200 and tok, r)
    check("without a token everything is refused", api("GET", "system", anon=True)[0] == 401)
    check("locked until a PIN exists", api("GET", "system")[0] == 403)
    act("set the PIN", "POST", "pin", {"pin": PIN})
    act("wrong PIN refused", "POST", "elevate", {"pin": "0000"}, code=403)
    act("right PIN", "POST", "elevate", {"pin": PIN})
    act("who am I", "GET", "me")

    print("System")
    for p in ("status", "system", "processes?sort=cpu&limit=5", "processes?sort=mem&limit=5", "monitors", "terminals", "claude", "media", "windows", "omarchy", "macros", "audit?limit=5", "settings", "sessions", "input"):
        act("GET " + p, "GET", p)
    s = api("GET", "system")[1]
    check("system values make sense", 0 <= s["cpu"]["percent"] <= 100 and s["memory"]["total"] > 0 and s["uptime"] > 0, s)
    victim = subprocess.Popen(["sleep", "300"])
    act("end a process", "POST", f"processes/{victim.pid}/kill", {"force": False}); check("...and it ended", victim.wait(5) == -signal.SIGTERM)
    act("killing PID 1 refused", "POST", "processes/1/kill", {"force": True}, code=400)

    print("Power (stand-ins only)")
    for a, cmd in (("lock", "omarchy-system-lock"), ("suspend", "systemctl suspend"), ("hibernate", "systemctl hibernate"), ("reboot", "systemctl reboot"), ("shutdown", "systemctl poweroff"), ("logout", "uwsm stop")):
        act(a, "POST", "power", {"action": a}, runs=cmd)
    act("schedule a shutdown", "POST", "power", {"action": "shutdown", "delay_seconds": 600})
    check("...shown as pending", api("GET", "system")[1].get("pending_power", {}).get("action") == "shutdown")
    m = mark(); act("cancel it", "DELETE", "power"); check("...nothing ran", not ran("poweroff", m, 0.3))
    act("a scheduled action runs", "POST", "power", {"action": "suspend", "delay_seconds": 1}, runs="systemctl suspend")
    for bad in ({"action": "suspend", "delay_seconds": -5}, {"action": "explode"}):
        m = mark(); act(f"refused: {bad}", "POST", "power", bad, code=400); check("...nothing ran", not ran("systemctl", m, 0.8))

    print("Files")
    up = HOME + "/up"
    b = b'--B\r\nContent-Disposition: form-data; name="file"; filename="\xd0\xb0.txt"\r\n\r\nhello\r\n--B--\r\n'
    for want in ("а.txt", "а (1).txt"):
        c, r = api("POST", "files/upload?dir=" + up, raw=b, ctype="multipart/form-data; boundary=B")
        check(f"upload → {want}", c == 200 and r["saved"] == [f"{up}/{want}"], r)
    act("new folder", "POST", "files/mkdir", {"path": up + "/d"})
    act("rename", "POST", "files/rename", {"from": up + "/а.txt", "to": up + "/d/b.txt"})
    r = act("list", "GET", "files?path=" + up); check("...right entries", sorted(e["name"] for e in r["entries"]) == ["d", "а (1).txt"], r)
    check("view a text", api("GET", "files/view?path=" + up + "/d/b.txt")[1] == b"hello")
    open(up + "/bin", "wb").write(b"\0\1\2"); act("view refuses a program", "GET", "files/view?path=" + up + "/bin", code=400); os.remove(up + "/bin")
    open(up + "/.hid", "w").close(); names = lambda q="": [e["name"] for e in api("GET", "files?path=" + up + q)[1]["entries"]]
    check("hidden files follow the setting", ".hid" not in names() and ".hid" in names("&hidden=1")); os.remove(up + "/.hid")
    act("rename never overwrites", "POST", "files/rename", {"from": up + "/а (1).txt", "to": up + "/d/b.txt"}, code=400)
    for p, ok in ((up + "/d/b.txt", lambda d: d == b"hello"), (up, lambda d: len(zipfile.ZipFile(io.BytesIO(d)).namelist()) >= 2)):
        r = act("download link", "POST", "files/link", {"path": p})
        d = urllib.request.urlopen(f"http://127.0.0.1:{WEB}{r['url']}").read(); check("...right content", ok(d), d[:60])
    q = seq(); act("send to Telegram", "POST", "files/telegram", {"path": up + "/d/b.txt"}); check("...document arrived", any(g(c, "method") == "sendDocument" for c in tg_calls(q)))
    act("delete to trash", "POST", "files/delete", {"path": up + "/d/b.txt"}); check("...gone, and in the trash", not os.path.exists(up + "/d/b.txt") and os.path.exists(HOME + "/.local/share/Trash/files/b.txt"))
    act("deleting home refused", "POST", "files/delete", {"path": HOME}, code=400)

    print("Desktop")
    act("set clipboard", "POST", "clipboard", {"text": "salom ў"}, runs="wl-copy"); check("read clipboard", api("GET", "clipboard")[1].get("text") == "salom ў")
    act("notification", "POST", "notify", {"title": "", "body": "Привет " * 400}, runs="notify-send")
    act("open a link", "POST", "open", {"url": "https://example.com/a"}, runs="xdg-open https://example.com/a")
    act("open refuses file://", "POST", "open", {"url": "file:///etc/passwd"}, code=400)
    act("volume", "POST", "media", {"action": "volume", "value": 30}, runs="30%"); act("mute", "POST", "media", {"action": "mute"}, runs="set-mute")
    act("brightness", "POST", "media", {"action": "brightness", "value": 40}, runs="set 40%")
    act("focus window", "POST", "windows", {"action": "focus", "address": "0xabc"}, runs="focuswindow address:0xabc")
    act("close window", "POST", "windows", {"action": "close", "address": "0xabc"}, runs="closewindow address:0xabc")
    act("kill window", "POST", "windows", {"action": "kill", "address": "0xabc"}, runs="killwindow address:0xabc")
    act("workspace", "POST", "windows", {"action": "workspace", "workspace": 3}, runs="workspace 3")
    act("launch", "POST", "launch", {"command": "firefox"}, runs="exec uwsm-app -- firefox")
    act("theme", "POST", "omarchy", {"action": "theme", "name": "Gruvbox"}, runs="omarchy theme set Gruvbox")
    act("unknown theme refused", "POST", "omarchy", {"action": "theme", "name": "nope"}, code=400)
    act("background", "POST", "omarchy", {"action": "background"}, runs="omarchy theme bg next")
    for n, cmd in (("nightlight", "omarchy toggle nightlight\n"), ("stay_awake", "toggle idle stay-awake"), ("silence", "setDnd on")):
        act("toggle " + n, "POST", "omarchy", {"action": "toggle", "name": n, "on": True}, runs=cmd)
    act("power profile", "POST", "omarchy", {"action": "profile", "name": "power-saver"}, runs="powerprofilesctl set power-saver")
    act("type text", "POST", "input", {"type": "text", "text": "hi"}, runs="wtype"); act("press keys", "POST", "input", {"type": "key", "combo": "ctrl+c"}, runs="-M ctrl -k c -m ctrl")
    act("move pointer", "POST", "input", {"type": "move", "x": 0.5, "y": 0.5}, runs="movecursor 960 540")

    print("Screen and camera")
    for q_ in ("format=jpeg", "format=png", "window=1&format=jpeg", "output=eDP-1&format=jpeg"):
        act("screenshot " + q_, "GET", "screenshot?" + q_, runs="grim")
    act("camera", "POST", "camera", runs="ffmpeg")
    q = seq(); act("screenshot to Telegram", "POST", "screenshot/telegram"); check("...arrived", any(g(c, "method") in ("sendPhoto", "sendDocument") for c in tg_calls(q)))
    q = seq(); act("record 1 s", "POST", "record", {"seconds": 1}, runs="gpu-screen-recorder", code=202)
    end = time.time() + 10
    while time.time() < end and not any(g(c, "method") == "sendVideo" for c in tg_calls(q)): time.sleep(0.1)
    check("...video arrived", any(g(c, "method") == "sendVideo" for c in tg_calls(q)))

    print("Commands, macros, settings")
    r = act("run a command", "POST", "exec", {"command": "echo $((40+2)); exit 3"}); check("...output and code", r["output"].strip() == "42" and r["exit_code"] == 3, r)
    act("save macros", "PUT", "macros", [{"id": "hi", "name": "Hi", "command": "echo hello"}]); check("run a macro", api("POST", "macros/hi/run")[1]["output"] == "hello\n")
    act("duplicate macro ids refused", "PUT", "macros", [{"id": "x", "name": "a", "command": "a"}, {"id": "x", "name": "b", "command": "b"}], code=400)
    r = act("new terminal", "POST", "terminals", {"cols": 80, "rows": 24}); act("close it", "DELETE", "terminals/" + r["id"])
    st = api("GET", "settings")[1]; st["chat_controls"] = st["chat_shell"] = True; act("save settings", "PUT", "settings", st)

    print("Tasks, plans, history, health")
    def until(f, wait=6):
        end = time.time() + wait
        while time.time() < end:
            if f(): return True
            time.sleep(0.1)
        return False
    def told(text, m):
        with urllib.request.urlopen(f"http://127.0.0.1:{TG}/_test/calls?since={m}") as r: return any(c["method"] == "sendMessage" and text in str(c["params"].get("text")) for c in json.load(r) or [])
    t = act("start a task", "POST", "tasks", {"kind": "shell", "command": "echo one; sleep 1; echo two", "notify": True})
    time.sleep(0.4); check("its output so far", "one" in api("GET", "tasks/" + t["id"])[1]["output"])
    check("it ends", until(lambda: api("GET", "tasks/" + t["id"])[1]["state"] == "done"))
    check("the chat is told, with the output", until(lambda: told("two", 0), 50))
    t = act("another", "POST", "tasks", {"kind": "shell", "command": "sleep 50"})
    act("stop it", "POST", f"tasks/{t['id']}/stop"); act("stop it twice", "POST", f"tasks/{t['id']}/stop", code=404)
    act("unknown kind", "POST", "tasks", {"kind": "x", "command": "y"}, code=400)
    pl = act("save a plan", "PUT", "plans", {"kind": "shell", "command": "echo planned", "time": "03:00", "days": [1, 5], "enabled": True, "name": "night"})
    act("a plan without a time", "PUT", "plans", {"kind": "shell", "command": "true", "time": ""}, code=400)
    act("run it now", "POST", f"plans/{pl['id']}/run")
    check("it ran", until(lambda: any(r.get("plan") == pl["id"] and r["state"] == "done" for r in api("GET", "tasks")[1]["runs"])))
    act("switch it off", "PUT", "plans", {**pl, "enabled": False}); act("delete it", "DELETE", "plans/" + pl["id"]); act("delete it twice", "DELETE", "plans/" + pl["id"], code=404)
    pr = subprocess.Popen(["sleep", "30"]); act("watch a process", "POST", f"processes/{pr.pid}/watch"); pr.kill(); pr.wait()
    check("told when it ended", until(lambda: told("sleep</b> has ended", 0)))
    act("watch nothing", "POST", "processes/999999999/watch", code=400)
    act("clear the list", "DELETE", "tasks"); check("it is empty", api("GET", "tasks")[1]["runs"] == [])
    r = act("history", "GET", "history?hours=24"); check("...is a list", isinstance(r, list), r)
    r = act("health", "GET", "health"); check("...names the bot as working", any(c["id"] == "bot" and c["level"] == "ok" for c in r), r)
    check("...without the secret address", SECRET not in json.dumps(r))
    act("versions", "GET", "update"); act("no self-update here", "POST", "update", {}, code=400)
    act("Claude folders", "GET", "claude/dirs"); act("a folder that is not there", "POST", "claude/dir", {"dir": "/nope"}, code=400); act("move Claude", "POST", "claude/dir", {"dir": HOME})
    act("ready messages", "GET", "claude/prompts"); act("save them", "PUT", "claude/prompts", ["Go on"]); check("...saved", api("GET", "claude/prompts")[1] == ["Go on"])
    act("an empty one", "PUT", "claude/prompts", [" "], code=400)
    os.makedirs(HOME + "/deep/er", exist_ok=True); open(HOME + "/deep/er/Find Me.txt", "w").close()
    r = act("search files", "GET", "files/search?path=~&q=me%20find"); check("...finds it", [e["name"] for e in r["entries"]] == ["Find Me.txt"] and r["complete"], r)
    act("restart Claude", "POST", "claude/restart", {"fresh": True}); act("Claude's last answer", "GET", "claude/answer")

    print("Chat")
    time.sleep(0.5)
    bot("/status is locked first", "PIN", text="/status"); bot("PIN unlocks", "CPU", text=PIN)
    for cmd, want, runs in (("/menu", "menu:power", None), ("/help", "sendMessage", None), ("/ss", "sendPhoto", "grim"), ("/ss window", "sendPhoto", "-g 0,0 800x600"), ("/sh echo $((40+2))", "42", None),
                            ("/power", "pw:reboot", None), ("/lock", "sendMessage", "omarchy-system-lock"), ("/cam", "sendPhoto", "ffmpeg"), ("/rec 1", "sendVideo", "gpu-screen-recorder"),
                            ("/clip", "salom", None), ("/clip new text", "sendMessage", "wl-copy"), ("/ps", "PID", None), ("/ls " + up, "📁", None), (f"/get {up}/а (1).txt", "sendDocument", None),
                            ("/windows", "foot", None), ("/ws 2", "sendMessage", "workspace 2"), ("/media", "45%", None), ("/vol 20", "45%", "20%"), ("/bright 20", "50%", "set 20%"),
                            ("/omarchy", "Tokyo Night", None), ("/awake", "sendMessage", "stay-awake"), ("/macros", "mac:hi", None), ("/notify hello", "sendMessage", "notify-send"),
                            ("/open https://example.com", "sendMessage", "xdg-open"), ("/run foot", "sendMessage", "exec uwsm-app -- foot"), ("/log", "sendMessage", None), ("/settings", "al:online", None),
                            ("/shutdown 10m", "pwx", None), ("/cancel", "sendMessage", None), ("/lang en", "sendMessage", None), ("/app", "sendMessage", None)):
        bot(cmd, want, runs, text=cmd)
    m = mark(); bot("/shutdown -5m refused", "⚠️", bad=(), text="/shutdown -5m"); check("...nothing ran", not ran("systemctl", m, 0.5))
    for data, want, runs in (("st", "CPU", None), ("ss:m:eDP-1", "sendPhoto", "-o eDP-1"), ("menu:media", "45%", None), ("md:v+", "answerCallbackQuery", "55%"), ("md:mute", "answerCallbackQuery", "set-mute"), ("md:b-", "answerCallbackQuery", "set 40%"),
                             ("win:f:0xabc", "answerCallbackQuery", "focuswindow"), ("win:c:0xabc", "answerCallbackQuery", "closewindow"), ("ws:1", "answerCallbackQuery", "workspace 1"), ("om:night", "Tokyo", "toggle nightlight"), ("om:tn:Gruvbox", "Tokyo", "theme set Gruvbox"),
                             ("mac:hi", "hello", None), ("ps:mem", "PID", None), ("al:disk", "al:disk", None), ("al:disk", "al:disk", None), ("rec:1", "sendVideo", None), ("cam", "sendPhoto", "ffmpeg"), ("clip", "new text", None), ("sh:on", "sendMessage", None), ("sh:off", "sendMessage", None)):
        bot("button " + data, want, runs, data=data)
    t = bot("button shutdown asks first", "cf:", bad=(), data="pw:shutdown"); yes = next(x for x in re.findall(r"cf:\w+", t) if x != "cf:no")
    bot("...confirmed", "sendMessage", "systemctl poweroff", data=yes)
    bot("...a second press does nothing", "answerCallbackQuery", data=yes)

    print("Sessions and panic")
    r = api("GET", "sessions")[1]; check("this session is listed", any(x["current"] for x in r), r)
    act("face id key", "POST", "biometric/register"); act("remove it", "DELETE", "biometric")
    m = mark(); act("panic", "POST", "panic", runs="omarchy-system-lock"); time.sleep(1)
    try: socket.create_connection(("127.0.0.1", WEB), 1).close(); up_ = True
    except OSError: up_ = False
    check("...the web server is off", not up_)
    cli = lambda *a: json.loads(subprocess.run([OUT + "/omaremote", *a, "--json"], env=env, capture_output=True, text=True).stdout)
    st = cli("status")["data"]; check("...remote and autostart are off", not st["enabled"] and not st["autostart"], st)
    print("Command line")
    for a in (["enable"], ["status"], ["test"], ["audit", "-n", "3"], ["config"], ["doctor"], ["reload"], ["set", "language", "en"], ["restart-tunnel"], ["biometric", "reset"], ["revoke"], ["cancel"], ["set-admin", str(ADMIN)], ["disable"], ["toggle"], ["pin", "clear"], ["panic"]):
        r = cli(*a); check(" ".join(a), r["ok"], r)
    check("no crash in the daemon log", not any(w in open(OUT + "/daemon.log").read() for w in ("panic\" panic", "handler panic", "goroutine ")))
    t0 = time.time(); procs[1].terminate(); check("the daemon stops cleanly", procs[1].wait(10) == 0 and time.time() - t0 < 5)


try: main()
finally:
    for p in procs:
        if p.poll() is None: p.kill()
print(f"\n{sum(results)}/{len(results)} checks passed   ({OUT})")
sys.exit(0 if results and all(results) else 1)
