# TUN-режим и kill switch

TUN — режим полного перехвата трафика через виртуальный сетевой адаптер (в
отличие от Proxy — системного SOCKS5, который не все приложения уважают,
например Telegram Desktop на Windows). Требует прав администратора/root
(см. [admin-elevation.md](admin-elevation.md)).

## Ключевые файлы

- `internal/tunnel/tunnel.go` — оркестратор: поднимает xray-core, при TUN ещё
  `internal/tun` (движок) + `internal/netcfg` (маршруты ОС) + опционально
  `internal/firewall` (kill switch).
- `internal/tun` — обёртка над `github.com/xjasonlyu/tun2socks/v2` (embedded,
  не субпроцесс). `SetLogWriter`/`SetLogLevel` — логи движка идут в
  `tun.log`, т.к. у GUI-процесса нет полезного stderr.
- `internal/netcfg` — назначает адаптеру IP и маршруты через ОС-специфичные
  команды (`netsh` на Windows, `ip`/`iproute2` на Linux). Только
  вайтлистнутые CIDR заворачиваются в туннель — не default-route (см. ниже).
- `internal/wintundll` — на Windows tun2socks ищет `wintun.dll` только рядом
  с exe / в System32 (не PATH/cwd). Установщик кладёт DLL в `$INSTDIR` рядом
  с exe (запись только администратору), и `Ensure()` грузит её оттуда. Вшитая
  копия (`//go:embed`) распаковывается в пользовательский кэш только когда DLL
  рядом с exe нет (dev/портативный запуск); содержимое файла в кэше сверяется
  побайтно, а не по размеру — DLL исполняется в elevated-процессе, а кэш
  доступен на запись любому процессу пользователя.
- `internal/firewall` — kill switch, **только Linux** (nftables): дропает
  вайтлистнутый трафик, если он не идёт через TUN-интерфейс (fail-closed на
  случай падения tun2socks).
  Защищает **только IP-CIDR** (`tunRouteCIDRs`: Telegram + свои IP): доменные
  пресеты и свои домены под правило не попадают — их адреса заранее
  неизвестны. В full-tunnel и на Windows недоступен (переключатель скрыт).
- `internal/xrayconf` — loop-guard: блокирует исходящие в TUN-подсеть
  (`routing.TUNReservedCIDR` = `192.0.2.0/30`, адаптер `192.0.2.1`), чтобы
  xray не редиалил сам себя через on-link-маршрут адаптера.

## Модель маршрутизации в TUN

Выбран **selective host-route**, не default-route: в TUN-интерфейс попадают
только вайтлистнутые IP/CIDR (Telegram, кастомные), остальной трафик идёт
через физический интерфейс как обычно. Плюс: не нужен fwmark/policy routing,
нет петли по умолчанию. Минус (известное ограничение): доменные правила
(geosite) сами по себе не хост-роутятся — direct-трафик в TUN-режиме
привязывается к физическому интерфейсу через `sockopt.interface`, чтобы
доменные правила xray всё равно работали.

## Известные грабли (уже исправлены, но важны при регрессиях)

- **Петля на TUN-подсети**: если TUN IP/маска слишком широкие (было `/15`),
  on-link-маршрут адаптера сам попадает под catch-all direct → xray редиалит
  через тот же адаптер → флуд UDP-потоков → рост RAM/CPU, Telegram
  «умирает». Фикс: узкий префикс адаптера (`/30`) + явный loop-guard в
  `xrayconf`, блокирующий `routing.TUNReservedCIDR`.
- **Fake-IP DNS на роутере** (Clash/Mihomo/sing-box/podkop): роутер отвечает
  адресами из `198.18.0.0/15`. Раньше TUN жил в этом же диапазоне, и
  loop-guard блокировал весь `/15` → все такие сайты падали с
  `ERR_CONNECTION_CLOSED` (в Proxy тоже: Chrome/Edge читают `socks=` из
  WinINet как SOCKS4 и резолвят DNS сами). Сейчас TUN в `192.0.2.0/30`, а
  `routing.FakeIPCIDR` → direct (на роутер) сразу после loop-guard: VPN-сервер
  fake-IP не знает, `routeOnly` оставляет в dest именно его.
