# Серверы-посредники Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Администратор ставит, проверяет, перенаправляет и удаляет TCP-посредника перед VPN-сервером из скрытого раздела KUB Connect.

**Architecture:** `internal/relay` содержит SSH-клиент, sh-скрипты для сервера и своё хранилище; от `internal/app` и xray не зависит. `gui_app.go` — тонкие привязки. Интерфейс — карточка в настройках, видимая после 7 нажатий на версию.

**Tech Stack:** `golang.org/x/crypto/ssh` (уже в графе, станет прямой), `golang.org/x/sys/windows` (DPAPI), systemd-socket-proxyd, vanilla TS.

**Spec:** `docs/superpowers/specs/2026-12-28-relay-servers-design.md`

## Global Constraints

- Пароль, ключ и адреса не логировать; пароль не сохранять и не включать в ошибки.
- Пароль отправляется только серверу с подтверждённым отпечатком.
- На сервере менять только `kub-relay.socket`, `kub-relay.service` и свою строку `authorized_keys`. Пометка файлов: `# Managed by KUB Connect`.
- `--connections-max=4096`, `LimitNOFILE=32768`, `DynamicUser=yes`, `NoDelay=true`, `KeepAlive=true`.
- Зарубежный адрес — только IP (`netip.ParseAddr`), не равный IP посредника. В скрипты попадают только проверенные IP и числа.
- Таймауты: SSH-соединение 10 с, команда 30 с, проверка порта 5 с.
- Тексты интерфейса и ошибок — дословно из спецификации.
- Сборка под linux, windows, darwin и Windows 7.
- Коммиты — только с разрешения пользователя.

## Review Focus

1. Новый зарубежный адрес недоступен или служба не поднялась → работает старая пересылка (Task 2).
2. Ключ хоста изменился → отказ до отправки пароля или команд (Task 1).
3. Вход по паролю есть, по ключу запрещён → понятная ошибка, строка ключа убрана (Task 3).
4. Сервер уже удалён у хостера → запись можно забыть (Task 3).
5. В `authorized_keys` нет перевода строки в конце → чужой ключ не испорчен (Task 2).

---

### Task 1: SSH-клиент

**Files:** Create `internal/relay/ssh.go`, `internal/relay/ssh_test.go`; Modify `go.mod`.

**Interfaces — Produces:**
```go
type Endpoint struct { Host string; Port int; User string }
func FetchHostKey(ctx context.Context, e Endpoint) (ssh.PublicKey, error) // без аутентификации
func dial(ctx context.Context, e Endpoint, hostKey ssh.PublicKey, auth ...ssh.AuthMethod) (*client, error)
func passwordAuth(password string) []ssh.AuthMethod // password и keyboard-interactive
func (c *client) run(ctx context.Context, cmd, stdin string) (stdout string, err error)
func (c *client) Close() error
var ErrHostKeyChanged, ErrAuth, ErrUnreachable error
```
`FetchHostKey` запоминает ключ в `HostKeyCallback` и обрывает рукопожатие. `dial` сравнивает ключ побайтно и задаёт `HostKeyAlgorithms` по типу закреплённого ключа, иначе сервер может предъявить другой.

- [ ] **Step 1:** В `ssh_test.go` написать тестовый SSH-сервер (пароль, ключ, `exec` через `sh -c`; `HOME` и `PATH` задаёт тест) и тесты:
  - `TestFetchHostKey`: ключ совпал, `PasswordCallback` не вызван.
  - `TestDialHostKeyChanged`: `errors.Is(err, ErrHostKeyChanged)`, `PasswordCallback` не вызван.
  - `TestDialWrongPassword`: `ErrAuth`, текст ошибки не содержит пароль.
  - `TestDialKeyboardInteractive`: вход при запрещённом методе `password`.
  - `TestDialSilentServer`: сервер принял TCP и молчит; при `ctx` 200 мс возврат меньше чем за 2 с с `ErrUnreachable`.
  - `TestRunCancel`: `sleep 30` прерывается отменой `ctx` меньше чем за 2 с.
- [ ] **Step 2:** `go test ./internal/relay/` → FAIL (нет функций).
- [ ] **Step 3:** Реализовать; `go mod tidy`.
- [ ] **Step 4:** `go test -race ./internal/relay/` → PASS.

### Task 2: Скрипты сервера

**Files:** Create `internal/relay/remote.go`, `internal/relay/remote_test.go`.

