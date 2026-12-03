# Подписки (subscription URL) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Пользователь вставляет URL подписки (Marzban / 3x-ui / Remnawave) в то же поле, что и `vless://`; клиент скачивает список серверов, показывает их группой, обновляет по кнопке и автоматически.

**Architecture:** Новый пакет `internal/subscription` (чистые функции: fetch + decode + parse headers, без состояния). `store.State` получает `Subscriptions`, `vless.ServerConfig` — поле `SubID`. `internal/app/subscriptions.go` оркеструет: сеть — вне `s.mu`, замена серверов подписки — под `s.mu` с сохранением активного сервера. Фронт: группировка списка серверов по `subId`.

**Tech Stack:** Go stdlib (`net/http`, `encoding/base64`, `crypto/rand`), Wails v2, vanilla TS.

**Spec:** нет отдельного spec-файла; требования — разговор 2026-12-03, сведены в Global Constraints.

## Global Constraints

- Формат подписки: тело — base64 (std или URL, с паддингом или без) от списка ссылок по одной на строку; если base64 не декодируется — тело трактуется как plain text.
- Поддерживаемая схема ссылок — только `vless://`; прочие строки (`vmess://`, `trojan://`, `hysteria2://`, `ss://`, мусор) пропускаются, их число пишется в лог (`logbus`) — не ошибка.
- 0 распознанных vless-серверов = ошибка; существующие серверы подписки при этом НЕ удаляются.
- Заголовки: `subscription-userinfo` (`upload=N; download=N; total=N; expire=UNIX`), `profile-title` (может быть `base64:<...>`), `profile-update-interval` (часы). Отсутствие любого — не ошибка.
- HTTP: только схемы `http`/`https`; таймаут 30 с; тело ≤ 4 MiB (`io.LimitReader`); статус ≠ 2xx — ошибка с кодом.
- `User-Agent: v2rayN/7.0 KUB-Connect/<Version>` — панели выбирают формат по UA (regex `^v2rayN/`), иначе Remnawave/Marzban могут вернуть не base64.
- Интервал автообновления: `profile-update-interval` если есть, иначе 24 ч; проверка при старте и раз в час.
- URL подписки содержит токен: в лог писать только host, не полный URL.
- Тексты UI и ошибок — на русском.
- Ручные серверы (`SubID == ""`) обновление подписок не трогает.

## Review Focus

1. Обновление подписки во время подключения, активный сервер есть в новом списке → индекс `ActiveServer` указывает на тот же сервер (совпадение по `Host+Port+UUID`), сессия не рвётся. Тест в Task 3.
2. Активный сервер исчез из подписки во время подключения → `ActiveServer` = первый сервер этой подписки, переподключение (как в `SetActiveServer`). Тест в Task 3.
3. Подписка вернула пустой/битый ответ (панель упала, 0 vless) → старые серверы остаются, у подписки `LastError`. Тест в Task 3.
4. Удаление подписки, в которой активный сервер, при подключении → отказ «сервер используется — сначала отключитесь». Тест в Task 3.
5. Старый `state.json` без `subscriptions`/`SubID` грузится без ошибок, серверы ручные. Тест в Task 2.

---

### Task 1: `internal/subscription` — fetch и декодирование

**Files:**
- Create: `internal/subscription/subscription.go`
- Test: `internal/subscription/subscription_test.go`

**Interfaces:**
- Produces:
  ```go
  type Info struct {
      Title          string
      Upload, Download, Total int64
      Expire         int64         // unix seconds, 0 = нет
      UpdateInterval time.Duration // 0 = не задан
  }
  type Result struct {
      Servers []*vless.ServerConfig
      Skipped int  // нераспознанные строки
      Info    Info
  }
  func Fetch(ctx context.Context, rawURL, version string) (*Result, error)
  func Decode(body []byte) (servers []*vless.ServerConfig, skipped int) // без ошибки: 0 серверов проверяет Fetch
  func parseUserInfo(h string) (up, down, total, expire int64)
  ```

- [ ] **Step 1: Тесты**
  - `TestDecodeBase64Std`, `TestDecodeBase64URLNoPad`, `TestDecodePlainText`: тело из 2 vless + 1 `vmess://...` + пустая строка + `\r\n` → `len(servers)==2`, `skipped==1`.
  - `TestParseUserInfo`: `"upload=1; download=2; total=10; expire=1700000000"` → 1,2,10,1700000000; пробелы и порядок произвольные; мусор → нули.
  - `TestFetch` через `httptest.Server`: проверяет `r.Header.Get("User-Agent")` начинается с `v2rayN/`, отдаёт base64 + заголовки (`profile-title: base64:` + base64("Мой VPN"), `profile-update-interval: 12`) → `Info.Title=="Мой VPN"`, `UpdateInterval==12h`.
  - `TestFetchErrors`: статус 500 → ошибка содержит `500`; тело без vless → ошибка «в подписке нет поддерживаемых серверов»; `ftp://x` → ошибка схемы; тело 5 MiB → ошибка/обрезка не паникует.
