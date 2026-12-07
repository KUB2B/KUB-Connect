# Авто-выбор сервера (балансер) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** У подписки есть режим «Авто»: xray сам держит самый быстрый из живых серверов подписки (любого протокола: VLESS, hy2) и переключается без переподключения, если сервер упал. Как `urltest` в Hiddify.

**Architecture:** В xray-конфиге каждый сервер подписки получает свой outbound `proxy-<i>`. Классическая `observatory` проверяет их запросом на probe-URL, `routing.balancers` с тегом `proxy` и стратегией `leastPing` выбирает лучший. Правила маршрутизации ссылаются на `balancerTag: "proxy"` вместо `outboundTag`. Режим хранится в `State.ActiveAuto` (ID подписки). Живой статус читается из observatory работающего xray через цепочку `core → tunnel → app`.

**Tech Stack:** Go, xray-core `app/observatory` + `app/router` leastPing (проверено: leastPing требует именно `observatory`, не `burstObservatory`), Wails/TS.

**Spec:** нет отдельного файла; разговор 2026-12-07 + макет `https://claude.ai/artifact/WWGXPzpYrm4hH3EF7FNMkb#artboard-AutoSelect`. **Зависит от:** `2026-12-07-hysteria2.md` (без hy2 балансер работает, но выбирает только среди VLESS).

## Global Constraints

- Конфиг (`len(servers) > 1`):
  - `"observatory":{"subjectSelector":["proxy-"],"probeURL":"https://www.gstatic.com/generate_204","probeInterval":"2m","enableConcurrency":true}`
  - `"routing":{"balancers":[{"tag":"proxy","selector":["proxy-"],"strategy":{"type":"leastPing"},"fallbackTag":"proxy-0"}], ...}`
  - Правила с `Outbound == "proxy"` превращаются в `{"balancerTag":"proxy"}` (без `outboundTag`).
- `len(servers) == 1` — конфиг байт в байт как сейчас (outbound `proxy`, без observatory и балансера).
- `Mux` и `BindInterface` применяются к каждому `proxy-<i>` по тем же правилам, что к одиночному outbound (hy2 — без mux).
- TUN: `ServerIPs` = объединение IPv4 всех серверов балансера. Резолв параллельно, общий таймаут 3 с (`serverLookupTimeout`).
- «Авто» доступно у подписки с ≥ 2 серверами. Ручной выбор конкретного сервера всегда сбрасывает `ActiveAuto`.
- При добавлении подписки с ≥ 2 серверами «Авто» включается ВСЕГДА (решение владельца 2026-12-07, «как в Hiddify»). Если VPN подключён, происходит переподключение на балансер.
- Обновление подписки в режиме «Авто», когда она подключена: если набор серверов изменился (по `sameConfig`), выполняется переподключение. Если не изменился, сессия не трогается.
- Тексты UI: опция `Авто — <имя подписки> (лучший из N)`; статус на главном `Авто · сейчас через <имя> · <N> мс`; до первой проверки — `Авто · проверяем серверы…`.

## Review Focus

1. Подписка из 2+ серверов, где один не отвечает: трафик не застревает на мёртвом сервере после первой проверки. Тест в Task 1 (`fallbackTag`, селектор); на живом сервере проверяется вручную в Task 5.
2. TUN + Авто: соединения ко всем серверам балансера, а не только к первому, обходят TUN (`ServerIPs`, `sockopt.interface` на каждом `proxy-<i>`). Тест в Task 1 и Task 3.
3. Старый `state.json` без `activeAuto` грузится, режим ручной. Тест в Task 2.
4. Удаление подписки, которая сейчас в «Авто» и подключена → отказ «сначала отключитесь». Неподключённая → `ActiveAuto` сбрасывается. Тест в Task 2.
5. Kill switch или правила с `Network` (например, UDP) не теряют `balancerTag` при замене. Тест в Task 1.

---

### Task 1: xrayconf — несколько серверов + балансер

**Files:**
- Modify: `internal/xrayconf/build.go`
- Test: `internal/xrayconf/build_test.go`

**Interfaces:**
- Produces:
  ```go
  func Build(servers []*vless.ServerConfig, p routing.Profile, opts Options) ([]byte, error) // было: s *vless.ServerConfig
  // len(servers)==0 → error "no servers"; ==1 → как раньше; >1 → proxy-0..n + observatory + balancer
  const BalancerTag = "proxy"; const balancedPrefix = "proxy-"
  ```
  `xrayConfig` получает `Observatory *observatoryConf json:"observatory,omitempty"`; `routingConf` — `Balancers []balancerConf json:"balancers,omitempty"`; `ruleJSON` — `OutboundTag string json:"outboundTag,omitempty"` и `BalancerTag string json:"balancerTag,omitempty"`.
  Все существующие вызовы `Build(srv, …)` → `Build([]*vless.ServerConfig{srv}, …)`: `internal/app/connect.go`, `cmd/headless`, тесты.
