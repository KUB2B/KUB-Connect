# Hysteria2

Серверы `hysteria2://` и `hy2://` работают наравне с VLESS: добавляются вручную,
из подписки и из буфера; подключаются в Proxy и TUN. Протокол реализован
встроенным xray-core (`proxy/hysteria` + транспорт `hysteria`), отдельного
ядра нет.

## Ключевые файлы

- `internal/vless/hysteria2.go` — `ParseLink` (выбор парсера по схеме) и
  `parseHysteria2`. Тип сервера общий: `vless.ServerConfig` с полем
  `Protocol` (`""` = VLESS для старых `state.json`) и hy2-полями.
- `internal/xrayconf/build.go` — `buildHysteria2Outbound`.
- `internal/app/ping.go` — `realPing`; `gui_app.go` — `realPing`
  (временный xray + `netping.ViaProxy`).

## Ссылка

`hysteria2://<auth>@<host>:<port>[,<ports>]/?sni=&insecure=&pinSHA256=&obfs=salamander&obfs-password=&mport=&alpn=#<name>`

- Authority разбирается вручную: порт может быть списком/диапазоном
  (`443,5000-6000`), который `url.Parse` не принимает. Первый номер — `Port`,
  весь список — `HopPorts` (port hopping); `mport=` перекрывает.
- Без порта — 443, без `sni` — host.
- `obfs` — только `salamander` и только с `obfs-password`, иначе ссылка
  отклоняется (в подписке — пропускается).

## Конфиг xray

```json
{"protocol":"hysteria","settings":{"version":2,"address":"…","port":443},
 "streamSettings":{"network":"hysteria","security":"tls",
   "tlsSettings":{"serverName":"…","alpn":["h3"],"pinnedPeerCertSha256":"…"},
   "hysteriaSettings":{"version":2,"auth":"…"},
   "finalmask":{"udp":[{"type":"salamander","settings":{"password":"…"}}],
                "quicParams":{"udpHop":{"ports":"20000-30000"}}}}}
```

- Salamander и port hopping в этой версии xray живут в
  `streamSettings.finalmask`, а не в `hysteriaSettings`.
- Mux для hy2 не включается (QUIC мультиплексирует сам).
- `sockopt.interface` в TUN-режиме ставится так же, как у VLESS.

## Самоподписанный сертификат

xray (с `v1.260327.0`) **отклоняет** `allowInsecure` (удалён после 2026-06-01).
Поэтому `insecure=1` работает только вместе с `pinSHA256` (отпечаток
сертификата сервера → `pinnedPeerCertSha256`). Без отпечатка подключение
завершается ошибкой с подсказкой. Отключать проверку сертификата молча
нельзя.

## Пинг

У hy2 нет TCP-порта, поэтому пинг — реальная задержка: временный xray с
одним сервером (весь трафик через него) и `GET
https://www.gstatic.com/generate_204` через его SOCKS, таймаут 8 с. VLESS
по-прежнему пингуется TCP-подключением.