- **Sniffing без `routeOnly`**: `destOverride` без `routeOnly=true` подменяет
  реальный dest сниффленным SNI — ломает MTProto (Telegram шлёт
  fake-TLS/обфусцированный handshake, sniffing путает его с реальным SNI).
  Обязательно `sniffing.routeOnly=true`.
- **Dial storm**: без `Mux` каждое TCP/UDP-соединение приложения — отдельный
  Reality-хендшейк к серверу; при параллельных подключениях (Telegram, Happy
  Eyeballs v4/v6) сервер захлёбывается ретраями. `Settings.Mux` (по
  умолчанию выключен — требует, чтобы клиент на сервере не использовал
  `flow: xtls-rprx-vision`, несовместим с mux) резко снижает число реальных
  соединений к серверу.
- **IPv6 мимо туннеля**: туннель только IPv4. Когда TUN забирает default route
  (full-capture: есть привязка к физическому интерфейсу или включён
  full-tunnel), IPv6 тоже заворачивается в TUN (`netcfg.Config.BlockIPv6`), а
  xray его блокирует правилом `block ::/0` сразу после loop-guard
  (`xrayconf.Options.BlockIPv6`). Иначе на сети с IPv6 браузер идёт по AAAA
  напрямую, и пресеты/свои домены/Telegram обходят VPN. Приложения
  откатываются на IPv4. В legacy selective-модели (интерфейс не определён)
  IPv6 не трогается.
  Если IPv6 в системе нет (`hostHasIPv6`), ошибка IPv6-маршрутов не мешает
  подключению (`runUp`); если есть, она фатальна, иначе будет утечка.
- **Остатки kill switch после падения**: маршруты исчезают вместе с
  TUN-адаптером, а таблица nft `vless_killswitch` — нет, и вайтлистнутые IP
  остаются заблокированными. `App.startup` вызывает `firewall.Off()` при
  запуске с правами root (без root таблицу не удалить — только
  `sudo nft delete table inet vless_killswitch`).
- **Смена сети при активном TUN**: сокеты xray привязаны к интерфейсу,
  который был default в момент подключения. `internal/app/netwatch.go` раз в
  5 с сверяет имя default-интерфейса и при смене (Wi-Fi ↔ Ethernet)
  переподключается под тем же `s.mu` (`disconnectLocked` + `connectLocked`).
  Пропавший default route сменой не считается — ждём возвращения. Смена
  шлюза на том же интерфейсе не отслеживается, неудачное переподключение не
  повторяется.
- **`Router.Down` не возвращает ошибок**: после смены сети маршруты на
  старом интерфейсе уже удалены ОС, и `netsh … delete route` отвечает «Элемент
  не найден». Раньше это превращало отключение в ошибку, `tunnel` считал
  маршруты неснятыми, и каждое следующее подключение упиралось в ту же
  ошибку до перезапуска приложения; автопереподключение (`netwatch`) тоже
  останавливалось на этом шаге. Отсутствующий маршрут — это и есть нужный
  результат. Windows-роутер запоминает интерфейс, на который ставил
  bypass-маршрут сервера, и удаляет с него, а не с текущего default.
  Установка bypass-маршрута идемпотентна: на Windows перед `add route`
  выполняется best-effort `delete route` на том же интерфейсе (у `netsh` нет
  `replace`), на Linux используется `ip route replace` — оставшийся от прошлой
  сессии маршрут не должен ломать подключение ошибкой «Этот объект уже
  существует».
- **Консоль netsh мелькает**: подпроцессы `netsh` запускать с
  `SysProcAttr{HideWindow, CreationFlags: CREATE_NO_WINDOW}` на Windows.
- **PowerShell при включении TUN**: поиск физического default route выполняется
  напрямую через Windows IP Helper API (`GetIpForwardTable2`), поэтому
  PowerShell не запускается. `netsh` пока используется только для изменения
  адреса и маршрутов и работает без консольного окна.
