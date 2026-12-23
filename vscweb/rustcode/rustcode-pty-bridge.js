/*---------------------------------------------------------------------------------------------
 * RustCode-Server :: rustcode-pty-bridge.js
 *
 * 这个文件不会被浏览器直接 <script> 加载，而是由 build/patch_vscweb.py 内联到
 * vscweb/out/vs/workbench/workbench.web.main.internal.js 的末尾（同一模块作用域），
 * 因此可以直接复用 VS Code 原版内部的 BasePty / Emitter / Disposable / Registry 等符号。
 *
 * 设计要点：
 * 1) 不新建终端窗口，不覆盖 UI。VS Code 原版底部 Panel、Terminal 标签、xterm.js 全部保留。
 * 2) 只提供一个 ILocalTerminalBackend 形状的后端，把 createProcess 交给 /ws/pty。
 * 3) 终端字节以 base64 传输，浏览器侧用流式 TextDecoder 解码，绝不在多字节字符中间截断。
 *--------------------------------------------------------------------------------------------*/

/* eslint-disable */

const RUSTCODE_WS_PATH = "/ws/pty";
const RUSTCODE_ENV_ENDPOINT = "/api/env";
const RUSTCODE_DEFAULT_SHELL = "/bin/bash";

function __rustcodeB64ToBytes(b64) {
	const bin = atob(b64);
	const out = new Uint8Array(bin.length);
	for (let i = 0; i < bin.length; i++) {
		out[i] = bin.charCodeAt(i);
	}
	return out;
}

function __rustcodeBytesToB64(bytes) {
	let binary = "";
	const chunk = 0x8000;
	for (let i = 0; i < bytes.length; i += chunk) {
		binary += String.fromCharCode.apply(null, bytes.subarray(i, i + chunk));
	}
	return btoa(binary);
}

/**
 * 与 /ws/pty 的连接。一个页面只建立一条 WebSocket，多条终端共用这条连接，
 * 通过消息里的 id 区分会话。
 */
class RustcodePtyConnection {
	constructor() {
		this._ws = null;
		this._opening = null;
		this._ptys = new Map();
		this._pending = new Map();
		this._envInfo = null;
		this._envPromise = null;
		this._closedByUser = false;
	}

	envInfo() {
		if (this._envInfo) {
			return Promise.resolve(this._envInfo);
		}
		if (!this._envPromise) {
			this._envPromise = fetch(RUSTCODE_ENV_ENDPOINT, { credentials: "same-origin" })
				.then((r) => (r.ok ? r.json() : null))
				.catch(() => null)
				.then((info) => {
					this._envInfo = info || {
						env: {},
						shells: [RUSTCODE_DEFAULT_SHELL],
						defaultShell: RUSTCODE_DEFAULT_SHELL
					};
					return this._envInfo;
				});
		}
		return this._envPromise;
	}

	ensureOpen() {
		if (this._ws && this._ws.readyState === WebSocket.OPEN) {
			return Promise.resolve(this._ws);
		}
		if (this._opening) {
			return this._opening;
		}
		const scheme = window.location.protocol === "https:" ? "wss:" : "ws:";
		const url = `${scheme}//${window.location.host}${RUSTCODE_WS_PATH}`;

		this._opening = new Promise((resolve, reject) => {
			let ws;
			try {
				ws = new WebSocket(url);
			} catch (e) {
				this._opening = null;
				reject(e);
				return;
			}
			ws.binaryType = "arraybuffer";

			const timer = setTimeout(() => {
				try { ws.close(); } catch (e) { /* ignore */ }
				this._opening = null;
				reject(new Error("连接 /ws/pty 超时"));
			}, 10000);

			ws.onopen = () => {
				clearTimeout(timer);
				this._ws = ws;
				this._opening = null;
				resolve(ws);
			};
			ws.onclose = (ev) => {
				clearTimeout(timer);
				if (this._ws === ws) {
					this._ws = null;
				}
				this._opening = null;
				this._pending.forEach((p) => p.reject(new Error("pty WebSocket 已关闭")));
				this._pending.clear();
				this._ptys.forEach((pty) => pty.handleConnectionLost());
				if (!this._closedByUser && ev && ev.code !== 1000) {
					console.warn(`[rustcode] /ws/pty 连接关闭: code=${ev.code} reason=${ev.reason || ""}`);
				}
			};
			ws.onerror = () => {
				// onclose 会随后触发，这里不重复处理。
				clearTimeout(timer);
			};
			ws.onmessage = (ev) => {
				if (typeof ev.data === "string") {
					this._handleMessage(ev.data);
				}
			};
		});

		return this._opening;
	}

