# Режим «Telegram без VPN» Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [x]`) syntax for tracking.

**Goal:** Telegram Desktop работает через KUB Connect без VPN-сервера: локальный MTProto-прокси поверх веб-адресов Telegram и отдельный режим на главной.

**Architecture:** `internal/tgproxy` принимает MTProto-прокси-соединения на `127.0.0.1` и пересылает каждый пакет отдельным WebSocket-кадром на `kwsN.web.telegram.org`. `app.Service` владеет режимом и временем жизни прокси; в режиме VPN прокси ходит через SOCKS-вход текущей сессии xray. Интерфейс только отображает `StateDTO`.

**Tech Stack:** Go stdlib crypto, `gorilla/websocket` v1.5.3, `golang.org/x/net/proxy`, Wails v2, vanilla TS.

**Spec:** `docs/superpowers/specs/2026-12-25-telegram-mode-design.md`

## Global Constraints

- Слушать только `127.0.0.1`; секрет (16 байт, ссылка с префиксом `dd`) не логировать.
- Адрес: сначала `149.154.167.220:443`, затем `kwsN.web.telegram.org:443` через DNS; media — `kwsN-1`; DC 203 → `kws2`. Путь `/apiws`, субпротокол `binary`. Сертификат проверяется всегда.
- Порт по умолчанию `1443`. Сохранённый порт меняет только кнопка «Выбрать другой порт».
- Проверка: `req_pq_multi` к DC 2 сразу, затем раз в 2 мин, повтор через 15 с.
- «Подключён» = есть соединение с верным секретом сейчас или меньше минуты назад.
- Тексты интерфейса брать из спецификации дословно.
- Без Cloudflare, Fake TLS, тестовых DC, доступа из локальной сети.
- Коммиты — только с разрешения пользователя.

## Review Focus

1. Пакет пришёл кусками или несколько пакетов сразу → каждый уходит целым кадром (Task 1).
2. К порту подключилась чужая программа или неверный секрет → соединение закрыто, остальные живут, статус не меняется (Task 1).
3. `149.154.167.220` закрыт, но DNS-адрес работает → соединение устанавливается (Task 1).
4. Обновление подписки или правка серверов при включённом режиме Telegram → сессия не трогается (Task 3).
5. Подмена сертификата в сети → ошибка, а не соединение (Task 1).

---

### Task 1: `internal/tgproxy`

**Files:** Create `internal/tgproxy/{obfs,upstream,proxy}.go`, `internal/tgproxy/proxy_test.go`; Modify `go.mod` (websocket — прямая зависимость).

**Interfaces — Produces:**
```go
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)
type Config struct {
	Port     int             // 0 = любой свободный
	Secret   []byte          // 16 байт
	Dial     DialFunc        // nil = net.Dialer
	Logf     func(string, ...any)
	OnChange func()          // первый клиент пришёл / последний ушёл; без блокировок
}
func Start(cfg Config) (*Proxy, error)
func (p *Proxy) Stop()                 // закрывает все соединения и ждёт их
func (p *Proxy) Port() int
func (p *Proxy) Connected() bool       // сейчас или < 1 мин назад
func NewSecret() []byte
func Link(port int, secret []byte) string // tg://proxy?server=127.0.0.1&port=…&secret=dd…
func Probe(ctx context.Context, dial DialFunc, dc int, media bool) (time.Duration, error)
```

- [x] **Step 1: Тесты** против локального TLS+WebSocket-сервера с собственным сертификатом `*.web.telegram.org`, который сам расшифровывает поток:
  - `TestRelay` (abridged, intermediate, padded): хост `kws2`/`kws4-1` по DC и media; init у сервера содержит тот же тег и DC; пакет, отправленный по байту, и три пакета одной записью → ровно по кадру на пакет; ответ доходит до клиента без искажений.
  - `TestWrongSecret`: соединение закрыто, наверх никто не ходил, `Connected()==false`, следующий верный клиент работает.
  - `TestFallsBackToDNS`: `Dial` отказывает для IP → используется `kws2.web.telegram.org:443`.
  - `TestRejectsForeignCertificate`: `Probe` возвращает ошибку.
  - `TestProbe`: верный `resPQ` → nil; чужой nonce → ошибка.
  - `TestStopClosesClients`: `Stop` завершается, клиент получает EOF, порт свободен.
- [x] **Step 2:** `go test ./internal/tgproxy` → FAIL (нет пакета).
- [x] **Step 3:** Реализация. Клиент → сервер: читать по одному пакету (длина из заголовка протокола, не больше 16 МиБ), отправлять кадром. Сервер → клиент: потоковое копирование.
- [x] **Step 4:** `go test -race ./internal/tgproxy` → ok.

