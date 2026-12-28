import "./style.css";
import {
  AddRelay,
  AddServer,
  AutoStatus,
  ChangeTelegramPort,
  CheckHealth,
  CheckRelay,
  CheckUpdate,
  Connect,
  CopyTelegramLink,
  Disconnect,
  DownloadAndInstall,
  ForgetRelay,
  GetState,
  HideToTray,
  Logs,
  OpenTelegram,
  Ping,
  Presets,
  QuitApp,
  RelaunchElevated,
  RelayFingerprint,
  Relays,
  RemoveRelay,
  RemoveServer,
  RemoveSubscription,
  RetargetRelay,
  SetActiveServer,
  SetAppMode,
  SetAuto,
  SetRelayPorts,
  Traffic,
  UpdateProfile,
  UpdateSettings,
  UseTelegram,
} from "../wailsjs/go/main/App";
import { BrowserOpenURL, ClipboardGetText, EventsOn } from "../wailsjs/runtime";

type Profile = {
  full: boolean;
  telegram: boolean;
  forceRUDirect: boolean;
  customProxyDomains: string[];
  customProxyIPs: string[];
  proxyPresets: string[];
  customDirectDomains: string[];
  customDirectIPs: string[];
};

type Settings = {
  mode: string;
  autoConnect: boolean;
  autoStart: boolean;
  killSwitch: boolean;
  mux: boolean;
  logLevel: string;
};

type Server = { name: string; host: string; port: number; security: string; network: string; subId: string; protocol: string; obfs: boolean };
type Subscription = {
  id: string;
  name: string;
  host: string;
  lastError: string;
  updatedAt: number;
  skipped: number;
  upload: number;
  download: number;
  total: number;
  expire: number;
  supportUrl: string;
  webPageUrl: string;
  announce: string;
};
type Caps = {
  os: string;
  version: string;
  tunSupported: boolean;
  killSwitchSupported: boolean;
  elevated: boolean;
  autostartSupported: boolean;
};
type State = {
  servers: Server[];
  subscriptions: Subscription[];
  activeServer: number;
  activeAuto: string;
  profile: Profile;
  settings: Settings;
  appMode: string;
  telegram: { connected: boolean; wasConnected: boolean; portBusy: boolean; port: number };
  conn: string;
  lastError: string;
  health: { state: "" | "checking" | "ok" | "fail"; delayMs: number };
  caps: Caps;
};
type Preset = { key: string; title: string };

const $ = <T extends HTMLElement = HTMLElement>(id: string) => document.getElementById(id) as T;
const cloneSettings = (s: Settings): Settings => ({ ...s });
const cloneProfile = (p: Profile): Profile => ({
  ...p,
  customProxyDomains: [...(p.customProxyDomains ?? [])],
  customProxyIPs: [...(p.customProxyIPs ?? [])],
  proxyPresets: [...(p.proxyPresets ?? [])],
  customDirectDomains: [...(p.customDirectDomains ?? [])],
  customDirectIPs: [...(p.customDirectIPs ?? [])],
});

function normalizeState(raw: State): State {
  raw.servers ??= [];
  raw.profile.customProxyDomains ??= [];
  raw.profile.customProxyIPs ??= [];
  raw.profile.proxyPresets ??= [];
  raw.profile.customDirectDomains ??= [];
  raw.profile.customDirectIPs ??= [];
  return raw;
}

function errorText(error: unknown): string {
  const text = error instanceof Error ? error.message : String(error ?? "Неизвестная ошибка");
  return text.replace(/^(?:Error:\s*)+/i, "");
}

const errorTimers = new WeakMap<HTMLElement, number>();
function setError(el: HTMLElement, text: string, timeout = 6500) {
  const previous = errorTimers.get(el);
  if (previous) window.clearTimeout(previous);
  if (el.textContent === text && el.classList.contains("show")) return;
  el.textContent = text;
  el.classList.toggle("show", Boolean(text));
  if (text && timeout > 0) {
    const timer = window.setTimeout(() => el.classList.remove("show"), timeout);
    errorTimers.set(el, timer);
  }
}

let transientGlobalError = "";
let transientGlobalErrorTimer = 0;
let dismissedBackendError = "";
function showGlobalError(text: string, timeout = 6500) {
  window.clearTimeout(transientGlobalErrorTimer);
  transientGlobalError = text;
  setError($("error-line"), text, 0);
  if (timeout > 0) {
    transientGlobalErrorTimer = window.setTimeout(() => {
      if (transientGlobalError !== text) return;
      transientGlobalError = "";
      if (!current?.lastError) setError($("error-line"), "");
    }, timeout);
  }
}

const STATUS: Record<string, string> = {
  connected: "Подключено",
  connecting: "Подключение…",
  disconnecting: "Отключение…",
  disconnected: "Не подключено",
  error: "Ошибка подключения",
};

const STATUS_DESCRIPTION: Record<string, string> = {
  connected: "Соединение активно, правила маршрутизации применены",
  connecting: "Запускаем защищённый туннель",
  disconnecting: "Безопасно завершаем текущую сессию",
  disconnected: "Нажмите кнопку, чтобы включить защиту",
  error: "Проверьте сообщение ниже и повторите подключение",
};

let current: State | null = null;
let backendState: State | null = null;
let stateEventVersion = 0;
let connectionActionPending = false;

function setTab(name: string, focus = false) {
  const tabs = Array.from(document.querySelectorAll<HTMLButtonElement>(".tab"));
  tabs.forEach((button) => {
    const active = button.dataset.tab === name;
    button.classList.toggle("active", active);
    button.setAttribute("aria-selected", String(active));
    button.tabIndex = active ? 0 : -1;
    if (active && focus) button.focus();
  });
  document.querySelectorAll<HTMLElement>(".tab-panel").forEach((panel) => {
    const active = panel.id === `tab-${name}`;
    panel.classList.toggle("hidden", !active);
    panel.hidden = !active;
  });
}

function connectionHint(mode: string): string {
  return mode === "tun"
    ? "Защищает трафик всех приложений. Нужны права администратора."
    : "Использует системный прокси и не требует прав администратора.";
}

function routingHint(full: boolean): string {
  return full
    ? "Весь трафик идёт через VPN, кроме заданных исключений."
    : "Через VPN идут только выбранные сервисы и адреса.";
}

function setListArea(id: string, ...lists: (string[] | null | undefined)[]) {
  const el = $<HTMLTextAreaElement>(id);
  // A rejected edit stays on screen until it is corrected.
  if (document.activeElement === el || el.dataset.rejected) return;
  el.value = lists.flatMap((list) => list ?? []).join("\n");
}

const telegramMode = (state: State) => state.appMode === "telegram";

let onboardingShown = false;
function maybeShowOnboarding(state: State) {
  if (state.servers.length !== 0 || onboardingShown || telegramMode(state)) return;
  onboardingShown = true;
  // First run: add right on the home screen (quick-add form), no trip to Settings.
  $<HTMLInputElement>("quick-input").focus();
}

// --- Clipboard offer -------------------------------------------------------
// When the window gains focus and the clipboard holds a share link or a
// subscription URL that isn't added yet, offer to add it in one click.

type ClipCandidate = { link: string; title: string; detail: string };

const CLIP_SEEN_KEY = "kub.clipSeen";
let clipCandidate: ClipCandidate | null = null;

// Only a hash is stored: the link itself may carry a subscription token.
function clipHash(text: string): string {
  let h = 0x811c9dc5; // FNV-1a 32
  for (let i = 0; i < text.length; i++) h = Math.imul(h ^ text.charCodeAt(i), 0x01000193);
  return (h >>> 0).toString(16);
}

function clipSeen(): string[] {
  try { return JSON.parse(localStorage.getItem(CLIP_SEEN_KEY) || "[]"); } catch { return []; }
}

function markClipSeen(link: string) {
  const seen = [...clipSeen().filter((h) => h !== clipHash(link)), clipHash(link)].slice(-50);
  localStorage.setItem(CLIP_SEEN_KEY, JSON.stringify(seen));
}