	async _send(message) {
		await this.ensureOpen();
		if (!this._ws || this._ws.readyState !== WebSocket.OPEN) {
			throw new Error("pty WebSocket 未就绪");
		}
		this._ws.send(JSON.stringify(message));
	}

	_handleMessage(raw) {
		let msg;
		try {
			msg = JSON.parse(raw);
		} catch (e) {
			console.warn("[rustcode] 无法解析 /ws/pty 消息", e);
			return;
		}

		switch (msg.type) {
			case "hello":
				this._serverInfo = msg;
				return;
			case "pty.output": {
				const pty = this._ptys.get(msg.id);
				if (pty) {
					pty.handleOutput(msg.data);
				}
				return;
			}
			case "pty.created": {
				const pending = this._pending.get(msg.id);
				if (pending) {
					this._pending.delete(msg.id);
					pending.resolve(msg);
				}
				return;
			}
			case "pty.exit": {
				const pty = this._ptys.get(msg.id);
				if (pty) {
					pty.handleExit(typeof msg.code === "number" ? msg.code : 0);
				}
				this._ptys.delete(msg.id);
				const pending = this._pending.get(msg.id);
				if (pending) {
					this._pending.delete(msg.id);
					pending.reject(new Error("pty 在创建完成前退出"));
				}
				return;
			}
			case "pty.error": {
				const pending = this._pending.get(msg.id);
				if (pending) {
					this._pending.delete(msg.id);
					pending.reject(new Error(msg.message || "pty 错误"));
					return;
				}
				const pty = this._ptys.get(msg.id);
				if (pty) {
					pty.handleBackendError(msg.message || "pty 错误");
				} else {
					console.warn(`[rustcode] pty 错误: ${msg.message}`);
				}
				return;
			}
			case "pong":
				return;
			default:
				return;
		}
	}

	register(pty) {
		this._ptys.set(pty.id, pty);
	}

	unregister(id) {
		this._ptys.delete(id);
	}

	create(id, options) {
		if (!this._pending.has(id)) {
			let resolveFn;
			let rejectFn;
			const promise = new Promise((resolve, reject) => {
				resolveFn = resolve;
				rejectFn = reject;
			});
			this._pending.set(id, { resolve: resolveFn, reject: rejectFn, promise });
		}
		const pending = this._pending.get(id);
		this._send(Object.assign({ type: "pty.create", id: id }, options)).catch((e) => {
			this._pending.delete(id);
			pending.reject(e);
		});
		return pending.promise;
	}

	input(id, dataBase64) {
		this._send({ type: "pty.input", id: id, data: dataBase64 }).catch((e) => {
			console.warn("[rustcode] 发送 pty.input 失败", e);
		});
	}

	resize(id, cols, rows) {
		this._send({ type: "pty.resize", id: id, cols: cols, rows: rows }).catch((e) => {
			console.warn("[rustcode] 发送 pty.resize 失败", e);
		});
	}

	close(id) {
		this._send({ type: "pty.close", id: id }).catch(() => {
			/* 连接已断开时无需处理 */
		});
		this.unregister(id);
	}
}

/**
 * 一个终端实例对应的 pty。继承 VS Code 原版 BasePty，复用其事件与属性约定，
 * 因此 TerminalProcessManager 无需任何改动即可驱动它。
 */
class RustcodePty extends BasePty {
	constructor(id, connection, options) {
		super(id, !!options.shouldPersist);
		this._connection = connection;
		this._decoder = new TextDecoder("utf-8");
		this._encoder = new TextEncoder();
		this._cwd = options.cwd || "";
		this._shell = options.shell || RUSTCODE_DEFAULT_SHELL;
		this._args = options.args || [];
		this._cols = options.cols || 80;
		this._rows = options.rows || 24;
		this._pid = 0;
		this._started = false;
		this._exited = false;
	}

	async start() {
		const env = await this._connection.envInfo();
		const shell = this._shell || env.defaultShell || RUSTCODE_DEFAULT_SHELL;
		try {
			const created = await this._connection.create(this.id, {
				cols: this._cols,
				rows: this._rows,
				shell: shell,
				args: this._args,
				cwd: this._cwd,
				term: "xterm-256color"
			});
			this._started = true;
			this._pid = created.pid || 0;
			if (created.cwd) {
				this._cwd = created.cwd;
			}
			this.handleReady({
				pid: this._pid,
				cwd: this._cwd,
				cols: created.cols || this._cols,
				rows: created.rows || this._rows
			});
			return undefined;
		} catch (e) {
			const message = e && e.message ? e.message : String(e);
			return { message: `无法创建 pty 会话：${message}` };
		}
	}