- [ ] **Step 1: Тесты:**
  - `TestBuildSingleUnchanged`: `Build([]{s})` выдаёт JSON, идентичный golden-строке, снятой с текущего `Build(s)` до изменений (снять первой строкой шага).
  - `TestBuildBalanced`: 3 сервера (2 vless, 1 hy2) → outbounds `proxy-0..2` + `direct` + `block`; нет outbound `proxy`; `observatory.subjectSelector==["proxy-"]`, `probeURL` и `probeInterval=="2m"`; `balancers[0]` = tag `proxy`, strategy `leastPing`, fallback `proxy-0`; каждое бывшее proxy-правило имеет `balancerTag=="proxy"` и не имеет `outboundTag`; direct/block-правила не тронуты.
  - `TestBuildBalancedBindAndMux`: `BindInterface:"eth0", Mux:true` → у всех `proxy-<i>` есть `sockopt.interface`, mux есть у vless-outbound'ов и отсутствует у hy2.
  - `TestBuildBalancedLoadsInXray`: `serial.LoadJSONConfig` принимает конфиг.
  - `TestBuildEmptyServers`: ошибка.
- [ ] **Step 2:** FAIL. **Step 3:** реализация; tag одиночного остаётся `proxy`. **Step 4:** `go test ./...` PASS (включая обновлённые вызовы).
- [ ] **Step 5:** commit `feat(xrayconf): multi-server balancer (observatory + leastPing)`.

### Task 2: Состояние и сервис — режим «Авто»

**Files:**
- Modify: `internal/store/store.go` (`State.ActiveAuto string json:"activeAuto"`)
- Modify: `internal/app/connect.go` (выбор серверов для сессии, `ServerIPs` всех)
- Modify: `internal/app/serverips.go` (`resolveServersIPv4`)
- Modify: `internal/app/servers.go` (`SetActiveServer` сбрасывает `ActiveAuto`; новый `SetAuto`)
- Modify: `internal/app/subscriptions.go` (автовключение при добавлении; переподключение при смене набора; `RemoveSubscription`)
- Modify: `internal/app/types.go` (`StateDTO.ActiveAuto string json:"activeAuto"`)
- Test: `internal/app/auto_test.go`, `internal/store/store_test.go`

**Interfaces:**
- Consumes: `xrayconf.Build([]*ServerConfig, …)`.
- Produces:
  ```go
  func (s *Service) SetAuto(subID string) error            // "" = выключить; подписка должна существовать и иметь ≥2 сервера; при подключении — переподключение
  func (s *Service) sessionServers() []*vless.ServerConfig // ActiveAuto → серверы подписки по порядку, иначе [активный]
  func resolveServersIPv4(hosts []string) []string         // параллельно, дедуп, общий таймаут serverLookupTimeout
  ```
- [ ] **Step 1: Тесты:**
  - `TestLoadLegacyWithoutActiveAuto` (store): `ActiveAuto == ""`.
  - `TestAddSubscriptionEnablesAuto`: пустое состояние, подписка из 2 серверов → `ActiveAuto == subID`; из 1 сервера → `""`.
  - `TestAddSubscriptionAutoReconnectsWhenConnected`: подключено к ручному серверу, добавили подписку из 2 серверов → `ActiveAuto == subID`, сессия перезапущена (фабрика вызвана 2 раза), XrayJSON содержит `"balancers"`.
  - `TestConnectAutoBuildsBalancer`: `SetAuto(id)` + `Connect` → `captured.XrayJSON` содержит `"balancers"` и `proxy-1`.
  - `TestConnectAutoServerIPsAll`: TUN, 2 сервера с литеральными IP (`203.0.113.7`, `203.0.113.8`) → `captured.ServerIPs` содержит оба.
  - `TestSetActiveServerClearsAuto`.
  - `TestSetAutoRejectsSingleServer`: ошибка «Авто доступно для подписки с несколькими серверами».
  - `TestRefreshAutoChangedReconnects` / `TestRefreshAutoSameNoReconnect` (счётчик фабрики, как в `subscriptions_test.go`).
  - `TestRemoveAutoSubscriptionConnectedRefused` / `TestRemoveAutoSubscriptionClearsAuto`.
