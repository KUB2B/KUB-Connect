# Проверка интернета, скорость и трафик

## Проверка «интернет через VPN работает»

- `internal/xrayconf` — `Options.ProbePort` добавляет второй SOCKS-inbound
  `probe-in` (127.0.0.1, без sniffing) и **первым** правилом шлёт всё с него в
  `proxy` (в Авто — в балансер). Без этого в whitelist-режиме проба на
  `www.gstatic.com` ушла бы direct и всегда показывала бы «работает».
- `internal/app/health.go` — проверка сразу после подключения и каждые 2 мин
  (`healthInterval`), сетевой вызов вне `s.mu`. Результат старой сессии
  отбрасывается по счётчику `s.session` (растёт в `stopHealth`). Состояние —
  `StateDTO.Health` (`checking`/`ok`/`fail`), кнопка «Проверить снова» →
  `CheckHealth()`.
- `gui_app.go` — `Deps.HealthCheck` = `netping.ViaProxy(probe-in,
  generate_204, 8 с)`. Порт probe-in выбирает ОС (`freeSocksPort(0)`), чтобы
  не пересечься с реальным пингом hy2 (`socksPort+1`).
- UI: «Интернет через VPN работает · N мс» / жёлтый бейдж и «Подключено, но
  сервер не отвечает» с подсказкой (Авто или другой сервер).

## Скорость и трафик сессии

- Конфиг xray всегда содержит `stats` и
  `policy.system.statsOutboundUplink/Downlink`.
- `core.Instance.Traffic()` читает счётчики `outbound>>>proxy>>>traffic>>>…`
  (или `proxy-0…N` в Авто) напрямую из stats-фичи, без gRPC API.
  Учитывается **только трафик через VPN**, direct — нет.
- `Service.Traffic()` → `TrafficDTO{up, down, startedAt}`; фронтенд опрашивает
  раз в 1 с и считает скорость по дельте.

## Не сделано

- Ручная проверка на реальном сервере (Proxy и TUN).