	async getInitialCwd() {
		return this._cwd;
	}

	async getCwd() {
		return this._cwd;
	}

	input(data) {
		if (this._exited || !data) {
			return;
		}
		const bytes = this._encoder.encode(data);
		this._connection.input(this.id, __rustcodeBytesToB64(bytes));
	}

	resize(cols, rows) {
		if (cols <= 0 || rows <= 0) {
			return;
		}
		this._cols = cols;
		this._rows = rows;
		if (!this._started) {
			return;
		}
		this._connection.resize(this.id, cols, rows);
	}

	shutdown(immediate) {
		if (this._exited) {
			return;
		}
		this._connection.close(this.id);
	}

	async detach() {
		this.shutdown(false);
	}

	sendSignal() {
		// 由 pty.close 统一处理：关闭主设备即会向 shell 发送 SIGHUP。
	}

	processBinary() {
		return Promise.resolve(undefined);
	}

	async clearBuffer() {
		return undefined;
	}

	setUnicodeVersion() {
		return Promise.resolve(undefined);
	}

	acknowledgeDataEvent() {
		// 本实现不做流控，收到即渲染。
	}

	handleOutput(dataBase64) {
		if (this._exited || !dataBase64) {
			return;
		}
		const bytes = __rustcodeB64ToBytes(dataBase64);
		// stream: true 保证跨数据块的 UTF-8 多字节序列不会被截断
		const text = this._decoder.decode(bytes, { stream: true });
		if (text.length === 0) {
			return;
		}
		this.handleData({ data: text, trackCommit: true });
	}

	handleBackendError(message) {
		this.handleData({
			data: `\r\n\x1b[31m[rustcode] ${message}\x1b[0m\r\n`,
			trackCommit: false
		});
	}

	handleConnectionLost() {
		if (this._exited) {
			return;
		}
		this.handleData({
			data: "\r\n\x1b[31m[rustcode] 与 pty 服务的连接已断开\x1b[0m\r\n",
			trackCommit: false
		});
		// 注意：不要提前把 _exited 置位，否则 handleExit 会直接返回。
		this.handleExit(1);
	}

	handleExit(code) {
		if (this._exited) {
			return;
		}
		this._exited = true;
		super.handleExit(code);
	}
}

/**
 * 本地 pty 后端。只实现 TerminalProcessManager 真正会调用到的方法，
 * 其余方法给出与接口兼容的空实现，避免因为未实现而抛错。
 */
class RustcodeTerminalBackend extends Disposable {
	constructor() {
		super();
		this.remoteAuthority = undefined;
		this._connection = new RustcodePtyConnection();
		this._ptys = new Map();
		this._seq = 0;
		this._whenReady = Promise.resolve();
		this._layoutInfo = undefined;
		this._profiles = null;

		this._onDidRequestDetach = this._register(new Emitter());
		this.onDidRequestDetach = this._onDidRequestDetach.event;
		this._onRestoreCommands = this._register(new Emitter());
		this.onRestoreCommands = this._onRestoreCommands.event;
		this._onPtyHostExit = this._register(new Emitter());
		this.onPtyHostExit = this._onPtyHostExit.event;
		this._onPtyHostStart = this._register(new Emitter());
		this.onPtyHostStart = this._onPtyHostStart.event;
		this._onPtyHostRestart = this._register(new Emitter());
		this.onPtyHostRestart = this._onPtyHostRestart.event;
		this._onPtyHostUnresponsive = this._register(new Emitter());
		this.onPtyHostUnresponsive = this._onPtyHostUnresponsive.event;
		this._onPtyHostResponsive = this._register(new Emitter());
		this.onPtyHostResponsive = this._onPtyHostResponsive.event;
		this._onDidChangeAvailableProfiles = this._register(new Emitter());
		this.onDidChangeAvailableProfiles = this._onDidChangeAvailableProfiles.event;

		this._connection.envInfo().then((info) => {
			this._profiles = this._buildProfiles(info);
			this._onDidChangeAvailableProfiles.fire(this._profiles);
		}).catch(() => { /* 保持默认 profile */ });
	}

	get whenReady() {
		return this._whenReady;
	}

	get isResponsive() {
		return true;
	}

