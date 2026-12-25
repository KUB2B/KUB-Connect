# Маршрутизация (whitelist / full-tunnel)

Два режима маршрутизации, независимо от режима перехвата (Proxy/TUN):

- **Whitelist** (по умолчанию) — весь трафик direct, в VPN идут только
  Telegram, отмеченные пресеты сервисов (YouTube, Discord и т.п.) и свои
  домены/IP.
- **Full-tunnel** («Всё через VPN») — весь трафик через VPN, LAN — напрямую,
  опционально RU напрямую (`geoip:ru`).

Список «Исключения — всегда мимо VPN» действует в обоих режимах.

## Пресеты сервисов

`routing.Presets` — фиксированный список, UI строит чекбоксы из него сам.
У пресета есть `Domains` (geosite) и опционально `IPs` (geoip/CIDR) — для
трафика без домена, например звонков WhatsApp (`geoip:facebook`, все IP
Meta). `internal/core/geodata_test.go` проверяет, что все категории пресетов
есть в вшитых `data/*.dat`.

По умолчанию включены Telegram и пресет `whatsapp` (`routing.Default()`).
Чтобы включить пресет у уже существующих пользователей, используется
одноразовая миграция в `store.Load` по полю `State.ProfileVersion`
(`profileVersion` в `store.go`): поднять номер и добавить условие.

## Приоритет правил xray

loop-guard TUN-подсети → block → fake-IP `198.18.0.0/15` → direct (см.
[tun-mode.md](tun-mode.md)) → `category-ru`/`geoip:ru` → direct (только full-tunnel и только при
«RU напрямую»; в whitelist его нет — он лишь перебивал бы пресеты/свои адреса с
российскими IP, например Mango Office) → свои IP → proxy (whitelist; выше
`geoip:private`, чтобы корпоративная подсеть шла в VPN) → `geoip:private` →
direct → Telegram → proxy → пресеты и свои домены → proxy → catch-all →
direct (whitelist) / proxy (full-tunnel).

## Правила по IP и соединения по имени

В режиме Proxy программы передают xray домен, а не адрес. `IPIfNonMatch`
резолвит его, только если на первом проходе не совпало ни одно правило,
поэтому последнее правило full-tunnel — `0.0.0.0/0`, а не `tcp,udp`. Не
менять на `IPOnDemand`: он подменил бы настоящий адрес из TUN ответом DNS и
сломал бы fake-IP. DNS — `UseIPv4`: адрес IPv6 попал бы под `::/0` → block и
закрыл бы сайт с IPv6.

В whitelist последнее правило — `tcp,udp` → direct, то есть для соединений
по имени правила по IP не действуют. Резолвинг добавил бы DNS-запрос (до 4 с,
если 1.1.1.1 недоступен) к каждому сайту.

## Ключевые файлы

- `internal/routing` — вайтлист-логика, категории, `routing.TelegramCIDRs`.
- `internal/xrayconf` — собирает xray routing rules из состояния приложения.
- `internal/vless` — парсер `vless://` ссылок серверов.
- `data/geoip.dat`, `data/geosite.dat` — вшиты в бинарь
  (`internal/geoassets`), не нужно копировать рядом с exe.

## Важная деталь: Telegram и geoip

Канонический v2fly `geoip.dat` **не содержит** категории `geoip:telegram`.
Маршрутизация Telegram по IP использует захардкоженные CIDR
(`routing.TelegramCIDRs`, взяты с core.telegram.org), а не geoip-категорию.
Домены Telegram (`geosite:telegram`) при этом берутся из geosite как обычно.

См. также [tun-mode.md](tun-mode.md) — в TUN-режиме direct-трафик
привязывается к физическому интерфейсу (`sockopt.interface`), чтобы
доменные правила работали и при selective host-route.

## Свои домены

`domainRules` превращает запись без префикса в `domain:<запись>`: xray
считает её подстрокой, и `x.com` ловил бы `netflix.com`. Записи с префиксом
(`geosite:`, `full:`, `regexp:`, `keyword:`) и слова без точки не меняются.
