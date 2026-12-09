# Omaremote

Omarchy kompyuteringizni Telegram orqali boshqarish: botdagi **Mini App (boshqaruv paneli)** va yuqoridagi **bar vidjeti**.

Hammasi Mini App ichida: chatda faqat **«Открыть панель управления» / «Open control panel»** tugmasi (va pastdagi «Управление» / «Control» menyu tugmasi) hamda ogohlantirishlar bo‘ladi. Panel har ochilganda qulflangan — PIN yoki Face ID kiritilmaguncha hech narsa ko‘rinmaydi.

Bot **faqat siz kiritgan Telegram ID’ga** javob beradi. Boshqa har qanday odam javob olmaydi, uning urinishi esa sizga xabar qilinadi.

## Imkoniyatlar

Quyidagi jadvaldagi «Chat» ustuni — zaxira rejim: Mini App havolasi ishlamay qolsa, Настройки → **Кнопки в чате (запасной вариант)** (Settings → **Chat buttons (fallback)**) yoki `omaremote set chat_controls true` bilan chatga eski tugmalar qaytadi (standart holatda o‘chiq).

| | Chat (zaxira) | Mini App |
|---|---|---|
| Skrinshot (butun ekran, oyna, monitor), asl PNG | ✅ | ✅ |
| Jonli ekran (FPS/sifat tanlash) | — | ✅ |
| Terminal (to‘liq PTY, bir nechta tab, qayta ulanish, maxsus tugmalar) | shell rejimi | ✅ |
| Fayllar: ko‘rish, yuklab olish (papka — zip), yuklash, nomlash, savatga | ✅ | ✅ |
| O‘chirish / qayta yoqish / uyqu / qulflash / chiqish, taymer bilan | ✅ | ✅ |
| Jarayonlar (CPU/RAM bo‘yicha), to‘xtatish | ✅ | ✅ |
| Tizim holati: CPU, RAM, disk, harorat, batareya, tarmoq | ✅ | ✅ |
| Ekranni yozib olish (video chatga keladi), veb-kamera surati | ✅ | ✅ |
| Clipboard o‘qish/yozish, ekranga xabar, link ochish | ✅ | ✅ |
| Ovoz, yorqinlik, media pleyer (MPRIS) | ✅ | ✅ |
| Oynalar va workspace’lar (Hyprland), ilova ochish | ✅ | ✅ |
| Omarchy: tema, fon, tungi rejim, uyg‘oq turish, bezovta qilmaslik, quvvat profili | ✅ | ✅ |
| Masofaviy klaviatura va sichqoncha | — | ✅ |
| Makroslar — saqlangan bir bosishli buyruqlar | ✅ | ✅ |
| Faoliyat jurnali | ✅ | ✅ |
| Favqulodda to‘xtatish (panic) | ✅ | ✅ |

**Ogohlantirishlar Telegram’ga:** kompyuter yoqildi/uyg‘ondi, uxlash/o‘chish oldidan, batareya kam, harorat yuqori, disk to‘lyapti, begona odam botga yozdi, PIN xato kiritildi, ixtiyoriy — kompyuter bildirishnomalarini chatga ko‘chirish.

## Xavfsizlik

- **Faqat admin:** har bir xabar `from.id == admin` va shaxsiy chat ekanligi tekshiriladi. Guruhlar va boshqa odamlar e’tiborsiz qoldiriladi.
- **WebApp:** Telegram imzolagan `initData` serverda HMAC-SHA256 bilan tekshiriladi (bot tokeni kaliti bilan), muddati va admin ID’si ham. Panel faqat maxfiy tasodifiy yo‘l (`/<32 belgi>/`) orqali ochiladi, CSP faqat Telegram ichida ochilishga ruxsat beradi.
- **Qulf:** PIN (PBKDF2-SHA256, 600 000 iteratsiya) va/yoki **Face ID / barmoq izi** (Telegram BiometricManager).
  - Mini App har ochilganda qulf ekrani chiqadi; server qulfdan chiqarilmagan seansga hech narsa bermaydi (ekran, fayllar, terminal, hatto tizim holati ham).
  - PIN hali bo‘lmasa, panel avval PIN yaratishni so‘raydi, keyin Face ID’ni taklif qiladi.
  - Terminal, fayllar, buyruqlar kabi xavfli amallar qulfdan chiqqandan bir necha daqiqa o‘tgach qayta tasdiq so‘raydi.
  - Yagona himoyani (oxirgi PIN yoki Face ID’ni) paneldan o‘chirib bo‘lmaydi.
  - 5 ta xato urinish → 15 daqiqa blok va sizga ogohlantirish.
- **Sirlar:** bot tokeni, PIN xeshi `~/.config/omaremote/secrets.json` (0600) faylida. Token hech qachon buyruq qatoriga qo‘yilmaydi (bar paneli uni stdin orqali uzatadi).
- **Maxfiylik:** ixtiyoriy ravishda — panel ochilganda yoki skrinshot/kamera olinganda kompyuter ekranida bildirishnoma chiqadi.
- **Panic:** bar panelida, chatda yoki WebApp’da — barcha seanslar yopiladi, bot o‘chadi, ekran qulflanadi va avtostart o‘chiriladi.