	_buildProfiles(info) {
		const shells = info && info.shells && info.shells.length ? info.shells : [RUSTCODE_DEFAULT_SHELL];
		const defaultShell = (info && info.defaultShell) || shells[0];
		return shells.map((p, index) => ({
			profileName: RUSTCODE_DEFAULT_SHELL && p.split("/").pop() || p,
			path: p,
			args: [],
			isDefault: p === defaultShell || index === 0,
			isAutoDetected: true,
			icon: "terminal"
		}));
	}

	async getProfiles(profiles, defaultProfileName, includeDetectedProfiles) {
		const list = this._profiles || this._buildProfiles(null);
		const effectiveDefault = defaultProfileName || (list[0] && list[0].profileName);
		return list.map((p) => Object.assign({}, p, { isDefault: p.profileName === effectiveDefault }));
	}

	async getDefaultSystemShell() {
		const info = await this._connection.envInfo();
		return info.defaultShell || RUSTCODE_DEFAULT_SHELL;
	}

	async getEnvironment() {
		const info = await this._connection.envInfo();
		return Object.assign({}, info.env || {});
	}

	async getShellEnvironment() {
		const info = await this._connection.envInfo();
		return Object.assign({}, info.env || {});
	}

	async createProcess(shellLaunchConfig, cwd, cols, rows, unicodeVersion, env, options, shouldPersist) {
		const id = `rustcode-pty-${++this._seq}-${Date.now().toString(36)}`;

		let shell = typeof shellLaunchConfig.executable === "string" ? shellLaunchConfig.executable : "";
		if (!shell) {
			shell = await this.getDefaultSystemShell();
		}
		let args = Array.isArray(shellLaunchConfig.args) ? shellLaunchConfig.args.slice() : [];
		// VS Code 传进来的 executable 可能是 "bash" 这种不带路径的名字，Go 侧用 exec 查找 PATH 即可。
		const pty = new RustcodePty(id, this._connection, {
			cwd: typeof cwd === "string" ? cwd : "",
			shell: shell,
			args: args,
			cols: cols,
			rows: rows,
			shouldPersist: shouldPersist
		});

		this._ptys.set(id, pty);
		this._connection.register(pty);
		return pty;
	}

	async attachToProcess() {
		return undefined;
	}

	async attachToRevivedProcess() {
		return undefined;
	}

	async listProcesses() {
		return [];
	}

	async getLatency() {
		return [];
	}

	async getWslPath(original) {
		return original;
	}

	async requestDetachInstance() {
		return undefined;
	}

	async acceptDetachInstanceReply() {
		/* 不做持久化会话接管 */
	}

	async serializeTerminalState() {
		return undefined;
	}

	async reviveTerminalProcesses() {
		return undefined;
	}

	async setTerminalLayoutInfo(info) {
		this._layoutInfo = info;
	}

	async getTerminalLayoutInfo() {
		return this._layoutInfo;
	}

	async installAutoReply() {
		return { result: "installed" };
	}

	async uninstallAllAutoReplies() {
		/* no-op */
	}

	async setNextCommandId() {
		/* no-op */
	}

	async updateTitle() {
		/* no-op */
	}

	async updateIcon() {
		/* no-op */
	}

	async updateProperty() {
		/* no-op */
	}

	async refreshProperty() {
		/* no-op */
	}

	async persistTerminalState() {
		/* no-op */
	}

	async reduceConnectionGraceTime() {
		/* no-op */
	}

	restartPtyHost() {
		/* 本实现的 pty host 就是本机 Go 进程，由 Go 侧守护 */
	}

	dispose() {
		this._ptys.forEach((pty) => pty.shutdown(false));
		this._ptys.clear();
		super.dispose();
	}
}

/**
 * 由补丁注入点调用：在没有 remoteAuthority 的纯本地场景下注册 pty 后端，
 * 并打开终端支持开关，让原版 Terminal 标签可用。
 */
function __rustcodeRegisterLocalPtyBackend(instantiationService, terminalInstanceService) {
	try {
		const registry = Registry.as(TerminalExtensions.Backend);
		if (registry.getTerminalBackend(undefined)) {
			return;
		}
		const backend = new RustcodeTerminalBackend();
		registry.registerTerminalBackend(backend);
		terminalInstanceService.didRegisterBackend(backend);

		instantiationService.invokeFunction((accessor) => {
			try {
				accessor.get(ITerminalService).registerProcessSupport(true);
			} catch (e) {
				console.error("[rustcode] 打开终端支持失败", e);
			}
		});

		console.log("[rustcode] 本地 pty 后端已注册，终端将通过 /ws/pty 工作");
	} catch (e) {
		console.error("[rustcode] 注册本地 pty 后端失败", e);
	}
}