- [ ] **Step 2:** `go test ./internal/subscription/...` — FAIL (нет пакета).
- [ ] **Step 3: Реализация.** `Decode`: `bytes.TrimSpace`, попытка `base64.StdEncoding`, `RawStdEncoding`, `URLEncoding`, `RawURLEncoding` по очереди; при неудаче — сырой текст. Строки через `strings.Split` по `\n` + `TrimSpace`; `vless.Parse` для `vless://`, остальное непустое → `skipped++`. `Fetch`: `http.Client{Timeout: 30*time.Second}`, `io.LimitReader(body, 4<<20)`.
- [ ] **Step 4:** `go test ./internal/subscription/...` — PASS.
- [ ] **Step 5:** commit `feat(subscription): fetch and decode subscription URLs`.

### Task 2: Хранилище — `Subscription` и `SubID`

**Files:**
- Modify: `internal/store/store.go` (тип + поле `State.Subscriptions`)
- Modify: `internal/vless/config.go` (поле `SubID`)
- Test: `internal/store/store_test.go`

**Interfaces:**
- Produces:
  ```go
  // store
  type Subscription struct {
      ID        string    `json:"id"`        // 16 hex, crypto/rand
      URL       string    `json:"url"`
      Name      string    `json:"name"`      // profile-title или host URL
      UpdatedAt time.Time `json:"updatedAt"` // последнее УСПЕШНОЕ обновление
      LastError string    `json:"lastError"`
      Upload, Download, Total, Expire int64   // json: upload/download/total/expire
      IntervalHours int   `json:"intervalHours"` // 0 → 24
  }
  State.Subscriptions []*Subscription `json:"subscriptions"`
  // vless.ServerConfig
  SubID string // "" = добавлен вручную; ponytail: метаданные хранилища в парсерном типе, вынести в обёртку если появится второй протокол
  ```
- [ ] **Step 1:** `TestLoadLegacyWithoutSubscriptions`: JSON состояния без `subscriptions` и без `SubID` → `Load` ок, `Subscriptions==nil`, `Servers[0].SubID==""`. `TestSaveLoadSubscriptionRoundTrip`: одна подписка + сервер с `SubID` переживают Save/Load.
- [ ] **Step 2:** `go test ./internal/store/...` — FAIL (нет полей).
- [ ] **Step 3:** добавить поля.
- [ ] **Step 4:** `go test ./...` — PASS (ничего больше не сломано).
- [ ] **Step 5:** commit `feat(store): persist subscriptions`.

### Task 3: Сервис — CRUD и обновление подписок

**Files:**
- Create: `internal/app/subscriptions.go`
- Modify: `internal/app/servers.go` (`AddServer`: `http://`/`https://` → `AddSubscription`)
- Modify: `internal/app/types.go` (DTO)
- Modify: `internal/app/app.go` (`snapshot` заполняет подписки)
- Test: `internal/app/subscriptions_test.go`

**Interfaces:**
- Consumes: `subscription.Fetch`, `store.Subscription`, `ServerConfig.SubID`.
- Produces:
  ```go
  func (s *Service) AddSubscription(url string) error          // fetch ДО добавления; ошибка → ничего не сохраняем
  func (s *Service) RefreshSubscription(id string) error
  func (s *Service) RefreshStale(now time.Time)                // обновляет те, у кого UpdatedAt+interval < now; ошибки → LastError
  func (s *Service) RemoveSubscription(id string) error        // удаляет подписку и её серверы
  func (s *Service) applySubscription(sub *store.Subscription, res *subscription.Result) error // под s.mu
  // DTO
  type SubscriptionDTO struct {
      ID, Name, Host, LastError string // Host — только хост URL, не полный URL (токен)
      UpdatedAt, Expire int64          // unix
      Upload, Download, Total int64
  } // json camelCase
  ServerDTO.SubID string `json:"subId"`
  StateDTO.Subscriptions []SubscriptionDTO `json:"subscriptions"`
  ```
