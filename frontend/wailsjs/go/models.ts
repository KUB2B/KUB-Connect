export namespace app {
	
	export class AutoServerDTO {
	    index: number;
	    alive: boolean;
	    delayMs: number;
	    checked: boolean;
	
	    static createFrom(source: any = {}) {
	        return new AutoServerDTO(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.index = source["index"];
	        this.alive = source["alive"];
	        this.delayMs = source["delayMs"];
	        this.checked = source["checked"];
	    }
	}
	export class AutoStatusDTO {
	    active: boolean;
	    current: number;
	    servers: AutoServerDTO[];
	
	    static createFrom(source: any = {}) {
	        return new AutoStatusDTO(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.active = source["active"];
	        this.current = source["current"];
	        this.servers = this.convertValues(source["servers"], AutoServerDTO);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class CapsDTO {
	    os: string;
	    version: string;
	    tunSupported: boolean;
	    killSwitchSupported: boolean;
	    elevated: boolean;
	    autostartSupported: boolean;
	
	    static createFrom(source: any = {}) {
	        return new CapsDTO(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.os = source["os"];
	        this.version = source["version"];
	        this.tunSupported = source["tunSupported"];
	        this.killSwitchSupported = source["killSwitchSupported"];
	        this.elevated = source["elevated"];
	        this.autostartSupported = source["autostartSupported"];
	    }
	}
	export class HealthDTO {
	    state: string;
	    delayMs: number;
	
	    static createFrom(source: any = {}) {
	        return new HealthDTO(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.state = source["state"];
	        this.delayMs = source["delayMs"];
	    }
	}
	export class PingResultDTO {
	    ok: boolean;
	    latencyMs: number;
	    error: string;
	
	    static createFrom(source: any = {}) {
	        return new PingResultDTO(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ok = source["ok"];
	        this.latencyMs = source["latencyMs"];
	        this.error = source["error"];
	    }
	}
	export class PresetDTO {
	    key: string;
	    title: string;
	
	    static createFrom(source: any = {}) {
	        return new PresetDTO(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.key = source["key"];
	        this.title = source["title"];
	    }
	}
	export class ProfileDTO {
	    full: boolean;
	    telegram: boolean;
	    forceRUDirect: boolean;
	    customProxyDomains: string[];
	    customProxyIPs: string[];
	    proxyPresets: string[];
	    customDirectDomains: string[];
	    customDirectIPs: string[];
	
	    static createFrom(source: any = {}) {
	        return new ProfileDTO(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.full = source["full"];
	        this.telegram = source["telegram"];
	        this.forceRUDirect = source["forceRUDirect"];
	        this.customProxyDomains = source["customProxyDomains"];
	        this.customProxyIPs = source["customProxyIPs"];
	        this.proxyPresets = source["proxyPresets"];
	        this.customDirectDomains = source["customDirectDomains"];
	        this.customDirectIPs = source["customDirectIPs"];
	    }
	}
	export class ServerDTO {
	    name: string;
	    host: string;
	    port: number;
	    security: string;
	    network: string;
	    subId: string;
	    protocol: string;
	    obfs: boolean;
	
	    static createFrom(source: any = {}) {
	        return new ServerDTO(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.host = source["host"];
	        this.port = source["port"];
	        this.security = source["security"];
	        this.network = source["network"];
	        this.subId = source["subId"];
	        this.protocol = source["protocol"];
	        this.obfs = source["obfs"];
	    }
	}
	export class SettingsDTO {
	    mode: string;
	    autoConnect: boolean;
	    autoStart: boolean;
	    killSwitch: boolean;
	    mux: boolean;
	    logLevel: string;
	
	    static createFrom(source: any = {}) {
	        return new SettingsDTO(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.mode = source["mode"];
	        this.autoConnect = source["autoConnect"];
	        this.autoStart = source["autoStart"];
	        this.killSwitch = source["killSwitch"];
	        this.mux = source["mux"];
	        this.logLevel = source["logLevel"];
	    }
	}
	export class TelegramDTO {
	    connected: boolean;
	    wasConnected: boolean;
	    portBusy: boolean;
	    port: number;
	
	    static createFrom(source: any = {}) {
	        return new TelegramDTO(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.connected = source["connected"];
	        this.wasConnected = source["wasConnected"];
	        this.portBusy = source["portBusy"];
	        this.port = source["port"];
	    }
	}
	export class SubscriptionDTO {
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
	
	    static createFrom(source: any = {}) {
	        return new SubscriptionDTO(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.host = source["host"];
	        this.lastError = source["lastError"];
	        this.updatedAt = source["updatedAt"];
	        this.skipped = source["skipped"];
	        this.upload = source["upload"];
	        this.download = source["download"];
	        this.total = source["total"];
	        this.expire = source["expire"];
	        this.supportUrl = source["supportUrl"];
	        this.webPageUrl = source["webPageUrl"];
	        this.announce = source["announce"];
	    }
	}
	export class StateDTO {
	    servers: ServerDTO[];
	    subscriptions: SubscriptionDTO[];
	    activeServer: number;
	    activeAuto: string;
	    profile: ProfileDTO;
	    settings: SettingsDTO;
	    appMode: string;
	    telegram: TelegramDTO;
	    conn: string;
	    lastError: string;
	    health: HealthDTO;
	    caps: CapsDTO;
	
	    static createFrom(source: any = {}) {
	        return new StateDTO(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.servers = this.convertValues(source["servers"], ServerDTO);
	        this.subscriptions = this.convertValues(source["subscriptions"], SubscriptionDTO);
	        this.activeServer = source["activeServer"];
	        this.activeAuto = source["activeAuto"];
	        this.profile = this.convertValues(source["profile"], ProfileDTO);
	        this.settings = this.convertValues(source["settings"], SettingsDTO);
	        this.appMode = source["appMode"];
	        this.telegram = this.convertValues(source["telegram"], TelegramDTO);
	        this.conn = source["conn"];
	        this.lastError = source["lastError"];
	        this.health = this.convertValues(source["health"], HealthDTO);
	        this.caps = this.convertValues(source["caps"], CapsDTO);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	
	
	export class TrafficDTO {
	    up: number;
	    down: number;
	    startedAt: number;
	
	    static createFrom(source: any = {}) {
	        return new TrafficDTO(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.up = source["up"];
	        this.down = source["down"];
	        this.startedAt = source["startedAt"];
	    }
	}

}

export namespace main {
	
	export class UpdateInfo {
	    available: boolean;
	    version: string;
	    url: string;
	
	    static createFrom(source: any = {}) {
	        return new UpdateInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.available = source["available"];
	        this.version = source["version"];
	        this.url = source["url"];
	    }
	}

}

export namespace relay {
	
	export class AddRequest {
	    host: string;
	    sshPort: number;
	    user: string;
	    password: string;
	    fingerprint: string;
	    domain: string;
	    listenPort: number;
	    targetIp: string;
	    targetPort: number;
	
	    static createFrom(source: any = {}) {
	        return new AddRequest(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.host = source["host"];
	        this.sshPort = source["sshPort"];
	        this.user = source["user"];
	        this.password = source["password"];
	        this.fingerprint = source["fingerprint"];
	        this.domain = source["domain"];
	        this.listenPort = source["listenPort"];
	        this.targetIp = source["targetIp"];
	        this.targetPort = source["targetPort"];
	    }
	}
	export class PortCheck {
	    port: number;
	    open: boolean;
	    targetOk: boolean;
	
	    static createFrom(source: any = {}) {
	        return new PortCheck(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.port = source["port"];
	        this.open = source["open"];
	        this.targetOk = source["targetOk"];
	    }
	}
	export class CheckResult {
	    ssh: boolean;
	    installed: boolean;
	    active: boolean;
	    portOpen: boolean;
	    targetOk: boolean;
	    domainOk: boolean;
	    extra: PortCheck[];
	    domainIps: string[];
	    error: string;
	
	    static createFrom(source: any = {}) {
	        return new CheckResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ssh = source["ssh"];
	        this.installed = source["installed"];
	        this.active = source["active"];
	        this.portOpen = source["portOpen"];
	        this.targetOk = source["targetOk"];
	        this.domainOk = source["domainOk"];
	        this.extra = this.convertValues(source["extra"], PortCheck);
	        this.domainIps = source["domainIps"];
	        this.error = source["error"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	
	export class View {
	    id: string;
	    host: string;
	    domain: string;
	    listenPort: number;
	    target: string;
	    extra: number[];
	
	    static createFrom(source: any = {}) {
	        return new View(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.host = source["host"];
	        this.domain = source["domain"];
	        this.listenPort = source["listenPort"];
	        this.target = source["target"];
	        this.extra = source["extra"];
	    }
	}

}

