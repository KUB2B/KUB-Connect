# Авто-балансер (как в Hiddify)

Подписка с ≥2 серверами сразу подключается в режиме «Авто»: в сессию идут все
её серверы, xray сам проверяет их и шлёт трафик через самый быстрый живой.

## Ключевые файлы

- `internal/xrayconf/build.go` — `BuildMulti`: outbound'ы `proxy-<i>`,
  `observatory` (probe `https://www.gstatic.com/generate_204` раз в 2 мин,
  параллельно), балансер `proxy` со стратегией `leastPing` и
  `fallbackTag: proxy-0`. Правила, где было `outboundTag: proxy`, получают
  `balancerTag: proxy`. Один сервер → конфиг байт-в-байт как `Build`.
- `internal/app/connect.go` — `sessionServers()`: при `State.ActiveAuto` —
  все серверы подписки по порядку, иначе активный. В TUN обходной маршрут
  ставится для IP **всех** серверов (`resolveServersIPv4`, параллельно).
- `internal/app/servers.go` — `SetAuto(subID)`; `SetActiveServer` выключает
  Авто и переподключает.
- `internal/app/subscriptions.go` — Авто включается при добавлении подписки
  (≥2 серверов), при подключении сессия перезапускается. Обновление подписки
  в Авто перезапускает сессию, только если набор серверов изменился.
  Удаление подписки в Авто при подключении запрещено.
- `internal/core/core.go` `Instance.Probes()`, `internal/tunnel` `Probes()`,
  `internal/app/autostatus.go` `AutoStatus()` — живой статус для UI.
- `frontend/src/main.ts` — опция «Авто — <имя> (лучший из N)» (`auto:<subId>`)
  в выборе сервера, опрос `AutoStatus` каждые 5 с при подключении, точки
  жив/нет/не проверен у серверов, кнопка «Авто» в шапке подписки.

## Подводные камни

- `leastPing` читает только классический `observatory`
  (`*observatory.ObservationResult`), не `burstObservatory`.
- «Сейчас через» в UI — сервер с минимальной задержкой среди живых, по тому же
  правилу, что `leastPing`; реальный выбор роутера не запрашивается.
- Пока observatory не прошёл первый круг, трафик идёт через `proxy-0`.
- Mux и bind на интерфейс применяются к каждому `proxy-<i>`.

## Не сделано

- Ручная проверка с реальной подпиской (блокировка одного сервера файрволом).