**Interfaces — Consumes:** `(*client).run`. **Produces:**
```go
type Forward struct { ListenPort int; Target netip.AddrPort }
type RemoteStatus struct { Installed, Active, TargetOK bool; Forward Forward }
func (c *client) checkRoot(ctx context.Context) error        // ErrNotRoot
func (c *client) apply(ctx context.Context, f Forward) error // установка и смена
func (c *client) status(ctx context.Context) (RemoteStatus, error)
func (c *client) uninstall(ctx context.Context) error
func (c *client) addKey(ctx context.Context, line string) error
func (c *client) removeKey(ctx context.Context, line string) error
var ErrNotRoot, ErrNoProxyd, ErrPortBusy, ErrForeignUnits, ErrTargetUnreachable error
```
Скрипты идут через stdin в `sh -s` (не root — `sudo -n sh -s`), ошибки различаются кодами выхода 10–14. Каталог юнитов — переменная пакета `unitDir`, тест её подменяет.

Порядок `apply`: найти proxyd в `/usr/lib/systemd` или `/lib/systemd` → чужие юниты → порт занят не нами (`ss -Hltn "sport = :N"`; при нашем активном сокете на том же порту пропустить) → `timeout 5 bash -c 'exec 3<>/dev/tcp/IP/PORT'` → копии старых юнитов → запись → `daemon-reload` → `enable kub-relay.socket` → остановить service и socket → запустить socket, затем service → `is-active` обоих. При сбое после записи вернуть копии и запустить их; если старых не было, удалить новые.

- [ ] **Step 1:** Тесты с подставными `systemctl`, `ss`, `sudo`, `timeout` в `PATH` (пишут вызовы в файл, результат задаётся переменными окружения):
  - `TestApplyFresh`: оба файла с пометкой и всеми параметрами из Global Constraints; сокет включён.
  - `TestApplyIPv6`: цель записана как `[2001:db8::1]:443`.
  - `TestApplyTargetUnreachable`, `TestApplyPortBusy`, `TestApplyForeignUnits`, `TestApplyNoProxyd`: нужная ошибка, файлы не изменились.
  - `TestApplyRetarget`: порт занят нашим сокетом — адрес меняется.
  - `TestApplyRollback`: `is-active` новой службы неуспешен → содержимое файлов прежнее, старый сокет запущен.
  - `TestStatus`: порт и цель прочитаны из файлов; без файлов `Installed == false`.
  - `TestUninstall`: свои файлы удалены; чужие → `ErrForeignUnits`, целы.
  - `TestKeys`: файл `ssh-rsa AAA other` без перевода строки → после `addKey` дважды и `removeKey` остаётся ровно эта строка; права 0600.
  - `TestCheckRoot`: `id -u` ≠ 0 и `sudo -n` неуспешен → `ErrNotRoot`.
- [ ] **Step 2:** `go test ./internal/relay/` → FAIL.
- [ ] **Step 3:** Реализовать.
- [ ] **Step 4:** `go test -race ./internal/relay/` → PASS. На Windows тесты со `sh` пропускаются.

### Task 3: Хранилище и Manager

**Files:** Create `internal/relay/{relay,protect_windows,protect_other}.go`, `internal/relay/relay_test.go`, `internal/relay/protect_test.go`.

**Interfaces — Produces:**
```go
type Relay struct { ID string; Endpoint; HostKey, Key []byte; Domain string; Forward Forward } // Key — после protect
type AddRequest struct { Host string; SSHPort int; User, Password, Fingerprint, Domain string; ListenPort int; TargetIP string; TargetPort int }
type View struct { ID, Host, Domain string; ListenPort int; Target string } // без ключей
type CheckResult struct { SSH, Active, PortOpen, TargetOK, DomainOK bool; DomainIPs []string; Error string }
func NewManager(path string) *Manager
func (m *Manager) List() ([]View, error)
func (m *Manager) Fingerprint(ctx context.Context, host string, port int) (string, error) // ssh.FingerprintSHA256
func (m *Manager) Add(ctx context.Context, r AddRequest) error
func (m *Manager) Check(ctx context.Context, id string) CheckResult
func (m *Manager) Retarget(ctx context.Context, id, ip string, port int) error
func (m *Manager) Remove(ctx context.Context, id string) error
func (m *Manager) Forget(id string) error
func protect([]byte) ([]byte, error); func unprotect([]byte) ([]byte, error)
```
Порядок `Add`: проверка полей → ключ хоста совпал с `Fingerprint` → вход по паролю → `checkRoot` → `addKey` → новый вход по ключу → `apply` → сохранение. Любой сбой после `addKey` убирает строку ключа через сессию с паролем. Если не удалось сохранить файл, откатываются и ключ, и новая пересылка. Запись атомарная, как `store.Save`. `Check` обновляет `Forward` тем, что прочитано с сервера. `Remove`: `uninstall` → `removeKey` → удаление записи. Мьютекс защищает файл и не держится во время сетевых операций; вторая операция над тем же посредником получает ошибку «Операция уже выполняется».