function parseClip(text: string, state: State): ClipCandidate | null {
  const link = text.trim();
  if (!link || /\s/.test(link) || link.length > 4096) return null;
  if (clipSeen().includes(clipHash(link))) return null;
  // hysteria2 links may carry a port range ("host:20000-30000"), which URL()
  // rejects, so they are recognised by scheme and host alone.
  const hy2 = /^(?:hysteria2|hy2):\/\/[^@]+@(\[[^\]]+\]|[^:/?#]+)(?::([\d,-]+))?[^#]*(?:#(.*))?$/i.exec(link);
  if (hy2) {
    const host = hy2[1].replace(/^\[|\]$/g, "");
    if (state.servers.some((s) => s.host === host)) return null;
    let name = hy2[3] ?? "";
    try { name = decodeURIComponent(name); } catch { /* keep raw */ }
    return { link, title: "В буфере ссылка на сервер — добавить?", detail: [name, `${host}:${hy2[2] ?? "443"}`, "Hysteria2"].filter(Boolean).join(" · ") };
  }
  let url: URL;
  try { url = new URL(link); } catch { return null; }
  if (url.protocol === "vless:") {
    const port = Number(url.port) || 443;
    if (state.servers.some((s) => s.host === url.hostname && s.port === port)) return null;
    const name = decodeURIComponent(url.hash.slice(1));
    return { link, title: "В буфере ссылка на сервер — добавить?", detail: [name, `${url.hostname}:${port}`].filter(Boolean).join(" · ") };
  }
  // ponytail: "sub" in the URL is a heuristic (Marzban/3x-ui use /sub/…); a
  // panel on a custom path won't be offered — it can still be pasted by hand.
  if ((url.protocol === "https:" || url.protocol === "http:") && /sub/i.test(url.hostname + url.pathname)) {
    if ((state.subscriptions ?? []).some((s) => s.host === url.hostname)) return null;
    return { link, title: "В буфере подписка — добавить?", detail: `${url.hostname} · ссылка скрыта, в ней ваш токен` };
  }
  return null;
}

function renderClipBanner() {
  $("clip-banner").classList.toggle("hidden", !clipCandidate);
  if (!clipCandidate) return;
  $("clip-title").textContent = clipCandidate.title;
  const detail = $("clip-detail");
  detail.textContent = clipCandidate.detail;
  detail.classList.remove("is-error");
}

async function checkClipboard() {
  if (!current) return;
  let text = "";
  try { text = await ClipboardGetText(); } catch { return; }
  clipCandidate = current ? parseClip(text, current) : null;
  renderClipBanner();
}

const pingResults = new Map<string, { text: string; className: string; ms?: number }>();
const pingElements = new Map<string, HTMLElement>();

function serverSignature(server: Server): string {
  return `${server.name}\u0000${server.host}\u0000${server.port}\u0000${server.security}\u0000${server.network}`;
}

function serverKey(servers: Server[], index: number): string {
  const signature = serverSignature(servers[index]);
  const occurrence = servers.slice(0, index).filter((server) => serverSignature(server) === signature).length;
  return `${signature}\u0000${occurrence}`;
}

// countryCode reads a flag emoji in the name ("🇳🇱 Amsterdam" → "NL").
// Shown as letters: WebView2 on Windows has no flag glyphs.
function countryCode(name: string): string {
  const m = name.match(/[\u{1F1E6}-\u{1F1FF}]{2}/u);
  if (!m) return "";
  return Array.from(m[0], (c) => String.fromCharCode(c.codePointAt(0)! - 0x1f1e6 + 65)).join("");
}

function serverInitial(server: Server): string {
  const name = server.name || server.host || "S";
  return countryCode(name) || (Array.from(name.trim())[0] ?? "S").toUpperCase();
}

// pingServer pings one server and updates the cached + mounted result.
async function pingServer(index: number, key: string) {
  const show = (text: string, className: string, ms?: number) => {
    pingResults.set(key, { text, className, ms });
    const mounted = pingElements.get(key);
    if (mounted) {
      mounted.textContent = text;
      mounted.className = `ping-result ${className}`;
    }
  };
  show("…", "");
  try {
    const response = await Ping(index);
    if (!response.ok) return show(response.error || "ошибка", "ping-slow");
    const ms = response.latencyMs;
    // Hysteria2 is measured as a full HTTP request through the server, not a
    // TCP connect: it reads higher than a VLESS ping on the same route.
    const hy2 = current?.servers[index]?.protocol === "hysteria2";
    show(`${ms} мс${hy2 ? " (HTTP)" : ""}`, ms < 150 ? "ping-fast" : ms <= 400 ? "ping-mid" : "ping-slow", ms);
  } catch {
    show("ошибка", "ping-slow");
  }
}

// pingAll pings the given servers, at most 4 at a time, then re-renders so
// the group is sorted by latency.
// groupOrder freezes a subscription group's display order (server keys)
// after "Пинг всех", so later renders or single pings don't reshuffle rows
// under the cursor.
const groupOrder = new Map<string, string[]>();

async function pingAll(subId: string, indices: number[]) {
  if (!current) return;
  const servers = current.servers;
  const queue = indices.map((i) => ({ i, key: serverKey(servers, i) }));
  const worker = async () => {
    for (let job = queue.shift(); job; job = queue.shift()) await pingServer(job.i, job.key);
  };
  await Promise.all([worker(), worker(), worker(), worker()]);
  groupOrder.set(subId, byLatency(servers, indices).map((i) => serverKey(servers, i)));
  if (current) renderServerList(current);
}

// orderedGroup applies the frozen order; servers not in it keep list order
// after the sorted ones.
function orderedGroup(state: State, subId: string, indices: number[]): number[] {
  const order = groupOrder.get(subId);
  if (!order) return indices;
  const pos = (i: number) => {
    const p = order.indexOf(serverKey(state.servers, i));
    return p < 0 ? order.length : p;
  };
  return indices.map((i, n) => ({ i, n, p: pos(i) })).sort((a, b) => a.p - b.p || a.n - b.n).map((x) => x.i);
}

// byLatency orders a group: answered by latency, then failed, then unchecked
// (original order kept within each).
function byLatency(servers: Server[], indices: number[]): number[] {
  const rank = (i: number) => {
    const r = pingResults.get(serverKey(servers, i));
    return r?.ms !== undefined ? r.ms : r && r.text !== "…" ? 1e9 : 2e9;
  };
  return indices.map((i, pos) => ({ i, pos, r: rank(i) })).sort((a, b) => a.r - b.r || a.pos - b.pos).map((x) => x.i);
}

function renderServerList(state: State) {
  const list = $("server-list");
  list.replaceChildren();
  pingElements.clear();
  if (state.servers.length === 0) {
    const empty = document.createElement("li");
    empty.className = "server-empty";
    empty.textContent = "Серверов пока нет — вставьте VLESS-ссылку или URL подписки выше";
    list.append(empty);
    return;
  }

  const appendServer = (server: Server, index: number) => {
    const key = serverKey(state.servers, index);
    const item = document.createElement("li");
    item.className = `server-item${index === state.activeServer && !state.activeAuto ? " active" : ""}`;

    const info = document.createElement("div");
    info.className = "server-info";
    const avatar = document.createElement("span");
    avatar.className = "server-avatar";
    avatar.textContent = serverInitial(server);
    const copy = document.createElement("span");
    copy.className = "server-copy";
    const title = document.createElement("strong");
    title.textContent = server.name || "Без названия";
    const address = document.createElement("small");
    const transport = server.protocol === "hysteria2"
      ? `HY2${server.obfs ? " · OBFS" : ""}`
      : `${server.security.toUpperCase()} / ${server.network.toUpperCase()}`;
    address.textContent = `${server.host}:${server.port} · ${transport}`;
    copy.append(title, address);
    info.append(avatar, copy);

    const result = document.createElement("span");
    const cachedPing = pingResults.get(key);
    result.className = `ping-result ${cachedPing?.className ?? ""}`;
    result.textContent = cachedPing?.text ?? "";
    result.setAttribute("aria-live", "polite");
    pingElements.set(key, result);

    const actions = document.createElement("div");
    actions.className = "server-actions";
    let select: HTMLElement;
    if (state.activeAuto && server.subId === state.activeAuto) {
      select = document.createElement("span");
      select.className = "auto-dot";
      select.dataset.autoIndex = String(index);
      select.title = "не проверен";
    } else if (index === state.activeServer) {
      select = document.createElement("span");
      select.className = "server-active-label";
      select.textContent = "Выбран";
    } else {
      const selectButton = document.createElement("button");
      selectButton.type = "button";
      selectButton.className = "button server-action";
      selectButton.textContent = "Выбрать";
      selectButton.addEventListener("click", () => void withBusy(selectButton, async () => {
        try {
          await SetActiveServer(index);
        } catch (error) {
          showGlobalError(`Не удалось выбрать сервер: ${errorText(error)}`);
        }
      }));
      select = selectButton;
    }

    const ping = document.createElement("button");
    ping.type = "button";
    ping.className = "button server-action";
    ping.textContent = "Пинг";
    ping.addEventListener("click", () => void withBusy(ping, () => pingServer(index, key)));

    const remove = document.createElement("button");
    remove.type = "button";
    remove.className = "button server-action";
    remove.textContent = "Удалить";
    let removeArmed = false;
    let removeTimer = 0;
    remove.addEventListener("click", () => {
      if (!removeArmed) {
        removeArmed = true;
        remove.textContent = "Точно?";
        remove.classList.add("danger-confirm");
        removeTimer = window.setTimeout(() => {
          removeArmed = false;
          remove.textContent = "Удалить";
          remove.classList.remove("danger-confirm");
        }, 3500);
        return;
      }
      window.clearTimeout(removeTimer);
      void withBusy(remove, async () => {
        try {
          await RemoveServer(index);
          pingResults.delete(key);
        } catch (error) {
          removeArmed = false;
          remove.textContent = "Удалить";
          remove.classList.remove("danger-confirm");
          showGlobalError(`Не удалось удалить сервер: ${errorText(error)}`);
        }
      });
    });

    // Subscription servers come back on the next refresh, so no per-server delete.
    actions.append(select, ping, ...(server.subId ? [] : [remove]));
    item.append(info, result, actions);
    list.append(item);
  };

  state.servers.forEach((server, index) => { if (!server.subId) appendServer(server, index); });
  for (const sub of state.subscriptions ?? []) {
    list.append(subscriptionHeader(sub, state.servers.filter((s) => s.subId === sub.id).length, state.activeAuto === sub.id));
    const group = state.servers.flatMap((server, index) => (server.subId === sub.id ? [index] : []));
    for (const index of orderedGroup(state, sub.id, group)) appendServer(state.servers[index], index);
  }
}

const GB = 1024 ** 3;

function formatGB(bytes: number): string {
  return (bytes / GB).toLocaleString("ru-RU", { maximumFractionDigits: 1 });
}

function formatDate(unix: number, withTime: boolean): string {
  const d = new Date(unix * 1000);
  return withTime
    ? d.toLocaleString("ru-RU", { day: "2-digit", month: "2-digit", hour: "2-digit", minute: "2-digit" })
    : d.toLocaleDateString("ru-RU");
}

function subscriptionHeader(sub: Subscription, count: number, autoOn: boolean): HTMLLIElement {
  const item = document.createElement("li");
  item.className = `sub-header${sub.lastError ? " has-error" : ""}`;

  const top = document.createElement("div");
  top.className = "sub-top";
  const copy = document.createElement("span");
  copy.className = "server-copy";
  const title = document.createElement("strong");
  title.textContent = sub.name || sub.host;
  const meta = document.createElement("small");
  const parts = [sub.host, `обновлено ${formatDate(sub.updatedAt, true)}`, `серверов: ${count}`];
  if (sub.skipped > 0) parts.push(`пропущено: ${sub.skipped} (не поддерживаются)`);
  meta.textContent = parts.join(" · ");
  copy.append(title, meta);
  if (sub.announce) {
    const announce = document.createElement("small");
    announce.className = "sub-announce";
    announce.textContent = sub.announce;
    copy.append(announce);
  }

  const actions = document.createElement("div");
  actions.className = "server-actions";
  for (const [label, url] of [["Поддержка", sub.supportUrl], ["Кабинет", sub.webPageUrl]] as const) {
    if (!url) continue;
    const link = document.createElement("button");
    link.type = "button";
    link.className = "button server-action";
    link.textContent = label;
    link.addEventListener("click", () => BrowserOpenURL(url));
    actions.append(link);
  }
  if (count >= 2) {
    const pingAllButton = document.createElement("button");
    pingAllButton.type = "button";
    pingAllButton.className = "button server-action";
    pingAllButton.textContent = "Пинг всех";
    pingAllButton.addEventListener("click", () => void withBusy(pingAllButton, () => {
      const indices = (current?.servers ?? []).flatMap((s, i) => (s.subId === sub.id ? [i] : []));
      return pingAll(sub.id, indices);
    }));
    actions.append(pingAllButton);
    const auto = document.createElement("button");
    auto.type = "button";
    auto.className = `button server-action${autoOn ? " auto-on" : ""}`;
    auto.textContent = "Авто";
    auto.title = autoOn ? "Выключить автовыбор" : "Автоматически выбирать рабочий сервер";
    auto.setAttribute("aria-pressed", String(autoOn));
    auto.addEventListener("click", () => void withBusy(auto, async () => {
      try { await SetAuto(autoOn ? "" : sub.id); } catch (error) { showGlobalError(`Авто: ${errorText(error)}`); }
    }));
    actions.append(auto);
  }
  const remove = document.createElement("button");
  remove.type = "button";
  remove.className = "button server-action";
  remove.textContent = "Удалить";
  let armed = false;
  let timer = 0;
  const disarm = () => { armed = false; remove.textContent = "Удалить"; remove.classList.remove("danger-confirm"); };
  remove.addEventListener("click", () => {
    if (!armed) {
      armed = true;
      remove.textContent = "Точно?";
      remove.classList.add("danger-confirm");
      timer = window.setTimeout(disarm, 3500);
      return;
    }
    window.clearTimeout(timer);
    void withBusy(remove, async () => {
      try {
        await RemoveSubscription(sub.id);
      } catch (error) {
        disarm();
        showGlobalError(`Не удалось удалить подписку: ${errorText(error)}`);
      }
    });
  });
  actions.append(remove);
  top.append(copy, actions);
  item.append(top);

  const stats = document.createElement("div");
  stats.className = "sub-stats";
  if (sub.total > 0) {
    const used = sub.upload + sub.download;
    const traffic = document.createElement("span");
    traffic.className = `sub-stat${used / sub.total >= 0.9 ? " warn" : ""}`;
    traffic.textContent = `Трафик: ${formatGB(used)} из ${formatGB(sub.total)} ГБ`;
    const bar = document.createElement("span");
    bar.className = "sub-bar";
    const fill = document.createElement("span");
    fill.style.width = `${Math.min(100, (used / sub.total) * 100)}%`;
    bar.append(fill);
    traffic.append(bar);
    stats.append(traffic);
  }
  if (sub.expire > 0) {
    const daysLeft = Math.floor((sub.expire * 1000 - Date.now()) / 86_400_000);
    const expire = document.createElement("span");
    expire.className = `sub-stat${daysLeft < 3 ? " danger" : ""}`;
    expire.textContent = daysLeft < 0
      ? `Истекла ${formatDate(sub.expire, false)}`
      : `Действует до ${formatDate(sub.expire, false)} · дней: ${daysLeft}`;
    stats.append(expire);
  }
  if (stats.childElementCount > 0) item.append(stats);

  if (sub.lastError) {
    const error = document.createElement("p");
    error.className = "sub-error";
    error.textContent = `Не удалось обновить: ${sub.lastError}. Используется последний полученный список.`;
    item.append(error);
  }
  return item;
}

type AutoStatusView = { active: boolean; current: number; servers: { index: number; alive: boolean; delayMs: number; checked: boolean }[] };
let autoStatus: AutoStatusView | null = null;
let autoTimer = 0;

// Polls the balancer's health checks while an auto session is live.
function syncAutoPoll(state: State) {
  const want = !!state.activeAuto && state.conn === "connected" && !telegramMode(state);
  if (!want) {
    window.clearInterval(autoTimer);
    autoTimer = 0;
    autoStatus = null;
    return;
  }
  renderAutoStatus();
  if (autoTimer) return;
  const poll = async () => {
    try { autoStatus = await AutoStatus(); } catch { autoStatus = null; }
    renderAutoStatus();
  };
  autoTimer = window.setInterval(() => void poll(), 5000);
  void poll();
}

let trafficTimer = 0;
let trafficGen = 0;
let lastTraffic: { at: number; up: number; down: number } | null = null;

function formatBytes(n: number): string {
  const units = ["Б", "КБ", "МБ", "ГБ", "ТБ"];
  let i = 0;
  while (n >= 1024 && i < units.length - 1) { n /= 1024; i++; }
  return `${n.toLocaleString("ru-RU", { maximumFractionDigits: i >= 2 ? 1 : 0 })} ${units[i]}`;
}

function formatDuration(ms: number): string {
  const s = Math.max(0, Math.floor(ms / 1000));
  const pad = (v: number) => String(v).padStart(2, "0");
  return `${pad(Math.floor(s / 3600))}:${pad(Math.floor(s / 60) % 60)}:${pad(s % 60)}`;
}

// Polls VPN traffic once a second while connected: speed from the delta.
function syncTrafficPoll(state: State) {
  const line = $("traffic-line");
  if (state.conn !== "connected" || telegramMode(state)) {
    window.clearInterval(trafficTimer);
    trafficTimer = 0;
    trafficGen++;
    lastTraffic = null;
    line.classList.add("hidden");
    return;
  }
  if (trafficTimer) return;
  const gen = ++trafficGen;
  const poll = async () => {
    let tr;
    try { tr = await Traffic(); } catch { return; }
    if (gen !== trafficGen || !tr.startedAt) return;
    const now = Date.now();
    const prev = lastTraffic;
    lastTraffic = { at: now, up: tr.up, down: tr.down };
    const dt = prev ? (now - prev.at) / 1000 : 0;
    const speed = (cur: number, old: number | undefined) => (dt > 0 && old !== undefined ? Math.max(0, cur - old) / dt : 0);
    line.textContent = `↓ ${formatBytes(speed(tr.down, prev?.down))}/с · ↑ ${formatBytes(speed(tr.up, prev?.up))}/с · ${formatBytes(tr.up + tr.down)} · ${formatDuration(now - tr.startedAt)}`;
    line.classList.remove("hidden");
  };
  trafficTimer = window.setInterval(() => void poll(), 1000);
  void poll();
}

function renderAutoStatus() {
  if (!current || !current.activeAuto || current.conn !== "connected" || telegramMode(current)) return;
  // The phase can end with an auto-status poll alone (no state event).
  const power = $("power-btn");
  if (!verifying(current) && power.classList.contains("connecting")) {
    power.className = "power connected";
    $("status-text").textContent = STATUS.connected;
    $("status-badge").className = `status-badge connected${current.health?.state === "fail" ? " degraded" : ""}`;
    $("status-badge-text").textContent = STATUS.connected;
  }
  renderPhase(current);
  const st = autoStatus;
  const cur = st && st.current >= 0 ? st.servers.find((s) => s.index === st.current) : undefined;
  const srv = cur ? current.servers[cur.index] : undefined;
  // Without balancer data, a health verdict (render() wrote it) says more.
  if (current.health?.state !== "fail" && (srv || current.health?.state !== "ok")) {
    $("status-description").textContent = srv && cur
      ? `Авто · сейчас через ${srv.name || srv.host} · ${cur.alive ? `${cur.delayMs} мс` : "не отвечает"}`
      : "Авто · проверяем серверы…";
  }
  document.querySelectorAll<HTMLElement>(".auto-dot").forEach((dot) => {
    const info = st?.servers.find((s) => s.index === Number(dot.dataset.autoIndex));
    const state = !info?.checked ? "unknown" : info.alive ? "alive" : "dead";
    dot.className = `auto-dot ${state}`;
    const here = st?.current === Number(dot.dataset.autoIndex);
    dot.textContent = here ? "трафик идёт здесь" : "";
    dot.title = state === "alive" ? `работает · ${info!.delayMs} мс` : state === "dead" ? "нет ответа" : "не проверен";
  });
}

// activeSubscription is the subscription the session uses (auto or the
// selected server's), if any.
function activeSubscription(state: State): Subscription | undefined {
  const id = state.activeAuto || state.servers[state.activeServer]?.subId;
  return id ? (state.subscriptions ?? []).find((s) => s.id === id) : undefined;
}

// subWarning is the home-screen warning for a subscription running out.
function subWarning(sub: Subscription, nowMs: number): string {
  const name = `Подписка «${sub.name || sub.host}»`;
  if (sub.expire > 0) {
    const days = Math.ceil((sub.expire * 1000 - nowMs) / 86_400_000);
    if (days <= 0) return `${name} истекла`;
    if (days <= 3) return `${name} закончится через ${days} дн.`;
  }
  if (sub.total > 0 && (sub.upload + sub.download) / sub.total >= 0.9) {
    const left = Math.max(0, sub.total - sub.upload - sub.download);
    return `${name}: осталось ${formatGB(left)} ГБ`;
  }
  return "";
}

const todayKey = () => new Date().toISOString().slice(0, 10);

function renderSubWarning(state: State) {
  const sub = activeSubscription(state);
  const text = sub ? subWarning(sub, Date.now()) : "";
  const seen = sub && localStorage.getItem(`kub.subWarnSeen.${sub.id}`) === todayKey();
  $("sub-warning").classList.toggle("hidden", !text || !!seen);
  $("sub-warning-text").textContent = text;
  $("sub-renew").classList.toggle("hidden", !sub?.webPageUrl);
}

// verifying: the tunnel is up but not yet proven — the first health check is
// running, or (Авто, when there is no health check) the balancer hasn't
// measured the servers yet. Shown as an in-between "connecting" phase
// instead of a premature "Подключено". A health verdict (ok/fail) always
// ends it, and it never lasts longer than verifyMaxMs, so it can't get stuck
// on a missing auto status (fewer than 2 usable servers, a failed poll).
const verifyMaxMs = 30_000;
let connectedSince = 0;
let lastRenderedConn = "";

function verifying(state: State): boolean {
  if (state.conn !== "connected") return false;
  if (Date.now() - connectedSince > verifyMaxMs) return false;
  const health = state.health?.state ?? "";
  if (health === "checking") return true;
  if (health || !state.activeAuto || telegramMode(state)) return false;
  const st = autoStatus;
  const allChecked = st?.servers.length && st.servers.every((s) => s.checked);
  return !st || (st.current < 0 && !allChecked);
}

function renderPhase(state: State) {
  if (!verifying(state)) return;
  $("power-btn").className = "power connecting"; // stays clickable: disconnect is allowed
  $("status-text").textContent = "Проверяем подключение…";
  $("status-badge").className = "status-badge connecting";
  $("status-badge-text").textContent = "Проверка";
}

function render(state: State) {
  if (state.conn === "connected" && lastRenderedConn !== "connected") {
    connectedSince = Date.now();
    // Re-render when the cap passes, even if no state event arrives.
    window.setTimeout(() => { if (current) render(current); }, verifyMaxMs + 100);
  }
  lastRenderedConn = state.conn;
  const power = $<HTMLButtonElement>("power-btn");
  power.className = `power ${state.conn}`;
  power.disabled = connectionActionPending || state.conn === "connecting" || state.conn === "disconnecting";
  power.setAttribute("aria-label", state.conn === "connected" ? "Отключиться" : "Подключиться");
  $("status-text").textContent = STATUS[state.conn] ?? state.conn;
  $("status-description").textContent = state.servers.length === 0
    ? "Добавьте VLESS-сервер, чтобы начать"
    : STATUS_DESCRIPTION[state.conn] ?? "Состояние соединения изменилось";
  const health = state.conn === "connected" ? state.health?.state ?? "" : "";
  if (health === "checking") $("status-description").textContent = "Проверяем доступ в интернет…";
  if (health === "ok") $("status-description").textContent = `Интернет через VPN работает · ${state.health.delayMs} мс`;
  if (health === "fail") $("status-description").textContent = "Подключено, но сервер не отвечает";
  $("health-help").classList.toggle("hidden", health !== "fail");
  const activeSub = state.servers[state.activeServer]?.subId;
  const canAuto = !state.activeAuto && !!activeSub && state.servers.filter((s) => s.subId === activeSub).length >= 2;
  $("health-hint").textContent = canAuto ? "или включите «Авто» в списке серверов" : "или выберите другой сервер";
  const badge = $("status-badge");
  badge.className = `status-badge ${state.conn}${health === "fail" ? " degraded" : ""}`;
  $("status-badge-text").textContent = STATUS[state.conn] ?? state.conn;
  if (!state.lastError) dismissedBackendError = "";
  if (state.lastError && state.lastError !== dismissedBackendError) setError($("error-line"), state.lastError, state.conn === "error" ? 0 : 6500);
  else if (transientGlobalError) setError($("error-line"), transientGlobalError, 0);
  else setError($("error-line"), "");

  const serverSelect = $<HTMLSelectElement>("server-select");
  serverSelect.replaceChildren();
  if (state.servers.length === 0) {
    serverSelect.append(new Option("Сначала добавьте сервер", "-1"));
    serverSelect.disabled = true;
  } else {
    const option = (server: Server, index: number) =>
      new Option(`${server.name || server.host} — ${server.host}:${server.port}`, String(index));
    state.servers.forEach((server, index) => { if (!server.subId) serverSelect.append(option(server, index)); });
    for (const sub of state.subscriptions ?? []) {
      const group = document.createElement("optgroup");
      group.label = sub.name || sub.host;
      const subServers = state.servers.filter((s) => s.subId === sub.id).length;
      if (subServers >= 2) group.append(new Option(`Авто — ${sub.name || sub.host} (лучший из ${subServers})`, `auto:${sub.id}`));
      state.servers.forEach((server, index) => { if (server.subId === sub.id) group.append(option(server, index)); });
      serverSelect.append(group);
    }
    serverSelect.value = state.activeAuto ? `auto:${state.activeAuto}` : String(state.activeServer);
    serverSelect.disabled = false;
  }

  renderServerList(state);
  const homeSub = activeSubscription(state);
  $("home-announce").textContent = homeSub?.announce ?? "";
  $("home-announce").classList.toggle("hidden", !homeSub?.announce);
  renderSubWarning(state);
  renderPhase(state);
  syncAutoPoll(state);
  syncTrafficPoll(state);
  $<HTMLInputElement>("tg-toggle").checked = state.profile.telegram;
  $<HTMLInputElement>("ru-toggle").checked = state.profile.forceRUDirect;
  document.querySelectorAll<HTMLInputElement>("#preset-list input[data-preset]").forEach((checkbox) => {
    checkbox.checked = state.profile.proxyPresets.includes(checkbox.value);
  });
  setListArea("proxy-list", state.profile.customProxyDomains, state.profile.customProxyIPs);
  setListArea("direct-list", state.profile.customDirectDomains, state.profile.customDirectIPs);

  const routingSelect = $<HTMLSelectElement>("routing-mode-select");
  routingSelect.value = state.profile.full ? "full" : "whitelist";
  $("whitelist-only").classList.toggle("hidden", state.profile.full);
  $("full-only").classList.toggle("hidden", !state.profile.full);
  $("routing-hint").textContent = routingHint(state.profile.full);

  const modeSelect = $<HTMLSelectElement>("mode-select");
  modeSelect.value = state.settings.mode;
  const tunOption = modeSelect.querySelector<HTMLOptionElement>('option[value="tun"]');
  if (tunOption) {
    tunOption.disabled = !state.caps.tunSupported;
    tunOption.hidden = !state.caps.tunSupported;
  }
  $("connection-hint").textContent = connectionHint(modeSelect.value);
  $<HTMLInputElement>("kill-toggle").checked = state.settings.killSwitch;
  $("kill-row").classList.toggle("hidden", modeSelect.value !== "tun" || !state.caps.killSwitchSupported || state.profile.full);
  $<HTMLInputElement>("mux-toggle").checked = state.settings.mux;
  $<HTMLInputElement>("autostart-toggle").checked = state.settings.autoStart;
  $<HTMLInputElement>("autoconnect-toggle").checked = state.settings.autoConnect;
  $("autostart-row").classList.toggle("hidden", !state.caps.autostartSupported);
  $<HTMLSelectElement>("loglevel-select").value = state.settings.logLevel || "warning";

  $("home-mode").textContent = modeSelect.value === "tun" ? "Весь трафик системы" : "Системный SOCKS5";
  document.querySelectorAll<HTMLButtonElement>("[data-home-mode]").forEach((button) => {
    button.setAttribute("aria-pressed", String(button.dataset.homeMode === modeSelect.value));
    if (button.dataset.homeMode === "tun") button.hidden = !state.caps.tunSupported;
  });
  $("home-routing").textContent = state.profile.full ? "Весь трафик" : "Только выбранное";
  const platform = ({ windows: "Windows", linux: "Linux", darwin: "macOS" } as Record<string, string>)[state.caps.os] ?? state.caps.os;
  $("home-platform").textContent = `${platform}${state.caps.elevated ? " · Admin" : ""}`;
  $("app-version").textContent = state.caps.version ? `Версия ${state.caps.version}` : "";
  document.body.classList.remove("is-loading");
  maybeShowOnboarding(state);
  $("quick-add").classList.toggle("hidden", state.servers.length > 0);
  $("server-pick").classList.toggle("hidden", state.servers.length === 0);
  renderTelegram(state);
}

// renderTelegram has the last word on the home screen: it hides what belongs to
// the VPN in Telegram mode and shows the way over when the VPN fails.
function renderTelegram(state: State) {
  const tg = telegramMode(state);
  const on = state.conn === "connected";
  const failed = on && state.health?.state === "fail";
  const idle = state.conn === "disconnected" || state.conn === "error";
  document.querySelectorAll<HTMLButtonElement>("[data-app-mode]").forEach((button) => {
    const active = (button.dataset.appMode === "telegram") === tg;
    button.setAttribute("aria-pressed", String(active));
    button.disabled = connectionActionPending || !idle;
    button.title = !active && !idle ? "Сначала отключитесь" : "";
  });
  $("tab-home").classList.toggle("telegram-mode", tg);
  $("close-modal-text").textContent = tg
    ? "Telegram работает через приложение, пока оно запущено. Окно можно скрыть."
    : "Можно скрыть окно и оставить защищённое соединение работать в фоне.";
  $("tg-actions").classList.toggle("hidden", !tg || !on);
  $("tg-port").classList.toggle("hidden", !tg || state.conn !== "error" || !state.telegram?.portBusy);
  $("tg-fallback").classList.toggle("hidden", state.appMode !== "vpn" || !(state.conn === "error" || failed));

  let note = "";
  if (state.conn === "disconnected" && state.telegram?.wasConnected) {
    note = "Telegram настроен на KUB Connect. Чтобы он работал без приложения, отключите прокси в настройках Telegram";
  } else if (tg) {
    note = "Остальные программы идут напрямую, без VPN";
  } else if (on && state.telegram?.portBusy) {
    note = `Порт ${state.telegram.port} недоступен, Telegram не подключится`;
  }
  $("tg-note").textContent = note;
  $("tg-note").classList.toggle("hidden", !note);
  if (!tg) return;

  $("health-hint").textContent = "";
  if (state.conn === "disconnected") $("status-description").textContent = "Нажмите кнопку, чтобы Telegram работал без сервера";
  if (state.conn === "error") $("status-description").textContent = STATUS_DESCRIPTION.error;
  if (state.conn === "connecting") $("status-description").textContent = "Запускаем прокси для Telegram";
  if (state.conn === "disconnecting") $("status-description").textContent = "Останавливаем прокси для Telegram";
  if (!on) return;
  const [title, text] = failed
    ? ["Telegram недоступен", "Веб-адреса Telegram недоступны в этой сети"]
    : state.health?.state === "checking"
      ? ["Проверка", "Проверяем доступ к Telegram…"]
      : state.telegram.connected
        ? ["Telegram работает", state.health?.state === "ok" ? `Соединение с Telegram · ${state.health.delayMs} мс` : "Соединение установлено"]
        : ["Осталось подключить Telegram", "Откройте его или нажмите «Открыть в Telegram»"];
  $("status-text").textContent = title;
  $("status-description").textContent = text;
  $("status-badge-text").textContent = failed ? "Недоступно" : state.health?.state === "checking" ? "Проверка" : "Включено";
}

async function refresh() {
  const versionBefore = stateEventVersion;
  try {
    const state = normalizeState(await GetState() as unknown as State);
    if (stateEventVersion === versionBefore) applyBackendState(state);
  } catch (error) {
    document.body.classList.remove("is-loading");
    showGlobalError(`Не удалось загрузить состояние: ${errorText(error)}`, 0);
  }
}

let settingsQueue: Promise<void> = Promise.resolve();
let profileQueue: Promise<void> = Promise.resolve();
let pendingSettings = 0;
let pendingProfiles = 0;
let settingsRevision = 0;
let profileRevision = 0;
let desiredSettings: Settings | null = null;
let desiredProfile: Profile | null = null;
let saveStatusTimer = 0;

function updateSaveStatus() {
  const status = $("settings-save-status");
  window.clearTimeout(saveStatusTimer);
  if (pendingSettings + pendingProfiles > 0) {
    status.textContent = "Сохраняем изменения…";
    status.className = "save-status saving";
    return;
  }
  status.textContent = current?.conn === "connected"
    ? "Сохранено · применится при следующем подключении"
    : "Сохранено";
  status.className = "save-status saved";
  saveStatusTimer = window.setTimeout(() => {
    status.textContent = "";
    status.className = "save-status";
  }, 1800);
}

function commitSettings(next: Settings): Promise<boolean> {
  if (!current) return Promise.resolve(false);
  const revision = ++settingsRevision;
  desiredSettings = cloneSettings(next);
  current.settings = cloneSettings(next);
  render(current);
  pendingSettings++;
  updateSaveStatus();

  let result = false;
  const task = settingsQueue.then(async () => {
    try {
      await UpdateSettings(next);
      if (backendState) backendState.settings = cloneSettings(next);
      result = true;
    } catch (error) {
      showGlobalError(`Не удалось сохранить настройки: ${errorText(error)}`);
    }
  });
  settingsQueue = task.then(() => undefined);
  return task.then(() => {
    pendingSettings--;
    if (revision === settingsRevision) {
      desiredSettings = null;
      if (backendState) current!.settings = cloneSettings(backendState.settings);
      if (current) render(current);
    }
    updateSaveStatus();
    return result;
  });
}

// The error stays while a rejected list is still on screen unsaved.
function clearRoutingError() {
  if (!document.querySelector("textarea[data-rejected]")) setError($("routing-error"), "");
}

function commitProfile(next: Profile): Promise<boolean> {
  if (!current) return Promise.resolve(false);
  const revision = ++profileRevision;
  desiredProfile = cloneProfile(next);
  current.profile = cloneProfile(next);
  render(current);
  pendingProfiles++;
  updateSaveStatus();

  let result = false;
  const task = profileQueue.then(async () => {
    try {
      await UpdateProfile(next);
      if (backendState) backendState.profile = cloneProfile(next);
      result = true;
      clearRoutingError();
    } catch (error) {
      setError($("routing-error"), errorText(error), 0);
    }
  });
  profileQueue = task.then(() => undefined);
  return task.then(() => {
    pendingProfiles--;
    if (revision === profileRevision) {
      desiredProfile = null;
      if (backendState) current!.profile = cloneProfile(backendState.profile);
      if (current) render(current);
    }
    updateSaveStatus();
    return result;
  });
}

function applyBackendState(state: State) {
  backendState = normalizeState(state);
  current = normalizeState({
    ...state,
    servers: [...state.servers],
    settings: desiredSettings ? cloneSettings(desiredSettings) : cloneSettings(state.settings),
    profile: desiredProfile ? cloneProfile(desiredProfile) : cloneProfile(state.profile),
  });
  render(current);
}

async function withBusy(button: HTMLButtonElement, action: () => Promise<void>) {
  if (button.disabled) return;
  button.disabled = true;
  button.classList.add("is-busy");
  try {
    await action();
  } finally {
    if (button.isConnected && button.dataset.keepDisabled !== "true") {
      button.disabled = false;
      button.classList.remove("is-busy");
    }
  }
}

// The initial Logs() snapshot and live EventsOn stream overlap. Buffer live
// lines until the snapshot arrives and remove the common suffix/prefix so the
// same line is not rendered twice.
const MAX_LOG_LINES = 2000;
const logLines: string[] = [];
const bufferedLiveLogs: string[] = [];
let logsReady = false;
let logRenderPending = false;

function trimLogs() {
  if (logLines.length > MAX_LOG_LINES) logLines.splice(0, logLines.length - MAX_LOG_LINES);
}

function renderLogs(forceBottom = false) {
  const view = $("log-view");
  const nearBottom = view.scrollHeight - view.scrollTop - view.clientHeight < 40;
  view.textContent = logLines.length ? `${logLines.join("\n")}\n` : "Здесь появятся события подключения";
  view.classList.toggle("log-empty", logLines.length === 0);
  if (forceBottom || nearBottom) view.scrollTop = view.scrollHeight;
}

function scheduleLogRender() {
  if (logRenderPending) return;
  logRenderPending = true;
  window.requestAnimationFrame(() => {
    logRenderPending = false;
    renderLogs();
  });
}

function receiveLog(line: string) {
  if (!logsReady) {
    bufferedLiveLogs.push(line);
    return;
  }
  logLines.push(line);
  trimLogs();
  scheduleLogRender();
}

async function loadInitialLogs() {
  try {
    const snapshot = await Logs() as string[] ?? [];
    let overlap = Math.min(snapshot.length, bufferedLiveLogs.length);
    while (overlap > 0) {
      const suffix = snapshot.slice(snapshot.length - overlap);
      const prefix = bufferedLiveLogs.slice(0, overlap);
      if (suffix.every((line, index) => line === prefix[index])) break;
      overlap--;
    }
    logLines.push(...snapshot, ...bufferedLiveLogs.slice(overlap));
    trimLogs();
  } catch (error) {
    showGlobalError(`Не удалось загрузить логи: ${errorText(error)}`);
  } finally {
    bufferedLiveLogs.length = 0;
    logsReady = true;
    renderLogs(true);
  }
}

function buildPresetControls(presets: Preset[]) {
  const box = $("preset-list");
  box.querySelectorAll("[data-preset-label]").forEach((node) => node.remove());
  presets.forEach((preset) => {
    const label = document.createElement("label");
    label.className = "preset-chip";
    label.dataset.presetLabel = "1";
    const checkbox = document.createElement("input");
    checkbox.type = "checkbox";
    checkbox.dataset.preset = "1";
    checkbox.value = preset.key;
    const text = document.createElement("span");
    text.textContent = preset.title;
    checkbox.addEventListener("change", () => {
      if (!current) return;
      const next = cloneProfile(current.profile);
      next.proxyPresets = Array.from(document.querySelectorAll<HTMLInputElement>('#preset-list input[data-preset]:checked')).map((item) => item.value);
      void commitProfile(next);
    });
    label.append(checkbox, text);
    box.append(label);
  });
  if (current) render(current);
}

async function loadPresets() {
  try {
    buildPresetControls(await Presets() as unknown as Preset[] ?? []);
  } catch (error) {
    setError($("routing-error"), `Не удалось загрузить пресеты: ${errorText(error)}`, 0);
  }
}

let activeModal: HTMLElement | null = null;
let focusBeforeModal: HTMLElement | null = null;
let elevateForConnect = false;

function openModal(id: string, focusId: string) {
  if (activeModal?.id === "relay-modal") closeRelayModal(false); // e.g. the tray asked for elevation
  if (activeModal && activeModal.id !== id) activeModal.classList.add("hidden");
  focusBeforeModal = document.activeElement as HTMLElement | null;
  activeModal = $(id);
  activeModal.classList.remove("hidden");
  window.setTimeout(() => $<HTMLButtonElement>(focusId).focus(), 0);
}

function hideModal(id: string, restoreFocus = true) {
  $(id).classList.add("hidden");
  if (activeModal?.id === id) activeModal = null;
  if (restoreFocus) focusBeforeModal?.focus();
  focusBeforeModal = null;
}

function openElevation(forConnect: boolean) {
  elevateForConnect = forConnect;
  $<HTMLButtonElement>("elevate-cancel").textContent = forConnect ? "Отмена" : "Остаться в Proxy";
  // Only Windows can raise its own rights; elsewhere the user restarts the app.
  const canRestart = current?.caps.os === "windows";
  $("elevate-restart").classList.toggle("hidden", !canRestart);
  if (!canRestart) {
    $("elevate-modal-title").textContent = "Нужны права root";
    $("elevate-modal-text").textContent = "TUN перехватывает трафик на уровне системы. Закройте приложение и запустите его через sudo или выберите режим Proxy.";
  }
  openModal("elevate-modal", canRestart ? "elevate-restart" : "elevate-cancel");
}

async function closeElevation(revert: boolean) {
  if (revert && current) {
    const next = cloneSettings(current.settings);
    next.mode = "proxy";
    await commitSettings(next);
  }
  hideModal("elevate-modal");
  elevateForConnect = false;
}

// Mirrors backend validation closely enough to split a mixed textarea into
// the domain and IP fields. The backend remains the source of truth.
const looksLikeIP = (value: string) =>
  /^\d{1,3}(\.\d{1,3}){3}(\/\d{1,2})?$/.test(value) ||
  (value.includes(":") && /^[0-9a-fA-F:]+(\/\d{1,3})?$/.test(value));

// --- Relay servers: an administrator section opened by 7 quick clicks on the
// version. Hidden, not protected: the app ships no addresses or keys.

type Relay = { id: string; host: string; domain: string; listenPort: number; target: string; extra: number[] | null };
type RelayCheck = { ssh: boolean; installed: boolean; active: boolean; portOpen: boolean; targetOk: boolean; domainOk: boolean; domainIps: string[] | null; extra: { port: number; open: boolean; targetOk: boolean }[] | null; error: string };
const RELAYS_KEY = "ui.relays";
const DOMAIN_WARNING = "Домен пока не указывает на посредника. После смены DNS обновление может занять время.";
let relays: Relay[] = [];
const relayChecks = new Map<string, RelayCheck | "checking">();
const relayErrors = new Map<string, string>(); // last failed action, until the next one
const relayValue = (id: string) => $<HTMLInputElement>(id).value.trim();

let resolveRelayModal: ((ok: boolean) => void) | null = null;
function closeRelayModal(ok: boolean) {
  hideModal("relay-modal");
  resolveRelayModal?.(ok);
  resolveRelayModal = null;
}
function askRelay(o: { title: string; text: string; ok: string; code?: string; fields?: "target" | "ports" }): Promise<boolean> {
  if (activeModal) return Promise.resolve(false);
  $("relay-modal-title").textContent = o.title;
  $("relay-modal-text").textContent = o.text;
  $("relay-modal-code").textContent = o.code ?? "";
  $("relay-modal-ok").textContent = o.ok;
  $("relay-modal-fields").classList.toggle("hidden", o.fields !== "target");
  $("relay-modal-ports").classList.toggle("hidden", o.fields !== "ports");
  openModal("relay-modal", o.fields === "target" ? "relay-new-ip" : o.fields === "ports" ? "relay-new-ports" : "relay-modal-cancel");
  return new Promise((resolve) => { resolveRelayModal = resolve; });
}

async function loadRelays() {
  try {
    relays = (await Relays()) ?? [];
  } catch (error) {
    setError($("relay-error"), errorText(error), 0);
  }
  renderRelays();
}

async function checkRelay(id: string) {
  if (relayChecks.get(id) === "checking") return;
  relayChecks.set(id, "checking");
  renderRelays();
  try {
    relayChecks.set(id, await CheckRelay(id) as RelayCheck);
  } catch (error) {
    relayChecks.delete(id);
    relayErrors.set(id, errorText(error));
  }
  await loadRelays(); // the check may have read newer settings from the server
}

async function relayAction(id: string, action: () => Promise<void>) {
  relayErrors.delete(id);
  try {
    await action();
  } catch (error) {
    relayErrors.set(id, errorText(error));
  }
  await loadRelays();
}

function renderRelays() {
  $("relay-list").replaceChildren(...relays.map((relay) => {
    const check = relayChecks.get(relay.id);
    const done = check && check !== "checking" ? check : undefined;
    const item = document.createElement("li");
    item.className = "relay-item";
    const row = (tag: "strong" | "span", left: string, right = "", cls = "") => {
      const line = document.createElement("div");
      const a = document.createElement(tag);
      const b = document.createElement("span");
      a.textContent = left;
      b.textContent = right;
      b.className = `relay-state ${cls}`;
      line.append(a, b);
      item.append(line);
    };
    const working = Boolean(done?.ssh && done.active && done.portOpen && done.targetOk);
    row("strong", `Посредник: ${relay.host}`, check === "checking" ? "Проверяем…" : !done ? "" : working ? "● работает" : "● не работает", working ? "ok" : done ? "bad" : "");
    if (relay.domain) {
      const ips = done?.domainIps?.join(", ");
      row("span", `Домен ${relay.domain}${ips ? ` → ${ips}` : ""}`, !done ? "" : done.domainOk ? "✓ совпадает" : ips ? "не совпадает" : "не найден", done?.domainOk ? "ok" : "warn");
    }
    const reached = done?.ssh && done.installed;
    row("span", `Пересылка :${relay.listenPort} → ${relay.target}`, !reached ? "" : done.targetOk ? "✓ доступен" : "недоступен", done?.targetOk ? "ok" : "bad");

    for (const port of relay.extra ?? []) {
      const extra = done?.extra?.find((e) => e.port === port);
      const ok = extra?.open && extra.targetOk;
      row("span", `Дополнительный порт ${port}`, !extra ? "" : ok ? "✓ доступен" : !extra.open ? "закрыт на посреднике" : "зарубежный сервер не отвечает", ok ? "ok" : "warn");
    }

    const problems: string[] = [];
    if (done?.error) problems.push(done.error);
    else if (done && !done.installed) problems.push("Пересылка на сервере не установлена. Укажите зарубежный адрес заново.");
    else if (done && !done.active) problems.push("Служба kub-relay на сервере остановлена. Укажите зарубежный адрес заново, чтобы запустить её.");
    else if (done && !done.portOpen) problems.push(`Пересылка установлена, но порт ${relay.listenPort} закрыт. Откройте его в файрволе сервера и в панели хостера`);
    if (done && relay.domain && !done.domainOk) problems.push(DOMAIN_WARNING);
    const failed = relayErrors.get(relay.id);
    if (failed && failed !== done?.error) problems.push(failed);
    for (const text of problems) {
      const p = document.createElement("p");
      p.textContent = text;
      if (text === DOMAIN_WARNING) p.className = "warn";
      item.append(p);
    }

    const actions = document.createElement("div");
    actions.className = "relay-actions";
    const button = (text: string, run: () => Promise<void>, danger = false) => {
      const b = document.createElement("button");
      b.type = "button";
      b.className = `button button-small${danger ? " button-danger-ghost" : ""}`;
      b.textContent = text;
      b.disabled = check === "checking";
      b.addEventListener("click", () => void withBusy(b, run));
      actions.append(b);
    };
    button("Проверить", async () => { relayErrors.delete(relay.id); await checkRelay(relay.id); });
    button("Сменить зарубежный адрес", async () => {
      $<HTMLInputElement>("relay-new-ip").value = "";
      $<HTMLInputElement>("relay-new-port").value = relay.target.split(":").pop() ?? "443";
      if (!await askRelay({ title: "Сменить зарубежный адрес", text: "Сначала адрес проверяется с посредника. Активные подключения прервутся.", ok: "Сменить", fields: "target" })) return;
      const ip = relayValue("relay-new-ip");
      const port = Number(relayValue("relay-new-port"));
      await relayAction(relay.id, () => RetargetRelay(relay.id, ip, port));
      if (!relayErrors.has(relay.id)) await checkRelay(relay.id);
    });
    button("Дополнительные порты", async () => {
      $<HTMLInputElement>("relay-new-ports").value = (relay.extra ?? []).join(", ");
      if (!await askRelay({
        title: "Дополнительные порты",
        text: "Пересылаются на те же порты зарубежного сервера. Обычно 2096 для подписок и 80 для продления сертификата: он отвечает только во время продления. Порт панели лучше не открывать.",
        ok: "Сохранить",
        fields: "ports",
      })) return;
      const ports = relayValue("relay-new-ports").split(/[\s,;]+/).filter(Boolean).map(Number);
      await relayAction(relay.id, async () => {
        if (!ports.every(Number.isInteger)) throw "Порты указываются числами через запятую";
        await SetRelayPorts(relay.id, ports);
      });
      if (!relayErrors.has(relay.id)) await checkRelay(relay.id);
    });
    button("Удалить", async () => {
      if (!await askRelay({ title: "Удалить посредника?", text: "Пользователи, подключённые через этого посредника, потеряют VPN.", ok: "Удалить" })) return;
      await relayAction(relay.id, () => RemoveRelay(relay.id));
    }, true);
    if ((done && !done.ssh) || failed) {
      button("Забыть", async () => {
        if (!await askRelay({ title: "Забыть посредника?", text: "Запись удалится только в приложении. Пересылка и ключ на сервере останутся.", ok: "Забыть" })) return;
        await relayAction(relay.id, () => ForgetRelay(relay.id));
      }, true);
    }
    item.append(actions);
    return item;
  }));
}

async function addRelay() {
  const error = $("relay-error");
  setError(error, "");
  const password = $<HTMLInputElement>("relay-password");
  const host = relayValue("relay-host");
  const sshPort = Number(relayValue("relay-ssh-port"));
  try {
    const fingerprint = await RelayFingerprint(host, sshPort);
    if (!await askRelay({
      title: "Проверьте сервер",
      text: "Сверьте отпечаток с консолью хостера. Если он не совпадает, не продолжайте.",
      code: fingerprint,
      ok: "Совпадает, установить",
    })) return;
    const request = {
      host, sshPort, fingerprint,
      user: relayValue("relay-user"),
      password: password.value,
      domain: relayValue("relay-domain"),
      listenPort: Number(relayValue("relay-listen")),
      targetIp: relayValue("relay-target"),
      targetPort: Number(relayValue("relay-target-port")),
    };
    password.value = "";
    const known = new Set(relays.map((relay) => relay.id));
    try {
      await AddRelay(request);
    } finally {
      await loadRelays();
    }
    for (const id of ["relay-host", "relay-target", "relay-domain"]) $<HTMLInputElement>(id).value = "";
    for (const relay of relays) if (!known.has(relay.id)) void checkRelay(relay.id);
  } catch (failure) {
    setError(error, errorText(failure), 0);
  }
}

function wireRelays() {
  const section = $<HTMLDetailsElement>("section-relays");
  section.classList.toggle("hidden", localStorage.getItem(RELAYS_KEY) !== "1");
  let clicks = 0;
  let last = 0;
  $("app-version").addEventListener("click", () => {
    const now = Date.now();
    clicks = now - last <= 1000 ? clicks + 1 : 1;
    last = now;
    if (clicks < 7) return;
    clicks = 0;
    localStorage.setItem(RELAYS_KEY, "1");
    section.classList.remove("hidden");
    setTab("settings");
    section.open = true;
    section.scrollIntoView({ block: "start" });
  });
  section.addEventListener("toggle", async () => {
    if (!section.open) return;
    await loadRelays();
    for (const relay of relays) void checkRelay(relay.id);
  });
  $("relay-hide").addEventListener("click", () => {
    localStorage.removeItem(RELAYS_KEY);
    section.open = false;
    section.classList.add("hidden");
  });
  $("relay-form").addEventListener("submit", (event) => {
    event.preventDefault();
    void withBusy($<HTMLButtonElement>("relay-add"), addRelay);
  });
  $("relay-modal-form").addEventListener("submit", (event) => {
    event.preventDefault();
    closeRelayModal(true);
  });
  $("relay-modal-cancel").addEventListener("click", () => closeRelayModal(false));
}

function wire() {
  const advancedToggle = $<HTMLInputElement>("advanced-toggle");
  const advanced = localStorage.getItem("ui.advanced") === "1";
  advancedToggle.checked = advanced;
  $("tab-settings").classList.toggle("simple-mode", !advanced);
  advancedToggle.addEventListener("change", () => {
    localStorage.setItem("ui.advanced", advancedToggle.checked ? "1" : "0");
    $("tab-settings").classList.toggle("simple-mode", !advancedToggle.checked);
  });

  document.addEventListener("click", (event) => {
    const target = event.target as HTMLElement;
    if (target.classList.contains("error-toast") && target.classList.contains("show")) {
      transientGlobalError = "";
      dismissedBackendError = current?.lastError ?? "";
      window.clearTimeout(transientGlobalErrorTimer);
      target.classList.remove("show");
    }
  });

  const tabs = Array.from(document.querySelectorAll<HTMLButtonElement>(".tab"));
  tabs.forEach((tab, index) => {
    tab.addEventListener("click", () => setTab(tab.dataset.tab!));
    tab.addEventListener("keydown", (event) => {
      if (event.key !== "ArrowLeft" && event.key !== "ArrowRight" && event.key !== "Home" && event.key !== "End") return;
      event.preventDefault();
      const nextIndex = event.key === "Home" ? 0
        : event.key === "End" ? tabs.length - 1
        : (index + (event.key === "ArrowRight" ? 1 : -1) + tabs.length) % tabs.length;
      setTab(tabs[nextIndex].dataset.tab!, true);
    });
  });

  $<HTMLButtonElement>("power-btn").addEventListener("click", async () => {
    if (!current) return;
    const tg = telegramMode(current);
    if (current.servers.length === 0 && !tg) {
      setTab("settings");
      $("section-servers").setAttribute("open", "");
      $<HTMLInputElement>("link-input").focus();
      setError($("link-error"), "Сначала добавьте VLESS-сервер", 0);
      return;
    }
    if (connectionActionPending) return;
    if (current.conn === "connected") {
      connectionActionPending = true;
      render(current);
      try {
        await Disconnect();
      } catch (error) {
        showGlobalError(errorText(error));
      } finally {
        connectionActionPending = false;
        if (current) render(current);
      }
    } else if (current.conn === "disconnected" || current.conn === "error") {
      if (!tg && current.settings.mode === "tun" && current.caps.tunSupported && !current.caps.elevated) {
        openElevation(true);
      } else {
        connectionActionPending = true;
        render(current);
        try {
          await Connect();
        } catch (error) {
          showGlobalError(errorText(error));
        } finally {
          connectionActionPending = false;
          if (current) render(current);
        }
      }
    }
  });

  // Everything here changes the connection, so it shares the power button's lock.
  const connectionAction = async (action: () => Promise<void>) => {
    if (!current || connectionActionPending) return;
    connectionActionPending = true;
    render(current);
    try {
      await action();
    } catch (error) {
      showGlobalError(errorText(error));
    } finally {
      connectionActionPending = false;
      if (current) render(current);
    }
  };
  document.querySelectorAll<HTMLButtonElement>("[data-app-mode]").forEach((button) => {
    button.addEventListener("click", () => {
      if (current?.appMode !== button.dataset.appMode) void connectionAction(() => SetAppMode(button.dataset.appMode!));
    });
  });
  $("tg-fallback").addEventListener("click", () => void connectionAction(UseTelegram));
  $("tg-port").addEventListener("click", () => void connectionAction(ChangeTelegramPort));
  $("tg-open").addEventListener("click", () => void OpenTelegram());
  $("tg-copy").addEventListener("click", async () => {
    try {
      await CopyTelegramLink();
      $("tg-copy").textContent = "Скопировано";
      window.setTimeout(() => { $("tg-copy").textContent = "Скопировать ссылку"; }, 1800);
    } catch (error) {
      showGlobalError(errorText(error));
    }
  });

  $("health-retry").addEventListener("click", () => void CheckHealth());
  $("sub-renew").addEventListener("click", () => {
    const url = current && activeSubscription(current)?.webPageUrl;
    if (url) BrowserOpenURL(url);
  });
  $("sub-warning-dismiss").addEventListener("click", () => {
    const sub = current && activeSubscription(current);
    if (sub) localStorage.setItem(`kub.subWarnSeen.${sub.id}`, todayKey());
    if (current) renderSubWarning(current);
  });

  $<HTMLSelectElement>("server-select").addEventListener("change", async (event) => {
    const select = event.currentTarget as HTMLSelectElement;
    const auto = select.value.startsWith("auto:") ? select.value.slice(5) : "";
    const index = Number.parseInt(select.value, 10);
    if (!current || (!auto && index < 0)) return;
    select.disabled = true;
    try {
      if (auto) await SetAuto(auto);
      else await SetActiveServer(index);
    } catch (error) {
      select.value = current.activeAuto ? `auto:${current.activeAuto}` : String(current.activeServer);
      showGlobalError(`Не удалось выбрать сервер: ${errorText(error)}`);
    } finally {
      select.disabled = false;
    }
  });

  window.addEventListener("focus", () => void checkClipboard());
  document.addEventListener("visibilitychange", () => { if (!document.hidden) void checkClipboard(); });

  $<HTMLButtonElement>("clip-add").addEventListener("click", (event) => {
    const button = event.currentTarget as HTMLButtonElement;
    const candidate = clipCandidate;
    if (!candidate) return;
    void withBusy(button, async () => {
      try {
        await AddServer(candidate.link);
        markClipSeen(candidate.link);
        clipCandidate = null;
        renderClipBanner();
      } catch (error) {
        const detail = $("clip-detail");
        detail.textContent = errorText(error);
        detail.classList.add("is-error");
      }
    });
  });
  $<HTMLButtonElement>("clip-dismiss").addEventListener("click", () => {
    if (clipCandidate) markClipSeen(clipCandidate.link);
    clipCandidate = null;
    renderClipBanner();
  });

  $<HTMLFormElement>("quick-add").addEventListener("submit", (event) => {
    event.preventDefault();
    const input = $<HTMLInputElement>("quick-input");
    const link = input.value.trim();
    if (!link) {
      setError($("quick-error"), "Вставьте ссылку vless://, hy2:// или URL подписки", 0);
      input.focus();
      return;
    }
    void withBusy($<HTMLButtonElement>("quick-add-btn"), async () => {
      try {
        await AddServer(link);
        input.value = "";
        setError($("quick-error"), "");
        if (clipCandidate?.link === link) { markClipSeen(link); clipCandidate = null; renderClipBanner(); }
      } catch (error) {
        setError($("quick-error"), errorText(error), 0);
      }
    });
  });
  $<HTMLButtonElement>("quick-paste").addEventListener("click", async () => {
    const input = $<HTMLInputElement>("quick-input");
    try {
      input.value = (await ClipboardGetText()).trim();
    } catch {
      setError($("quick-error"), "Не удалось прочитать буфер обмена — вставьте вручную (Ctrl+V)", 0);
    }
    input.focus();
  });

  $<HTMLFormElement>("add-server-form").addEventListener("submit", (event) => {
    event.preventDefault();
    const input = $<HTMLInputElement>("link-input");
    const button = $<HTMLButtonElement>("add-server-btn");
    const link = input.value.trim();
    if (!link) {
      setError($("link-error"), "Вставьте ссылку vless://, hy2:// или URL подписки", 0);
      input.focus();
      return;
    }
    void withBusy(button, async () => {
      try {
        await AddServer(link);
        input.value = "";
        input.classList.remove("onboard-hint");
        setError($("link-error"), "");
      } catch (error) {
        setError($("link-error"), errorText(error), 0);
      }
    });
  });

  $<HTMLInputElement>("tg-toggle").addEventListener("change", (event) => {
    if (!current) return;
    const next = cloneProfile(current.profile);
    next.telegram = (event.currentTarget as HTMLInputElement).checked;
    void commitProfile(next);
  });
  $<HTMLInputElement>("ru-toggle").addEventListener("change", (event) => {
    if (!current) return;
    const next = cloneProfile(current.profile);
    next.forceRUDirect = (event.currentTarget as HTMLInputElement).checked;
    void commitProfile(next);
  });

  const wireList = (id: string, apply: (profile: Profile, domains: string[], ips: string[]) => void) => {
    const area = $<HTMLTextAreaElement>(id);
    area.addEventListener("change", async () => {
      if (!current) return;
      const text = area.value;
      const lines = text.split("\n").map((line) => line.trim()).filter(Boolean);
      const next = cloneProfile(current.profile);
      apply(next, lines.filter((line) => !looksLikeIP(line)), lines.filter(looksLikeIP));
      area.dataset.rejected = "1"; // hold the text until the backend accepts it
      const saved = await commitProfile(next);
      if (!saved || area.value !== text) return;
      delete area.dataset.rejected;
      clearRoutingError();
      if (current) render(current);
    });
  };
  wireList("proxy-list", (profile, domains, ips) => {
    profile.customProxyDomains = domains;
    profile.customProxyIPs = ips;
  });
  wireList("direct-list", (profile, domains, ips) => {
    profile.customDirectDomains = domains;
    profile.customDirectIPs = ips;
  });

  $<HTMLSelectElement>("routing-mode-select").addEventListener("change", (event) => {
    if (!current) return;
    const next = cloneProfile(current.profile);
    next.full = (event.currentTarget as HTMLSelectElement).value === "full";
    void commitProfile(next);
  });

  $<HTMLSelectElement>("mode-select").addEventListener("change", async (event) => {
    if (!current) return;
    const select = event.currentTarget as HTMLSelectElement;
    const next = cloneSettings(current.settings);
    next.mode = select.value;
    select.disabled = true;
    const saved = await commitSettings(next);
    select.disabled = false;
    if (saved && next.mode === "tun" && current.caps.tunSupported && !current.caps.elevated) openElevation(false);
  });

  // Home-screen capture switch. Settings only take effect on connect, so a live
  // session is restarted to apply it right away. Routing stays in Settings on
  // purpose: the default whitelist (Telegram) is the app's main use case.
  const reconnectIfLive = async () => {
    if (current?.conn !== "connected") return;
    try {
      await Disconnect();
      await Connect();
    } catch (error) {
      showGlobalError(`Не удалось переподключиться: ${errorText(error)}`);
    }
  };
  const lockSwitches = (locked: boolean) => {
    document.querySelectorAll<HTMLButtonElement>("[data-home-mode]").forEach((b) => { b.disabled = locked; });
  };
  document.querySelectorAll<HTMLButtonElement>("[data-home-mode]").forEach((button) => {
    button.addEventListener("click", async () => {
      if (!current || current.settings.mode === button.dataset.homeMode) return;
      const next = cloneSettings(current.settings);
      next.mode = button.dataset.homeMode!;
      lockSwitches(true);
      try {
        if (!(await commitSettings(next))) return;
        if (next.mode === "tun" && current.caps.tunSupported && !current.caps.elevated) {
          openElevation(false); // TUN needs admin; the elevated restart takes over
          return;
        }
        await reconnectIfLive();
      } finally {
        lockSwitches(false);
      }
    });
  });

  const wireSettingCheckbox = (id: string, key: keyof Pick<Settings, "killSwitch" | "mux" | "autoStart" | "autoConnect">) => {
    $<HTMLInputElement>(id).addEventListener("change", (event) => {
      if (!current) return;
      const next = cloneSettings(current.settings);
      next[key] = (event.currentTarget as HTMLInputElement).checked;
      void commitSettings(next);
    });
  };
  wireSettingCheckbox("kill-toggle", "killSwitch");
  wireSettingCheckbox("mux-toggle", "mux");
  wireSettingCheckbox("autostart-toggle", "autoStart");
  wireSettingCheckbox("autoconnect-toggle", "autoConnect");
  $<HTMLSelectElement>("loglevel-select").addEventListener("change", (event) => {
    if (!current) return;
    const next = cloneSettings(current.settings);
    next.logLevel = (event.currentTarget as HTMLSelectElement).value;
    void commitSettings(next);
  });

  $<HTMLButtonElement>("clear-logs-btn").addEventListener("click", () => {
    logLines.length = 0;
    renderLogs();
  });

  $<HTMLButtonElement>("modal-hide").addEventListener("click", () => {
    hideModal("close-modal", false);
    void HideToTray();
  });
  $<HTMLButtonElement>("modal-quit").addEventListener("click", () => void QuitApp());
  $<HTMLButtonElement>("modal-cancel").addEventListener("click", () => hideModal("close-modal"));
  EventsOn("close-requested", () => {
    if (!activeModal) openModal("close-modal", "modal-hide");
  });

  $<HTMLButtonElement>("elevate-cancel").addEventListener("click", () => void closeElevation(!elevateForConnect));
  $<HTMLButtonElement>("elevate-restart").addEventListener("click", () => {
    const restart = $<HTMLButtonElement>("elevate-restart");
    const cancel = $<HTMLButtonElement>("elevate-cancel");
    void withBusy(restart, async () => {
      cancel.disabled = true;
      try {
        // A live session (Proxy → TUN) must come back after the restart.
        await RelaunchElevated(elevateForConnect || current?.conn === "connected");
        restart.textContent = "Перезапуск…";
        restart.dataset.keepDisabled = "true";
      } catch (error) {
        cancel.disabled = false;
        await closeElevation(!elevateForConnect);
        showGlobalError(errorText(error));
      }
    });
  });

  document.querySelectorAll<HTMLElement>(".modal-overlay").forEach((overlay) => {
    overlay.addEventListener("mousedown", (event) => {
      if (event.target !== overlay) return;
      if (overlay.id === "close-modal") hideModal("close-modal");
      else if (overlay.id === "relay-modal") closeRelayModal(false);
      else void closeElevation(!elevateForConnect);
    });
  });
  document.addEventListener("keydown", (event) => {
    if (!activeModal) return;
    if (event.key === "Escape") {
      event.preventDefault();
      if (activeModal.id === "elevate-modal") void closeElevation(!elevateForConnect);
      else if (activeModal.id === "relay-modal") closeRelayModal(false);
      else hideModal(activeModal.id);
      return;
    }
    if (event.key !== "Tab") return;
    const focusable = Array.from(activeModal.querySelectorAll<HTMLElement>('button:not(:disabled), [href], input:not(:disabled), select:not(:disabled), textarea:not(:disabled), [tabindex]:not([tabindex="-1"])'));
    if (focusable.length === 0) return;
    const first = focusable[0];
    const last = focusable[focusable.length - 1];
    if (event.shiftKey && document.activeElement === first) {
      event.preventDefault();
      last.focus();
    } else if (!event.shiftKey && document.activeElement === last) {
      event.preventDefault();
      first.focus();
    }
  });

  wireRelays();

  EventsOn("state", (state: State) => {
    stateEventVersion++;
    applyBackendState(normalizeState(state));
  });
  EventsOn("log", receiveLog);
  // The tray's "Подключить" needs the user: show the prompt or the reason.
  EventsOn("elevation-needed", () => openElevation(true));
  EventsOn("connect-failed", (message: string) => showGlobalError(message));
  EventsOn("update-progress", (progress: { done: number; total: number }) => {
    const percent = progress.total > 0 ? Math.max(0, Math.min(100, Math.round(progress.done / progress.total * 100))) : 0;
    $("update-percent").textContent = `${percent}%`;
    $("update-bar-fill").style.width = `${percent}%`;
    const bar = $("update-progress-wrap").querySelector<HTMLElement>("[role=progressbar]");
    bar?.setAttribute("aria-valuenow", String(percent));
  });
}

let dismissedUpdate = "";
async function checkUpdate() {
  let nextCheckMs = 24 * 60 * 60 * 1000;
  try {
    const info = await CheckUpdate();
    if (!info.available || info.version === dismissedUpdate) return;
    $("update-version").textContent = info.version;
    $<HTMLButtonElement>("update-link").onclick = () => BrowserOpenURL(info.url);
    $<HTMLButtonElement>("update-dismiss").onclick = () => {
      dismissedUpdate = info.version;
      $("update-banner").classList.add("hidden");
    };
    $<HTMLButtonElement>("update-btn").onclick = () => {
      const button = $<HTMLButtonElement>("update-btn");
      void withBusy(button, async () => {
        $("update-text").classList.add("hidden");
        $("update-progress-wrap").classList.remove("hidden");
        try {
          await DownloadAndInstall();
        } catch (error) {
          $("update-progress-wrap").classList.add("hidden");
          $("update-text").classList.remove("hidden");
          showGlobalError(`Обновление не удалось: ${errorText(error)}`);
        }
      });
    };
    $("update-banner").classList.remove("hidden");
  } catch {
    // Update checks are deliberately silent: connectivity should not affect VPN UX.
    nextCheckMs = 15 * 60 * 1000;
  } finally {
    window.setTimeout(() => void checkUpdate(), nextCheckMs);
  }
}

document.addEventListener("DOMContentLoaded", () => {
  wire();
  void Promise.allSettled([refresh().then(checkClipboard), loadInitialLogs(), loadPresets(), checkUpdate()]);
});
