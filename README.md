# Omaremote

Control your [Omarchy](https://omarchy.org) computer from Telegram: a locked **Mini App** inside your bot does the work, and an **Omarchy bar widget** sets it up and shows who is connected.

![Omaremote in Telegram: lock screen, home, a scheduled Claude task and 24-hour history](packaging/omarchy-plugin/preview.png)

Everything happens in the Mini App. The chat only holds one **Open control panel** button (plus the **Control** menu button) and alerts. Every time the panel opens it is locked until you enter your PIN or use Face ID / fingerprint.

The bot answers **only the Telegram user ID you enter**. Anyone else gets no reply, and you are told about the attempt.

The program speaks **Russian and English**; you pick the language.

## Features

| | Mini App | Chat (fallback) |
|---|---|---|
| Screenshot (whole screen, window or monitor), original PNG | ✅ | ✅ |
| Live screen (choose FPS and quality) | ✅ | — |
| Terminal: full PTY, several tabs, reconnects, special keys | ✅ | shell mode |
| Claude: a Claude Code session that starts with the computer, keeps running and goes on with its conversation after a restart; answer its questions with big buttons, stop it, look through the files it edited and take a change back, its commands in one tap, switch between project folders, ready messages, attach photos and files, copy its answers | ✅ | — |
| Tasks: run commands in the background or on a schedule, hand Claude work for the night, be told when a process ends | ✅ | — |
| History of CPU, memory, temperature, network and battery over the last 24 hours | ✅ | — |
| Health check of everything remote access depends on (also `omaremote doctor`) | ✅ | — |
| Update to a new release from the phone; one that does not come up is rolled back | ✅ | — |
| Files: search, browse, view pictures and text, download (folders as zip), upload, rename, move to trash | ✅ | ✅ |
| Shut down / reboot / sleep / lock / log out, with a timer | ✅ | ✅ |
| Processes by CPU or memory, end a process | ✅ | ✅ |
| System: CPU, memory, disk, temperature, battery, network | ✅ | ✅ |
| Screen recording (the video comes to the chat), webcam photo | ✅ | ✅ |
| Clipboard read and write, message on screen, open a link | ✅ | ✅ |
| Volume, brightness, media players (MPRIS) | ✅ | ✅ |
| Windows and workspaces (Hyprland), launch apps | ✅ | ✅ |
| Omarchy: theme, background, night light, stay awake, do not disturb, power profile | ✅ | ✅ |
| Remote keyboard and mouse | ✅ | — |
| Macros: saved one-tap commands | ✅ | ✅ |
| Activity log | ✅ | ✅ |
| Panic button | ✅ | ✅ |

The chat column is a fallback, off by default. If the Mini App link stops working, turn it on in Settings → **Chat buttons (fallback)** or with `omaremote set chat_controls true`. It needs a PIN, like the Mini App: it cannot be turned on without one, and the chat asks for the PIN before any action (see Security).

**Alerts in Telegram:** the computer came online or woke up, it is about to sleep or shut down, low battery, high temperature, disk almost full, a stranger wrote to the bot, a wrong PIN, Claude finished or needs an answer while its tab is closed (the message includes the answer; Settings → Claude turns it off). Optionally, desktop notifications are forwarded to the chat.

## Install

You need Omarchy (Hyprland) and, for the Mini App's public HTTPS link, `cloudflared`:

```bash
sudo pacman -S cloudflared
```

### From a release (recommended)

Paste this into a terminal (bash, zsh or fish). It stops at the first failure: the installer runs only after the archive for your machine has downloaded and matched its SHA-256 sum in the release's `SHA256SUMS`.

```bash
bash -euo pipefail -c '
ver=v1.6.0
file=omaremote-$ver-linux-$(uname -m).tar.gz
base=https://github.com/voidsecurity404/omaremote/releases/download/$ver
tmp=$(mktemp -d)
trap "rm -rf $tmp" EXIT
cd "$tmp"
curl -fsSLO "$base/$file"
curl -fsSLO "$base/SHA256SUMS"
grep -- " $file\$" SHA256SUMS | sha256sum --check --strict -
tar xzf "$file"
cd "${file%.tar.gz}"
scripts/install.sh bin/omaremote
'
```

This installs `~/.local/bin/omaremote`, starts the `omaremote` systemd user service, puts the widget on the bar and keeps the uninstaller in `~/.local/share/omaremote/`. Archives are built for x86_64 and aarch64.

### With the widget from the Omarchy plugin marketplace

The widget is also listed in the [Omarchy plugin marketplace](https://plugins.omarchy.org) (repository [omaremote-omarchy-plugin](https://github.com/voidsecurity404/omaremote-omarchy-plugin)):

```bash
omarchy plugin add https://github.com/voidsecurity404/omaremote-omarchy-plugin --enable
```

Then click its icon and press **Install Omaremote**. A terminal runs the widget's [`install-service.sh`](plugin/sar1k.omaremote/install-service.sh): it downloads the release pinned in it, checks the archive against the SHA-256 sum pinned beside the version, installs the service as above without the widget's copy, and adds `cloudflared` with `omarchy pkg add cloudflared` when it is missing. When `omarchy plugin update sar1k.omaremote` brings a newer pin, the panel offers **Update the service**.

Installing from a release as above works with the marketplace widget too: `install.sh` sees it and leaves it alone. (If the service is already installed, it put its own copy of the widget in place and `omarchy plugin add` refuses the same ID; that copy is updated with the service. To switch, run `omarchy plugin remove sar1k.omaremote` first.)

### From source

```bash
git clone https://github.com/voidsecurity404/omaremote
cd omaremote
make install    # needs Go; Node is only needed to change the Mini App
```

## Set up

1. In Telegram, open **@BotFather**, send `/newbot` and copy the token.
2. **@userinfobot** shows your numeric Telegram ID.
3. Click the **Omaremote** icon in the bar, enter the token and the ID, then **Save**. Pick the language there: **Русский** or **English**.
4. Open your bot and press **Start**, then **Open control panel**.
5. On first open the panel asks you to create a PIN, then offers Face ID / fingerprint. After that it opens with Face ID straight away.

Until a PIN exists, nothing on the computer can be controlled: the Mini App shows only the create-PIN screen, and the chat only offers the panel. You can also set the PIN first, in the bar panel.

Bar icon: left click opens the panel, **right click turns remote control on or off**. The icon is dimmed while off, and turns the urgent color while someone is connected (terminal, live screen).

## Security

- **Admin only.** Every update is checked for `from.id == admin` and a private chat. Groups and other people are ignored.
- **Mini App login.** The `initData` Telegram signs is verified on the server with HMAC-SHA256 (keyed by the bot token), together with its age and the admin ID. The panel is served only under a random secret path (`/<32 characters>/`), and its CSP allows it to open only inside Telegram.
- **Lock.** A PIN (PBKDF2-SHA256, 600,000 iterations) and/or **Face ID / fingerprint** (Telegram BiometricManager).
  - Every time the Mini App opens it shows the lock screen. The server gives a locked session nothing: not the screen, files or terminal, not even system status.
  - Without a PIN yet, the panel asks you to create one first, then offers Face ID.
  - Risky actions (terminal, files, commands) ask again a few minutes after unlocking.
  - The last remaining lock (PIN or Face ID) cannot be removed from the panel.
  - 5 wrong attempts lock it for 15 minutes and alert you.
- **Chat buttons (fallback, off by default)** keep the same rule. They need a PIN (Face ID cannot be given in a chat): they cannot be turned on without one, and while there is none the chat only offers the panel. With a PIN, the chat is locked: every command and button, even the status, first asks for the PIN (the message is deleted at once), which unlocks the chat for a few minutes (Settings → **Stay unlocked for**, 10 by default). Changing the PIN or Face ID, or ending all sessions, locks it again.
- **Secrets.** The bot token and the PIN hash live in `~/.config/omaremote/secrets.json` (mode 0600). The token never goes on a command line: the bar panel passes it on stdin.
- **Privacy.** Optionally, a notification shows on the computer when the panel opens or a screenshot or photo is taken.
- **Panic.** From the bar panel or the Mini App: every session ends, the bot stops, the screen locks and autostart is turned off.

## Languages

Bot messages, alerts and the whole Mini App (lock screen and error messages too) are in the language you pick: **Russian** or **English**. It does not follow the Telegram app's language.

- Bar panel → **Bot and Mini App language**.
- Mini App → More → Settings → Language.
- `omaremote set language ru` or `omaremote set language en`.

Until you pick one, a Russian system starts in Russian and any other in English. The bar panel itself follows Omarchy's language.

## Notes

- **Encrypted disk (LUKS):** after a remote reboot the computer waits for the disk password and stays offline until someone types it. The bot warns you before.
- **Remote clicks** need `ydotool`: `sudo pacman -S ydotool && systemctl --user enable --now ydotool`. Typing (`wtype`) and moving the pointer work without it.
- **Screen recording** uses `gpu-screen-recorder`, the **webcam** `ffmpeg` (both usually present on Omarchy). Brightness uses `brightnessctl`.
- A Cloudflare quick tunnel gets a new link on every start; the bot updates its menu button by itself. The link is handed to the bot only once Cloudflare's DNS publishes it (usually 15–25 s), so the phone can open it at once.

## CLI

```
omaremote status            current state
omaremote enable|disable    turn remote control on or off
omaremote set-token         read the bot token from stdin
omaremote set-admin <id>    your Telegram user ID
omaremote pin set|clear     PIN
omaremote test              send a test message
omaremote revoke            end every Mini App session and terminal
omaremote cancel            cancel a scheduled shutdown
omaremote panic             emergency stop
omaremote audit -n 50       activity log
omaremote set language ru|en
omaremote set tunnel_provider cloudflared|manual|none
```

Settings: `~/.config/omaremote/config.json`. Activity log: `~/.local/state/omaremote/audit.jsonl`. Service logs: `journalctl --user -u omaremote`.

## Uninstall

```bash
~/.local/share/omaremote/uninstall.sh                  # service, binary and bar widget
rm -rf ~/.config/omaremote ~/.local/state/omaremote    # also forget the token, PIN and log
```

(`scripts/uninstall.sh` in the source tree does the same.)

## Development

```bash
make test        # go vet, go test -race (unit + integration against a fake Telegram), widget tests
make e2e         # click-through tests: the Mini App in headless Chromium (fake Telegram, no internet),
                 # the bar widget in a real Quickshell with its own daemon (your settings are untouched)
make tunnel      # the Mini App checked from the internet through a real cloudflared tunnel
make build       # Mini App (Vite + Preact + xterm.js) and the binary
make release     # release archives for x86_64 and aarch64 in ./dist
make plugin-repo # the bar widget as a standalone Omarchy plugin repository
```

Layout: `cmd/omaremote` (CLI and daemon), `internal/*` (bot, web, terminal, tunnel, auth…), `webapp/` (Telegram Mini App), `plugin/sar1k.omaremote/` (Quickshell bar widget), `packaging/` (systemd, PKGBUILD, the plugin repository's README and preview).

## License

MIT
