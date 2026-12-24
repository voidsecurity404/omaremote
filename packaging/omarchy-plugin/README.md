# Omaremote: bar widget for Omarchy

The Omarchy bar widget of [Omaremote](https://github.com/voidsecurity404/omaremote), which lets you control your computer from Telegram through a locked Mini App (screen, terminal, files, power and more, opened only with your PIN or Face ID).

![Omaremote in Telegram: lock screen, home, a scheduled Claude task and 24-hour history](preview.png)

In the Mini App:

- screenshots, live view, terminals, files (with search), windows, media and power;
- a **Claude** tab: Claude Code in your project folders, with a message when it finishes;
- **Tasks**: commands and Claude jobs in the background or on a schedule;
- **History** of CPU, memory, temperature and network over 24 hours, and a **Health** check of everything remote access depends on;
- updates of the service from the phone, rolled back if the new version does not come up.

The widget is the control desk on the computer:

- set the Telegram bot token and the admin's Telegram ID (the bot answers only that person);
- turn remote control on or off (right click on the icon does it too);
- pick the bot and Mini App language: Русский or English;
- see who is connected and end every session, set or clear the PIN, panic button;
- warnings: no PIN yet, `cloudflared` missing, the tunnel is down.

The icon is dimmed while remote control is off, and turns the urgent color while someone is connected.

> This repository is generated from [voidsecurity404/omaremote](https://github.com/voidsecurity404/omaremote) (`make plugin-repo`). Report issues and send changes there.

## Requirements

- Omarchy (Hyprland, omarchy-shell), x86_64 or aarch64
- a Telegram bot from @BotFather

The widget controls the **Omaremote service** (`omaremote`, a Go program running as a systemd user service), which does the actual work. The widget installs it for you (step 2 below).

## Install

1. Add the widget:

   ```bash
   omarchy plugin add https://github.com/voidsecurity404/omaremote-omarchy-plugin --enable
   ```

2. Click the Omaremote icon in the bar and press **Install Omaremote**. A terminal opens and runs [`install-service.sh`](install-service.sh) from this repository, showing each step (see [What it runs](#what-it-runs)). When it says the service is installed, close it.
3. Click the icon again, enter the bot token and your Telegram ID (ask @userinfobot), pick the language and press **Save**. Then open your bot in Telegram and press **Start**. The control panel asks you to create a PIN first (you can also set it here, in the bar panel); until a PIN exists, nothing on the computer can be controlled.

Update the widget with `omarchy plugin update sar1k.omaremote`. When the update pins a newer service release, the panel shows **Update the service**, which runs the same script.

You can also install the service yourself, from a [release](https://github.com/voidsecurity404/omaremote#from-a-release-recommended) or with `bash ~/.config/omarchy/plugins/sar1k.omaremote/install-service.sh`; either way the widget you added is left alone.

If the service was installed first, its own copy of the widget is already in place and `omarchy plugin add` refuses the same ID. That copy works the same and is updated with the service; to switch to this repository, run `omarchy plugin remove sar1k.omaremote` first.

## Remove

```bash
omarchy plugin remove sar1k.omaremote
```

That removes only the widget. To remove the service as well, run `~/.local/share/omaremote/uninstall.sh`; your settings stay in `~/.config/omaremote` until you delete that folder.

## What it runs

In the background the widget runs only the `omaremote` command (`~/.local/bin/omaremote` or `/usr/bin/omaremote`): `omaremote watch` for the live status. Each button runs an `omaremote` subcommand, except these, which run only when you press them:

- **Install Omaremote** (shown while the service is missing) and **Update the service** (shown while the running service is older than the release pinned here): open a terminal running [`install-service.sh`](install-service.sh), which stops at the first failure and:
  1. downloads `omaremote-<version>-linux-<arch>.tar.gz` of the release pinned at its top from `github.com/voidsecurity404/omaremote/releases` over HTTPS (at most 20 MiB and 10 minutes), and checks it against the SHA-256 sum pinned beside the version; on a mismatch it stops before extracting anything;
  2. runs that release's `scripts/install.sh --no-widget`, which copies the program to `~/.local/bin/omaremote`, installs the systemd user unit `~/.config/systemd/user/omaremote.service` and enables and starts it with `systemctl --user` (no root), and keeps its uninstaller in `~/.local/share/omaremote/`;
  3. only when `cloudflared` is missing, runs `omarchy pkg add cloudflared` (Omarchy's package helper; it installs Arch's `cloudflared` package and asks for your password in that terminal), then `omaremote restart-tunnel`.
- **Start the service** (shown while the installed service is stopped): `systemctl --user enable --now omaremote.service`.
- **Install cloudflared** (shown while it is missing): opens a terminal running `omarchy pkg add cloudflared`, then `omaremote restart-tunnel`.
- **Copy** the Mini App link: `wl-copy`.
- **Open the installation guide** (shown while the service is missing): opens this project's GitHub page in your browser.

The widget's QML makes no network requests itself; the only download is the pinned release in `install-service.sh`, run in a visible terminal when you press one of the two buttons above. The bot token reaches `omaremote set-token` on stdin, never on a command line.

## License

MIT