- [ ] **Step 1:** Тесты:
  - `TestAddAndReload`: новый `Manager` на том же файле делает `Check` по ключу; файл 0600 и не содержит пароль.
  - `TestAddFingerprintMismatch`: пароль не отправлен.
  - `TestAddKeyLoginDisabled`, `TestAddTargetUnreachable`: ошибка, `authorized_keys` прежний, записи нет.
  - `TestAddValidation`: домен вместо IP, `0.0.0.0`, `127.0.0.1`, IP посредника, порт 0 и 65536 → ошибка без подключения.
  - `TestCheckStates`: закрытый порт, недоступная цель и чужой IP домена отражаются каждый в своём поле.
  - `TestRemoveUnreachable`: `Remove` вернул ошибку, запись цела; `Forget` её удаляет.
  - `TestCorruptFile`: `List` и `Add` возвращают ошибку, файл не изменился.
  - `TestProtectRoundTrip`; на Windows ещё: результат не содержит исходных байтов.
- [ ] **Step 2:** `go test ./internal/relay/` → FAIL.
- [ ] **Step 3:** Реализовать. DPAPI — `windows.CryptProtectData` с `CRYPTPROTECT_UI_FORBIDDEN`.
- [ ] **Step 4:** `go test -race ./internal/relay/` → PASS; `go vet ./...` для linux, windows, darwin → чисто.

### Task 4: Привязки и экран

**Files:** Modify `gui_app.go`, `frontend/index.html`, `frontend/src/main.ts`, `frontend/src/style.css`; `frontend/wailsjs/` — генерацией.

**Interfaces — Consumes:** `relay.Manager`. **Produces:** методы `App`: `Relays`, `RelayFingerprint`, `AddRelay`, `CheckRelay`, `RetargetRelay`, `RemoveRelay`, `ForgetRelay` с аргументами и результатами `Manager` без `ctx` (берётся `a.ctx`). Файл — `relays.json` в каталоге `store.DefaultPath()`.

- [ ] **Step 1:** Привязки, затем `wails generate module`; `git checkout frontend/wailsjs/runtime`.
- [ ] **Step 2:** Карточка `section-relays` после `section-logs`, скрыта по умолчанию; 7 нажатий на `#app-version` с паузой до 1 с; ключ `localStorage` `ui.relays`. Форма, шаг с отпечатком, список, смена адреса, подтверждение удаления, «Забыть», «Скрыть раздел». Кнопки через `withBusy`, данные сервера только через `textContent`, поле пароля очищается сразу после отправки.
- [ ] **Step 3:** `npm run build` → успешно; `git checkout frontend/dist/.gitkeep`. `go vet -tags "wails webkit2_41" .` и `GOOS=windows go vet -tags wails .` → чисто.
- [ ] **Step 4:** В браузере с заглушкой Go: раздел не виден до 7 нажатий и виден после перезагрузки; все состояния проверки; длинный IPv6 и узкое окно не ломают вёрстку; Escape закрывает окно подтверждения; светлая и тёмная темы, если есть обе.

### Task 5: Документы и итоговая проверка

**Files:** Create `docs/features/relay-servers.md`; Modify `CLAUDE.md`, `CHANGELOG.md` (`## Unreleased`).

- [ ] **Step 1:** Документ: устройство, хранение ключей, ручное удаление с сервера, смена IP домена. В `CLAUDE.md` — пакет и ссылка. В `docs/USER-GUIDE.md` раздел не описывать: он для администратора.
- [ ] **Step 2:** `go test ./...`, `go test -race ./...`, govulncheck, сборка установщиков Windows 10 и Windows 7 → успешно.
- [ ] **Step 3:** Проверка с пользователем на настоящем VPS: добавление, VPN через посредника, перезагрузка сервера, смена адреса, удаление. До неё функцию готовой не называть.