- Правило `applySubscription`: новые серверы получают `SubID`; удаляются все серверы с этим `SubID`, новые вставляются на место первого удалённого (или в конец). Активный сервер: если был из этой подписки — ищется в новом списке по `Host+Port+UUID`; найден → индекс переносится, сессия не трогается; не найден → `ActiveServer` = первый сервер подписки и, если `s.conn == ConnConnected`, `disconnectLocked()`+`connectLocked()`. Если активный — ручной/другой подписки, его индекс пересчитывается по указателю. Ошибка `persist` → откат как в `AddServer`.
- Сеть (`Fetch`) — без `s.mu`; `ctx` с таймаутом 30 с.
- [ ] **Step 1: Тесты** (`httptest.Server`, фейковый Factory из `connect_test.go`):
  - `TestAddSubscriptionViaAddServer`: `AddServer(srv.URL)` → 2 сервера с одинаковым непустым `SubID`, одна подписка, `ActiveServer==0`.
  - `TestAddSubscriptionFailsKeepsNothing`: сервер отдаёт 500 → ошибка, `Subscriptions` пуст.
  - `TestRefreshKeepsActiveByIdentity`: ручной сервер + подписка из A,B; активен B, подключено; ответ меняется на C,B → активен B (по UUID), `Connector.Start` вызван 1 раз.
  - `TestRefreshActiveRemovedReconnects`: активен B, подключено; ответ становится C → активен C, Start вызван 2 раза.
  - `TestRefreshEmptyKeepsServers`: ответ без vless → `RefreshSubscription` ошибка, серверы те же, `LastError` непустой, `UpdatedAt` не изменился.
  - `TestRemoveSubscriptionActiveConnectedRefused`: ошибка содержит «сначала отключитесь».
  - `TestRemoveSubscriptionDropsOnlyItsServers`: ручной сервер остаётся, `ActiveServer` валиден.
  - `TestRefreshStaleRespectsInterval`: `UpdatedAt=now-1h`, интервал 24 → запроса к серверу нет (счётчик хендлера); `now+25h` → запрос есть.
  - `TestSnapshotHidesSubscriptionToken`: `SubscriptionDTO.Host` не содержит path/query.
- [ ] **Step 2:** `go test ./internal/app/... -run Subscription` — FAIL.
- [ ] **Step 3:** реализация по правилам выше. ID: `hex.EncodeToString` от 8 байт `crypto/rand`. Name: `Info.Title`, иначе `url.Hostname()`.
- [ ] **Step 4:** `go test ./internal/app/...` — PASS.
- [ ] **Step 5:** commit `feat(app): subscriptions add/refresh/remove`.

### Task 4: Wails-биндинги и автообновление

**Files:**
- Modify: `gui_app.go`

**Interfaces:**
- Consumes: методы Task 3.
- Produces: `App.RefreshSubscription(id string) error`, `App.RemoveSubscription(id string) error` (обёртки через `a.service()`, как `RemoveServer`). Отдельный `AddSubscription` не нужен — идёт через `AddServer`.
- [ ] **Step 1:** добавить обёртки; в `startup` рядом с `MaybeAutoConnect` (`gui_app.go:175`) запустить горутину: `RefreshStale(time.Now())` сразу, затем `time.NewTicker(time.Hour)` до `ctx.Done()`.
- [ ] **Step 2:** `go vet -tags "wails webkit2_41" .` и `go build -tags "wails webkit2_41" .` — без ошибок; `GOOS=windows go vet -tags wails .` — без ошибок.
- [ ] **Step 3:** commit `feat(gui): subscription bindings and auto-refresh`.

### Task 5: Фронтенд

**Files:**
- Modify: `frontend/src/main.ts` (рендер списка ~строка 202, форма добавления ~строка 749)
- Modify: `frontend/index.html` (placeholder поля, при необходимости)
- Modify: `frontend/src/style.css` (заголовок группы)
- Generated: `frontend/wailsjs/` (через `make dev`/`wails build`, руками не править)

- [ ] **Step 1:** Поле ввода: placeholder «Ссылка vless:// или URL подписки»; пустой ввод — ошибка «Вставьте ссылку vless:// или URL подписки».
- [ ] **Step 2:** Список серверов группируется: сначала ручные (`subId === ""`), затем для каждой подписки заголовок `<li class="sub-header">`: имя, «обновлено <dd.mm hh:mm>», трафик `использовано / всего ГБ` (если `total>0`), «до <dd.mm.yyyy>» (если `expire>0`, красным если < 3 дней), `lastError` красным; кнопки «Обновить» (`RefreshSubscription`, `withBusy`) и «Удалить» (двойное подтверждение как у сервера). Индексы серверов в `select/ping/remove` остаются глобальными индексами `state.servers`.
- [ ] **Step 3:** `cd frontend && npm run build` — PASS.
- [ ] **Step 4:** `make dev`, ручная проверка: добавить реальную подписку → группа с серверами; «Обновить»; удалить подписку; рестарт приложения сохраняет группу.
- [ ] **Step 5:** commit `feat(ui): subscription groups in server list`.

### Task 6: Документация

**Files:**
- Create: `docs/features/subscriptions.md` (формат, UA, правила активного сервера, автообновление, что пропускается)
- Modify: `CLAUDE.md` (ссылка в «Документация по фичам»), `docs/USER-GUIDE.md` (как добавить подписку), `CHANGELOG.md` (Unreleased)

- [ ] **Step 1:** написать; **Step 2:** commit `docs: subscriptions`.
