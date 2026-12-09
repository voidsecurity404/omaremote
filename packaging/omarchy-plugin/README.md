# Omaremote: bar widget for Omarchy

The Omarchy bar widget of [Omaremote](https://github.com/voidsecurity404/omaremote), which lets you control your computer from Telegram through a locked Mini App (screen, terminal, files, power and more, opened only with your PIN or Face ID).

![Omaremote in Telegram: lock screen, home and terminal](preview.png)

The widget is the control desk on the computer:

- set the Telegram bot token and the admin's Telegram ID (the bot answers only that person);
- turn remote control on or off (right click on the icon does it too);
- pick the bot and Mini App language: Русский or English;
- see who is connected and end every session, set or clear the PIN, panic button;
- warnings: no PIN yet, `cloudflared` missing, the tunnel is down.

The icon is dimmed while remote control is off, and turns the urgent color while someone is connected.

> This repository is generated from [voidsecurity404/omaremote](https://github.com/voidsecurity404/omaremote) (`make plugin-repo`). Report issues and send changes there.

## Requirements

The widget only controls the **Omaremote service** (`omaremote`, a Go program running as a systemd user service). The service does the actual work and must be installed as well; without it the panel says so and links to the guide.

- Omarchy (Hyprland, omarchy-shell)
- the Omaremote service: [installation](https://github.com/voidsecurity404/omaremote#install)
- `cloudflared` for the Mini App's public HTTPS link: `sudo pacman -S cloudflared`
- a Telegram bot from @BotFather

## Install

1. Add the widget:

   ```bash
   omarchy plugin add https://github.com/voidsecurity404/omaremote-omarchy-plugin --enable
   ```

2. Install the service from a [release](https://github.com/voidsecurity404/omaremote/releases), following [the guide](https://github.com/voidsecurity404/omaremote#from-a-release-recommended). Its `install.sh` sees the widget you added and leaves it alone.
3. Click the Omaremote icon, enter the bot token and your Telegram ID (ask @userinfobot), pick the language and press **Save**. Then open your bot in Telegram and press **Start**.

Update the widget with `omarchy plugin update sar1k.omaremote`.

If the service was installed first, its own copy of the widget is already in place and `omarchy plugin add` refuses the same ID. That copy works the same and is updated with the service; to switch to this repository, run `omarchy plugin remove sar1k.omaremote` first.

## Remove

```bash
omarchy plugin remove sar1k.omaremote
```

That removes only the widget. To remove the service as well, run `scripts/uninstall.sh` from the release folder; your settings stay in `~/.config/omaremote` until you delete that folder.

## What it runs

The widget runs nothing but the `omaremote` command (`~/.local/bin/omaremote` or `/usr/bin/omaremote`): `omaremote watch` for the live status, and the subcommands for the buttons you press. It reaches no network itself; "Open the installation guide" opens this project's GitHub page in your browser. The bot token is passed to `omaremote set-token` on stdin, never on a command line. "Start the service" runs `systemctl --user enable --now omaremote.service`.

## License

MIT