## O‘rnatish

```bash
cd ~/Projects/omaremote
make install          # ~/.local/bin/omaremote + systemd user servis + bar vidjeti
sudo pacman -S cloudflared   # WebApp panel uchun HTTPS havola (chat-bot usiz ham ishlaydi)
```

Keyin:

1. Telegram’da **@BotFather** → `/newbot` → tokenni nusxalang.
2. **@userinfobot** sizning raqamli ID’ingizni ko‘rsatadi.
3. Bardagi **Omaremote** ikonkasini bosing → tokenni va ID’ni kiriting → **Сохранить / Save**. Shu panelda bot va Mini App tilini tanlang: **Русский** yoki **English**.
4. Botingizni oching va **Start** bosing → **«Открыть панель управления» / «Open control panel»**.
5. Birinchi ochilishda panel PIN yaratishni so‘raydi, keyin Face ID / barmoq izini yoqishni taklif qiladi. Keyingi safar Face ID bilan bir zumda ochiladi.

Bar ikonkasi: chap tugma — panel, **o‘ng tugma — yoqish/o‘chirish**. Ikonka o‘chiq holatda xira, kimdir ulanganda (terminal, jonli ekran) urgent rangda bo‘ladi. Panel Omarchy tilida ko‘rinadi (rus bo‘lsa ruscha, boshqa hollarda inglizcha); bot va Mini App tili alohida tanlanadi (pastda «Tillar»).

### Eslatmalar

- **Disk shifrlangan (LUKS):** masofadan qayta yoqilsa, kompyuter disk parolini kutadi va kimdir kiritmaguncha oflayn bo‘ladi. Bot bu haqda ogohlantiradi.
- **Masofaviy klik** uchun `ydotool` kerak: `sudo pacman -S ydotool && systemctl --user enable --now ydotool`. Klaviatura (`wtype`) va sichqonchani siljitish usiz ham ishlaydi.
- **Ekranni yozish** — `gpu-screen-recorder`, **kamera** — `ffmpeg` (Omarchy’da odatda bor).
- Cloudflare quick tunnel har qayta ishga tushganda yangi havola beradi; bot menyu tugmasini avtomatik yangilaydi. Havola Cloudflare DNS’ida e’lon qilingandan keyingina botga beriladi (odatda 15–25 soniya), shunda telefon uni darhol ocha oladi.

## Tillar

Omaremote ikki tilda ishlaydi: **rus** va **ingliz**. Bot xabarlari, ogohlantirishlar, Mini App (qulf ekrani va xato xabarlari ham) tanlangan tilda bo‘ladi. Tilni foydalanuvchining o‘zi tanlaydi, Telegram tiliga qarab avtomatik almashmaydi.

- Bar paneli → **Язык бота и Mini App** (Bot and Mini App language): **Русский** yoki **English**.
- Mini App → Ещё → Настройки → Язык (More → Settings → Language).
- Terminal: `omaremote set language ru` yoki `omaremote set language en`.

Til hali tanlanmagan bo‘lsa, kompyuter tili rus bo‘lsa ruscha, aks holda inglizcha turadi.

## CLI

```
omaremote status            holat
omaremote enable|disable    yoqish / o‘chirish
omaremote set-token         tokenni stdin’dan o‘qiydi
omaremote set-admin <id>    admin ID
omaremote pin set|clear     PIN
omaremote test              sinov xabari
omaremote revoke            barcha WebApp seanslari va terminallarni yopish
omaremote cancel            rejalashtirilgan o‘chirishni bekor qilish
omaremote panic             favqulodda to‘xtatish
omaremote audit -n 50       faoliyat jurnali
omaremote set language ru|en
omaremote set tunnel_provider cloudflared|manual|none
```

Sozlamalar: `~/.config/omaremote/config.json`, jurnal: `~/.local/state/omaremote/audit.jsonl`, servis loglari: `journalctl --user -u omaremote`.

## Ishlab chiqish

```bash
make test     # go vet, go test -race (unit + soxta Telegram bilan integratsiya), plagin testlari
make e2e      # bosib chiqish testlari: WebApp — headless Chromium’da (soxta Telegram, internet kerak emas),
              # bar vidjeti — haqiqiy Quickshell’da alohida daemon bilan (sizning sozlamalaringizga tegmaydi)
make tunnel   # haqiqiy cloudflared tunnel orqali WebApp’ni internetdan tekshirish (soxta Telegram bilan)
make build    # WebApp (Vite + Preact + xterm.js) va binar
```

Tuzilma: `cmd/omaremote` (CLI + daemon), `internal/*` (bot, web, terminal, tunnel, auth…), `webapp/` (Telegram Mini App), `plugin/sar1k.omaremote/` (Quickshell bar vidjeti), `packaging/` (systemd, PKGBUILD).

Litsenziya: MIT.
