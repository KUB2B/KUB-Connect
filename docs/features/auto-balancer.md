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
  Имя сервера и `sni`/`sid`/`spx` у Reality не считаются изменением
  (`sessionKey`): 3x-ui выдаёт их случайно при каждом запросе.
  Удаление подписки в Авто при подключении запрещено.
- `internal/core/sticky.go` — допуск: `leastPing` без гистерезиса прыгает
  между серверами с близким пингом, и каждый новый UDP-поток (SIP, RTP)
  уходит через другой сокет сервера — регистрация SIP (Mango Office)
  ломается. `stickyLoop` раз в 10 с читает observatory и закрепляет сервер
  через `routing.BalancerOverrider.SetOverrideTarget`; меняет его, только если
  закреплённый умер или другой быстрее больше чем на 100 мс **и** 30%
  (`pickSticky`). Смена пишется в лог: `balancer: "proxy-0" -> "proxy-1"`.
- `internal/core/core.go` `Instance.Probes()`, `internal/tunnel` `Probes()`,
  `internal/app/autostatus.go` `AutoStatus()` — живой статус для UI.
- `frontend/src/main.ts` — опция «Авто — <имя> (лучший из N)» (`auto:<subId>`)
  в выборе сервера, опрос `AutoStatus` каждые 5 с при подключении, точки
  жив/нет/не проверен у серверов, кнопка «Авто» в шапке подписки.

## Подводные камни

- `leastPing` читает только классический `observatory`
  (`*observatory.ObservationResult`), не `burstObservatory`.
- «Сейчас через» в UI — закреплённый сервер (`Instance.Pinned()`); до первого
  закрепления — самый быстрый живой.
- Закрепление действует на новые соединения; уже открытые доживают на старом.
- Пока observatory не прошёл первый круг (и до первого тика `stickyLoop`),
  выбирает сам `leastPing` / fallback `proxy-0`.
- Mux и bind на интерфейс применяются к каждому `proxy-<i>`.

## Не сделано

- Ручная проверка с реальной подпиской (блокировка одного сервера файрволом).