- [ ] **Step 2:** FAIL. **Step 3:** реализация. **Step 4:** `go test -race ./internal/...` PASS.
- [ ] **Step 5:** commit `feat(app): auto mode over a subscription`.

### Task 3: Живой статус балансера

**Files:**
- Modify: `internal/core/core.go`
- Modify: `internal/tunnel/tunnel.go`
- Create: `internal/app/autostatus.go`
- Modify: `gui_app.go` (биндинг `AutoStatus`)
- Test: `internal/core/core_test.go`, `internal/app/auto_test.go`

**Interfaces:**
- Produces:
  ```go
  // core
  type Probe struct{ Tag string; Alive bool; DelayMs int64 }
  func (i *Instance) Probes() ([]Probe, error) // extension.Observatory из инстанса → *observatory.ObservationResult; nil-слайс, если observatory нет
  // tunnel
  func (t *Tunnel) Probes() ([]core.Probe, error)
  // app
  type Prober interface{ Probes() ([]core.Probe, error) } // опционально реализуется Connector
  type AutoStatusDTO struct {
      Active  bool             `json:"active"`  // ActiveAuto != "" && подключено
      Current int              `json:"current"` // глобальный индекс сервера с наименьшей задержкой среди живых; -1 = ещё нет данных
      Servers []AutoServerDTO  `json:"servers"`
  }
  type AutoServerDTO struct{ Index int `json:"index"`; Alive bool `json:"alive"`; DelayMs int64 `json:"delayMs"`; Checked bool `json:"checked"` }
  func (s *Service) AutoStatus() AutoStatusDTO // tag proxy-<i> → i-й из sessionServers() → глобальный индекс
  ```
  // ponytail: «текущий» = min задержка среди живых, так же решает leastPing; если xray выберет иначе — увидим расхождение в UI. Реальный выбор балансера через router API — когда понадобится.
- [ ] **Step 1: Тесты:** `TestProbesWithoutObservatory` (core: обычный конфиг → пусто, без ошибки); `TestAutoStatusMapsProbes` (фейковый Connector с `Probes()` → `[proxy-0 alive 80, proxy-1 alive 40, proxy-2 dead]` → `Current` = индекс proxy-1, `Checked` true у всех); `TestAutoStatusNotAuto` → `Active == false`.
- [ ] **Step 2:** FAIL. **Step 3:** реализация. **Step 4:** `go test ./...`, `go vet -tags "wails webkit2_41" .`, `GOOS=windows go vet -tags wails .` PASS.
- [ ] **Step 5:** commit `feat: live balancer status`.

### Task 4: UI

**Files:**
- Modify: `frontend/src/main.ts`, `frontend/src/style.css`, `frontend/wailsjs/` (через `wails generate module`)

- [ ] **Step 1:** Выбор сервера на главном: в каждой `<optgroup>` подписки с ≥2 серверами первой идёт опция `Авто — <имя> (лучший из N)` со значением `auto:<subId>`. При выборе вызывается `SetAuto(id)`, при выборе обычного сервера — `SetActiveServer` (бэкенд сам сбросит Авто). Если `activeAuto` задан, select показывает его.
- [ ] **Step 2:** Статус на главном под заголовком подключения (`status-description`): при `activeAuto` и `conn=connected` каждые 5 с опрашивается `AutoStatus()`. Текст: `Авто · сейчас через <имя> · <N> мс` или `Авто · проверяем серверы…`. Опрос останавливается при отключении.
- [ ] **Step 3:** В группе подписки (Настройки) у каждого сервера при активном Авто вместо кнопки «Выбрать» точка-индикатор: зелёная — жив, красная — нет ответа, серая — не проверен. У текущего сервера подпись «трафик идёт здесь». В заголовке группы — кнопка «Авто» (вкл/выкл).
- [ ] **Step 4:** `npm run build` PASS; проверка в браузере с моками (как для подписок): опция Авто, статус, индикаторы.
- [ ] **Step 5:** commit `feat(ui): auto server selection`.

### Task 5: Документация и ручная проверка

**Files:**
- Create: `docs/features/auto-balancer.md`; Modify: `CLAUDE.md`, `docs/USER-GUIDE.md`, `CHANGELOG.md`, `docs/features/subscriptions.md`.
- [ ] **Step 1:** документация.
- [ ] **Step 2:** ручная проверка с реальной подпиской (≥2 серверов, лучше vless + hy2), Proxy и TUN. Заблокировать один сервер файрволом → через ≤ 2 мин трафик идёт через другой, статус в UI обновился. Результат в ledger.
- [ ] **Step 3:** commit `docs: auto balancer`.
