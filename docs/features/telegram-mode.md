# Режим «Telegram без VPN»

Запасной режим на случай, когда VPN-сервер недоступен: Telegram работает через
локальный MTProto-прокси, который ходит на веб-адреса Telegram. Сервер, права
администратора и xray не нужны. Идея и детали протокола —
[Flowseal/tg-ws-proxy](https://github.com/Flowseal/tg-ws-proxy) (MIT). Дизайн:
`docs/superpowers/specs/2026-12-25-telegram-mode-design.md`.

## Путь

Telegram → `127.0.0.1:порт` → WebSocket/TLS → `kwsN.web.telegram.org/apiws` →
дата-центр N. Каждый MTProto-пакет — отдельный WebSocket-кадр (`readPacket`).
Перешифровывается только внешняя обфускация (AES-CTR), содержимое не читается.

- `internal/tgproxy/obfs.go` — первые 64 байта (секрет, DC, формат пакетов).
- `upstream.go` — подключение: сначала IP `149.154.167.220`, затем DNS;
  сертификат проверяется. `Probe` — настоящий MTProto-запрос `req_pq_multi`.
- `proxy.go` — сервер, `Connected()` (сейчас или меньше минуты назад).
- `internal/app/telegram.go` — режим, порт, секрет, время жизни.
- `cmd/tgproxy` — проверка сети без GUI: `go run ./cmd/tgproxy`.

## Когда прокси слушает

| `State.AppMode` | Состояние | Прокси |
|---|---|---|
| `telegram` | включён | напрямую |
| `vpn` | подключён и `Telegram.Linked` | через SOCKS-вход сессии xray |
| любой | выключен | не слушает |

В режиме VPN действуют обычные правила: `149.154.167.220` входит в
`TelegramCIDRs`. Прямого обхода нет: если VPN не отвечает, соединение рвётся.
`Linked` ставится, когда Telegram впервые подключился с верным секретом.

## Грабли

- Telegram запоминает порт и секрет, поэтому они хранятся в `state.json` и сами
  не меняются. Новый порт — только `ChangeTelegramPort` (сбрасывает `Linked`).
- Ссылка содержит секрет: не логировать и не отдавать во фронтенд
  (`OpenTelegram`/`CopyTelegramLink` работают на стороне Go).
- `tgproxy.Stop` ждёт свои горутины под `s.mu`, поэтому `OnChange` обязан
  уходить в отдельную горутину.
- В режиме Telegram `s.connector` — `telegramSession`: «сервер используется»
  проверяйте через `vpnInUse()`, а не `connector != nil`.
- Звонки через MTProto-прокси не работают — это ограничение Telegram.