### Task 2: `cmd/tgproxy` — проверка в проблемной сети (ворота)

**Files:** Create `cmd/tgproxy/main.go`.
**Consumes:** весь API Task 1.

- [x] **Step 1:** Программа: `Probe` всех DC 1–5 (обычные и media) с временем или ошибкой, вывод по-русски; затем `Start` и ссылка; флаг `-port` (1443, занят → свободный). Окно не закрывается само.
- [x] **Step 2:** Запуск на Linux: 10 ответов; `req_pq_multi` через сам прокси получает `resPQ`. Собрать `.exe` для Windows 10 и 7.
- [x] **Step 3: Ворота.** Пройдены 2026-12-25: пользователь проверил, работает. Пользователь проверяет в сети с блокировкой: сообщения, фото, файл > 10 МБ. Закрыто по TLS-отпечатку → uTLS в Task 1. Закрыты адреса → стоп, пересмотр спецификации. **Task 3 до этого не начинать.**

### Task 3: состояние и жизненный цикл в `internal/app`

**Files:** Create `internal/app/telegram.go`, `telegram_test.go`; Modify `internal/store/store.go`, `internal/app/{app,connect,autoconnect,types}.go`.

**Interfaces — Produces:**
```go
// store.State
AppMode  AppMode        `json:"appMode"`  // "vpn" (по умолчанию) | "telegram"
Telegram TelegramState  `json:"telegram"` // {Secret string(hex); Port int; Linked bool}
// app.Service
func (s *Service) SetAppMode(mode string) error // ошибка «Сначала отключитесь», если не disconnected/error
func (s *Service) UseTelegram() error           // отключить VPN → сменить режим → включить
func (s *Service) ChangeTelegramPort() error    // новый порт, Linked=false, включить
func (s *Service) TelegramLink() string
// StateDTO
AppMode string `json:"appMode"`
Telegram TelegramDTO `json:"telegram"` // {connected, wasConnected, portBusy bool; port int}; без секрета
```
Health в режиме Telegram пишется в тот же `HealthDTO`. `Deps.TgProbe` подменяется в тестах.

- [x] **Step 1: Тесты:** `TestTelegramNeedsNoServerOrAdmin`; `TestProxyLifetime` (таблица «когда слушает» из спецификации); `TestVPNModeNeverDialsDirect` (наверх только через SOCKS сессии; SOCKS мёртв → обрыв); `TestPortAndSecretSurviveRestart`; `TestBusyPort` (Telegram → ошибка и `portBusy`; VPN → подключён и `portBusy`); `TestChangePort`; `TestUseTelegramKeepsModeWhenDisconnectFails`; `TestModeLockedWhileConnected`; `TestAutoConnectTelegram` (без серверов, `WantsElevatedAutoConnect()==false`); `TestSubscriptionRefreshKeepsTelegramSession`; `TestOldStateLoadsAsVPN`.
- [x] **Step 2:** FAIL. **Step 3:** реализация. **Step 4:** `go test -race ./...` → ok.

### Task 4: GUI

**Files:** Modify `gui_app.go`, `frontend/index.html`, `frontend/src/main.ts`, `frontend/src/style.css`; `frontend/wailsjs` генерирует `wails build`.

**Consumes:** API Task 3. **Produces:** привязки `SetAppMode`, `UseTelegram`, `ChangeTelegramPort`, `CopyTelegramLink`, `OpenTelegram`.

- [x] **Step 1:** Привязки; `UseTelegram` не требует повышения прав. Проверить, что `BrowserOpenURL` открывает `tg://` на Windows; если нет — `ShellExecuteW`.
- [x] **Step 2:** Главная по макету и таблице состояний; скрытие блоков VPN; подсказка после выключения; кнопка «Включить Telegram без VPN» при `conn=error` или `health=fail`, но не после отказа от прав администратора.
- [x] **Step 3:** Браузер с заглушкой Go: каждая строка таблицы состояний, переход при отказе, ширина окна 480 px, клавиатура. `npm run build`, `go vet -tags wails` для Linux и Windows.

### Task 5: документация и сборка

- [x] `docs/features/telegram-mode.md` (новый), `USER-GUIDE.md`, `CHANGELOG.md`, `CLAUDE.md`, ссылка на tg-ws-proxy (MIT).
- [x] Полный прогон: `go test ./...`, `-race`, vet трёх ОС, `govulncheck`, установщики Windows 10 и 7.
- [ ] Ручные проверки из спецификации — за пользователем.
