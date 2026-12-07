# Подписки (subscription URL)

Пользователь вставляет URL подписки (Marzban / 3x-ui / Remnawave) в то же
поле, что и `vless://`. `Service.AddServer` распознаёт `http(s)://` и
передаёт его в `AddSubscription`.

## Ключевые файлы

- `internal/subscription` — `Fetch` (HTTP GET) и `Decode` (разбор тела).
  Состояния не хранит.
- `internal/store` — `State.Subscriptions []*Subscription`. Серверы подписки
  лежат в общем `State.Servers` с `ServerConfig.SubID == Subscription.ID`;
  ручные серверы — с `SubID == ""`.
- `internal/app/subscriptions.go` — `AddSubscription`, `RefreshSubscription`,
  `RefreshStale`, `RemoveSubscription`, `applyLocked`.
- `gui_app.go` — биндинги и цикл автообновления (`RefreshStale` при старте и
  каждые 30 мин); `connectLocked` дополнительно запускает `RefreshStale` в
  фоне после каждого подключения. Кнопки «Обновить» в UI нет.
- `frontend/src/main.ts` — `subscriptionHeader`, группировка в
  `renderServerList` и `<optgroup>` в выборе сервера.

## Формат

- Тело ответа — base64 (std/url, с паддингом или без, переносы строк
  допускаются) от списка ссылок по одной на строку. Если base64 не
  декодируется, тело читается как обычный текст.
- Берутся `vless://`, `hysteria2://` и `hy2://` (`vless.ParseLink`); остальные
  непустые строки (vmess, trojan, ss) считаются в `Skipped` и показываются в UI.
- 0 поддерживаемых серверов — ошибка: старый список не затирается.
- Заголовки: `subscription-userinfo` (трафик/срок), `profile-title`
  (в т.ч. `base64:…`), `profile-update-interval` (часы).
- `User-Agent: v2rayN/7.0 KUB-Connect/<версия>`: панели выбирают формат по UA,
  на незнакомый могут отдать JSON для Clash/sing-box.
- Лимиты: таймаут 30 с, тело ≤ 4 MiB, только http/https.

## Правила обновления

- Сеть — вне `s.mu`; замена списка — под `s.mu` в `applyLocked`.
- Серверы подписки встают на место её первого старого сервера, остальные
  не двигаются.
- Активный сервер ищется в новом списке по `Host+Port+UUID`. Нашёлся —
  индекс переносится, сессия не рвётся. Пропал — активным становится первый
  сервер подписки, и при подключении клиент переподключается.
- Ошибка обновления пишется в `Subscription.LastError`, `UpdatedAt` не
  меняется (это время последнего *успешного* обновления).
- Интервал провайдера (`profile-update-interval`) сохраняется, но не
  ограничивает обновления: подписка опрашивается при каждом старте,
  подключении и раз в 30 мин. Пропускается только обновлённая менее минуты
  назад (`subMinAge`), чтобы цепочка «подключение → обновление →
  переподключение» не дёргала панель дважды.
- Тот же URL второй раз не добавляется.
- Удаление подписки с активным сервером при подключении запрещено.
- Заголовки провайдера: `support-url` и `profile-web-page-url` (кнопки
  «Поддержка»/«Кабинет»; `safeLink` пропускает только https/http/tg),
  `announce` (как `profile-title`, `base64:` поддерживается, ≤200 символов).
  На главном — объявление и предупреждение об окончании (≤3 дн. или ≥90%
  трафика), скрываемое на сутки (`kub.subWarnSeen.<id>`).
- Подписка с ≥2 серверами при добавлении включает режим «Авто» — см.
  [auto-balancer.md](auto-balancer.md).

## Безопасность

URL содержит токен доступа: в лог, ошибки и DTO попадает только хост
(`subHost`); `SubscriptionDTO` URL не несёт.

## Не сделано

- Форматы Clash YAML / sing-box JSON.
- Протоколы кроме VLESS и Hysteria2 (см. [hysteria2.md](hysteria2.md)).
- Авто-выбор сервера (балансер xray: observatory + leastPing) — отдельный план.
