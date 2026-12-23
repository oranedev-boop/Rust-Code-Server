// RustCode-Server :: main.rs
// 职责：提供 vscweb/ 静态资源、提供 /ws/pty（转发到 Go 的 pty WebSocket）、
// 生成并校验本机访问令牌、只监听回环地址。

mod codec;
mod http;
mod json;
mod log;
mod proxy;
mod ws;

use std::fs;
use std::io::{Read, Write};
use std::net::{TcpListener, TcpStream};
use std::path::{Path, PathBuf};
use std::sync::Arc;
use std::thread;
use std::time::Duration;

use json::Json;
use log::Logger;

const VERSION: &str = "0.1.0";

struct Config {
    rust_host: String,
    rust_port: u16,
    go_host: String,
    go_port: u16,
    static_root: String,
    shells: Vec<String>,
    default_shell: String,
    env: Vec<(String, String)>,
    token_enabled: bool,
    /// 固定令牌：配置了就永远用这个，不再每次启动随机生成。
    token_fixed: Option<String>,
    /// 允许在内网/公网模式下关闭令牌（危险，需显式打开）。
    allow_insecure_lan: bool,
    /// loopback / lan / any：控制是否允许绑定非回环地址。
    access_mode: String,
    log_path: String,
}

impl Config {
    fn go_addr(&self) -> String {
        format!("{}:{}", self.go_host, self.go_port)
    }
}

fn main() {
    let args: Vec<String> = std::env::args().collect();
    let mut config_path = String::from("config/rustcode.json");
    let mut i = 1;
    while i < args.len() {
        if (args[i] == "-config" || args[i] == "--config") && i + 1 < args.len() {
            config_path = args[i + 1].clone();
            i += 2;
            continue;
        }
        i += 1;
    }

    let cfg = match load_config(&config_path) {
        Ok(c) => c,
        Err(e) => {
            eprintln!("[rustcode-server] 读取配置失败: {}", e);
            std::process::exit(2);
        }
    };

    let logger = match Logger::new(&cfg.log_path) {
        Ok(l) => Arc::new(l),
        Err(e) => {
            eprintln!("[rustcode-server] 打开日志失败: {}", e);
            std::process::exit(2);
        }
    };

    let wildcard = cfg.rust_host == "0.0.0.0" || cfg.rust_host == "::";
    match cfg.access_mode.as_str() {
        "loopback" => {
            if !is_loopback(&cfg.rust_host) {
                logger.log(&format!(
                    "拒绝启动：network.mode=loopback 时 rust.host 必须是回环地址，当前为 {}",
                    cfg.rust_host
                ));
                std::process::exit(2);
            }
        }
        "lan" | "any" => {
            if !cfg.token_enabled && !cfg.allow_insecure_lan {
                logger.log("拒绝启动：对外开放访问时必须启用 security.token");
                logger.log("确实要无令牌开放内网，请在 security 里加 \"allow_insecure_lan\": true");
                std::process::exit(2);
            }
            if !cfg.token_enabled {
                logger.log("警告：security.token=false 且 allow_insecure_lan=true —— 同网段任何人都能直接打开 IDE");
            }
            if cfg.token_fixed.is_some() {
                logger.log("提示：使用配置里的固定令牌（security.fixed_token），地址可长期收藏");
            }
            logger.log(&format!(
                "警告：network.mode={} 已开启，绑定 {} —— 同一网络内知道令牌的人都能访问该页面",
                cfg.access_mode, cfg.rust_host
            ));
        }
        other => {
            logger.log(&format!(
                "拒绝启动：未知的 network.mode={}（只支持 loopback / lan / any）",
                other
            ));
            std::process::exit(2);
        }
    }

    let token = if cfg.token_enabled {
        Some(match cfg.token_fixed.clone() {
            Some(t) => t,
            None => generate_token(),
        })
    } else {
        None
    };

    let addr = format!("{}:{}", cfg.rust_host, cfg.rust_port);
    let listener = match TcpListener::bind(&addr) {
        Ok(l) => l,
        Err(e) => {
            logger.log(&format!("监听 {} 失败: {}", addr, e));
            std::process::exit(2);
        }
    };

    let urls = build_access_urls(&cfg.rust_host, cfg.rust_port, token.as_deref(), wildcard);
    let url = urls.first().cloned().unwrap_or_else(|| "http://127.0.0.1/".to_string());

    logger.log(&format!("RustCode-Server {} 监听 {}", VERSION, addr));
    for u in &urls {
        logger.log(&format!("访问地址: {}", u));
    }

    // 通知父进程（Go）已经就绪
    let urls_json: Vec<String> = urls.iter().map(|u| format!("\"{}\"", u)).collect();
    let ready = format!(
        "RUSTCODE_READY {{\"url\":\"{}\",\"urls\":[{}],\"token\":\"{}\",\"addr\":\"{}\"}}",
        url,
        urls_json.join(","),
        token.clone().unwrap_or_default(),
        addr
    );
    println!("{}", ready);
    let _ = std::io::stdout().flush();

    // 父进程退出后 stdin 关闭，本进程随之退出，避免留下孤儿进程。
    thread::spawn(|| {
        let mut buf = [0u8; 256];
        let mut stdin = std::io::stdin();
        loop {
            match stdin.read(&mut buf) {
                Ok(0) => {
                    eprintln!("[rustcode-server] 父进程已退出，本进程退出");
                    std::process::exit(0);
                }
                Ok(_) => {}
                Err(_) => {
                    std::process::exit(0);
                }
            }
        }
    });

    let cfg = Arc::new(cfg);
    let token = Arc::new(token);

    for incoming in listener.incoming() {
        match incoming {
            Ok(stream) => {
                let cfg = cfg.clone();
                let token = token.clone();
                let logger = logger.clone();
                thread::spawn(move || {
                    if let Err(e) = handle_connection(stream, cfg, token, logger.clone()) {
                        logger.log(&format!("连接处理失败: {}", e));
                    }
                });
            }
            Err(e) => logger.log(&format!("接受连接失败: {}", e)),
        }
    }
}

/// 生成本机可访问的地址列表。绑定通配地址时，枚举本机非回环 IPv4。
fn build_access_urls(host: &str, port: u16, token: Option<&str>, wildcard: bool) -> Vec<String> {
    let suffix = match token {
        Some(t) => format!("/?token={}", t),
        None => "/".to_string(),
    };
    if !wildcard {
        return vec![format!("http://{}:{}{}", host, port, suffix)];
    }

    let mut hosts: Vec<String> = Vec::new();
    if let Ok(sock) = std::net::UdpSocket::bind("0.0.0.0:0") {
        // 不会真的发包，只是让内核选出出口网卡地址。
        if sock.connect("1.1.1.1:80").is_ok() {
            if let Ok(local) = sock.local_addr() {
                let ip = local.ip().to_string();
                if ip != "0.0.0.0" {
                    hosts.push(ip);
                }
            }
        }
    }
    hosts.push("127.0.0.1".to_string());
    hosts.dedup();

    hosts
        .into_iter()
        .map(|h| format!("http://{}:{}{}", h, port, suffix))
        .collect()
}

fn is_loopback(host: &str) -> bool {
    matches!(host, "127.0.0.1" | "::1" | "localhost")
}

fn generate_token() -> String {
    let mut bytes = [0u8; 16];
    if random_bytes(&mut bytes) {
        return bytes.iter().map(|b| format!("{:02x}", b)).collect();
    }
    // 系统熵源不可用时退回时间戳，仍然只在回环地址生效。
    let now = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_nanos())
        .unwrap_or(0);
    format!("{:032x}", now)
}

/// 平台无关的熵源：Unix 读 /dev/urandom，Windows 调 advapi32!SystemFunction036(RtlGenRandom)。
#[cfg(not(windows))]
fn random_bytes(buf: &mut [u8]) -> bool {
    match fs::File::open("/dev/urandom") {
        Ok(mut f) => f.read_exact(buf).is_ok(),
        Err(_) => false,
    }
}

#[cfg(windows)]
fn random_bytes(buf: &mut [u8]) -> bool {

    // advapi32!SystemFunction036 就是 RtlGenRandom，WinXP 起就有，无需额外链接 bcrypt。
    #[link(name = "advapi32")]
    extern "system" {
        fn SystemFunction036(buffer: *mut u8, length: u32) -> u8;
    }

    if buf.is_empty() {
        return true;
    }
    // SAFETY: buf 是长度合法的可写切片，length 与之匹配。
    unsafe { SystemFunction036(buf.as_mut_ptr(), buf.len() as u32) != 0 }
}

fn load_config(path: &str) -> Result<Config, String> {
    let text = fs::read_to_string(path).map_err(|e| format!("{}: {}", path, e))?;
    let root = json::parse(&text)?;

    let get_str = |obj: &Json, key: &str, default: &str| -> String {
        obj.get(key)
            .and_then(|v| v.as_str())
            .map(|s| s.to_string())
            .unwrap_or_else(|| default.to_string())
    };
    let get_port = |obj: &Json, key: &str, default: u16| -> u16 {
        obj.get(key)
            .and_then(|v| v.as_i64())
            .map(|v| v as u16)
            .unwrap_or(default)
    };

    let rust = root.get("rust").ok_or("缺少 rust 配置段")?;
    let go = root.get("go").ok_or("缺少 go 配置段")?;

    let static_root = root
        .get("static")
        .and_then(|v| v.as_str())
        .unwrap_or("vscweb")
        .to_string();

    let mut env: Vec<(String, String)> = Vec::new();
    if let Some(terminal) = root.get("terminal") {
        if let Some(env_obj) = terminal.get("env") {
            if let Some(items) = env_obj.as_obj() {
                for (k, v) in items {
                    if let Some(s) = v.as_str() {
                        env.push((k.clone(), s.to_string()));
                    }
                }
            }
        }
    }

    let mut shells: Vec<String> = Vec::new();
    for candidate in ["/bin/bash", "/usr/bin/bash", "/bin/zsh", "/bin/sh", "/usr/bin/fish"] {
        if Path::new(candidate).exists() {
            shells.push(candidate.to_string());
        }
    }
    if shells.is_empty() {
        return Err("本机找不到可用的 shell（/bin/bash、/bin/zsh、/bin/sh 均不存在）".to_string());
    }
    let default_shell = shells[0].clone();

    let log_path = root
        .get("log")
        .map(|l| get_str(l, "dir", "logs"))
        .unwrap_or_else(|| "logs".to_string());

    let token_enabled = root
        .get("security")
        .and_then(|s| s.get("token"))
        .and_then(|v| v.as_bool())
        .unwrap_or(true);

    let token_fixed = root
        .get("security")
        .and_then(|s| s.get("fixed_token"))
        .and_then(|v| v.as_str())
        .map(|v| v.trim().to_string())
        .filter(|v| !v.is_empty());

    let allow_insecure_lan = root
        .get("security")
        .and_then(|s| s.get("allow_insecure_lan"))
        .and_then(|v| v.as_bool())
        .unwrap_or(false);

    let access_mode = root
        .get("network")
        .and_then(|n| n.get("mode"))
        .and_then(|v| v.as_str())
        .unwrap_or("loopback")
        .to_string();

    Ok(Config {
        rust_host: get_str(rust, "host", "127.0.0.1"),
        rust_port: get_port(rust, "port", 8765),
        go_host: get_str(go, "host", "127.0.0.1"),
        go_port: get_port(go, "port", 8766),
        static_root,
        shells,
        default_shell,
        env,
        token_enabled,
        token_fixed,
        allow_insecure_lan,
        access_mode,
        log_path: format!("{}/rustcode-server.log", log_path),
    })
}

fn handle_connection(
    mut stream: TcpStream,
    cfg: Arc<Config>,
    token: Arc<Option<String>>,
    log: Arc<Logger>,
) -> std::io::Result<()> {
    stream.set_read_timeout(Some(Duration::from_secs(20)))?;
    stream.set_write_timeout(Some(Duration::from_secs(30)))?;
    stream.set_nodelay(true)?;

    let req = match http::read_request(&mut stream)? {
        Some(r) => r,
        None => return Ok(()),
    };

    let path = req.path();
    let head_only = req.method.eq_ignore_ascii_case("HEAD");

    let authorized = is_authorized(&req, token.as_ref().as_ref());
    if !authorized {
        let body = http::error_page(
            "访问令牌无效或缺失。请使用启动时输出的带 token 的完整地址打开本页面。",
        );
        return http::write_response(
            &mut stream,
            "403 Forbidden",
            "text/html; charset=utf-8",
            body.as_bytes(),
            &[],
            head_only,
        );
    }

    // /ws/pty：升级为 WebSocket，并转发到 Go
    if path == "/ws/pty" {
        let key = req
            .header("sec-websocket-key")
            .ok_or_else(|| {
                std::io::Error::new(std::io::ErrorKind::InvalidInput, "缺少 Sec-WebSocket-Key")
            })?
            .to_string();
        stream.set_read_timeout(None)?;
        stream.set_write_timeout(None)?;
        drop(req);
        return proxy::bridge(stream, &key, &cfg.go_addr(), log.clone());
    }

    // /api/env：把服务端环境与可用 shell 交给前端
    if path == "/api/env" {
        let body = build_env_json(&cfg);
        return http::write_response(
            &mut stream,
            "200 OK",
            "application/json; charset=utf-8",
            body.as_bytes(),
            &[("Cache-Control".to_string(), "no-store".to_string())],
            head_only,
        );
    }

    // 静态资源
    let root = PathBuf::from(&cfg.static_root);
    if !root.is_dir() {
        let body = http::error_page(&format!("静态目录 {} 不存在", cfg.static_root));
        return http::write_response(
            &mut stream,
            "500 Internal Server Error",
            "text/html; charset=utf-8",
            body.as_bytes(),
            &[],
            head_only,
        );
    }

    let mut extra: Vec<(String, String)> = Vec::new();
    if let Some(t) = token.as_ref().as_ref() {
        if req.query_param("token").as_deref() == Some(t.as_str()) {
            extra.push((
                "Set-Cookie".to_string(),
                format!("rustcode_token={}; Path=/; HttpOnly; SameSite=Strict", t),
            ));
        }
    }

    if path == "/" || path == "/index.html" {
        let template = root.join("index.html");
        match http::render_index(&template, &workbench_config_json()) {
            Ok(body) => {
                extra.push(("Cache-Control".to_string(), "no-store".to_string()));
                return http::write_response(
                    &mut stream,
                    "200 OK",
                    "text/html; charset=utf-8",
                    &body,
                    &extra,
                    head_only,
                );
            }
            Err(e) => {
                let body = http::error_page(&format!("读取 index.html 失败: {}", e));
                return http::write_response(
                    &mut stream,
                    "500 Internal Server Error",
                    "text/html; charset=utf-8",
                    body.as_bytes(),
                    &extra,
                    head_only,
                );
            }
        }
    }

    match http::resolve_static(&root, &path) {
        Some(file) => {
            let body = fs::read(&file)?;
            let ctype = http::content_type_for(&file);
            extra.push(("Cache-Control".to_string(), "no-cache".to_string()));
            http::write_response(&mut stream, "200 OK", ctype, &body, &extra, head_only)
        }
        None => {
            let body = http::error_page("404 找不到该资源");
            http::write_response(
                &mut stream,
                "404 Not Found",
                "text/html; charset=utf-8",
                body.as_bytes(),
                &extra,
                head_only,
            )
        }
    }
}

fn is_authorized(req: &http::Request, token: Option<&String>) -> bool {
    match token {
        None => true,
        Some(expected) => {
            if let Some(q) = req.query_param("token") {
                if &q == expected {
                    return true;
                }
            }
            if let Some(c) = req.cookie("rustcode_token") {
                if &c == expected {
                    return true;
                }
            }
            false
        }
    }
}

fn build_env_json(cfg: &Config) -> String {
    let mut env_pairs: Vec<String> = Vec::new();
    for (k, v) in &cfg.env {
        env_pairs.push(format!("\"{}\":\"{}\"", escape_json(k), escape_json(v)));
    }
    let shells: Vec<String> = cfg
        .shells
        .iter()
        .map(|s| format!("\"{}\"", escape_json(s)))
        .collect();

    format!(
        "{{\"env\":{{{}}},\"shells\":[{}],\"defaultShell\":\"{}\",\"platform\":\"linux\"}}",
        env_pairs.join(","),
        shells.join(","),
        escape_json(&cfg.default_shell)
    )
}

fn workbench_config_json() -> String {
    // 只放必要字段：产品信息与扩展市场（open-vsx）。不启用 settingsSync，也不配置远端。
    format!(
        "{{\"productConfiguration\":{{\"nameShort\":\"RustCode\",\"nameLong\":\"RustCode-Server\",\
         \"applicationName\":\"rustcode\",\"version\":\"{}\",\"commit\":\"rustcode\",\"quality\":\"stable\",\
         \"extensionsGallery\":{{\"serviceUrl\":\"https://open-vsx.org/vscode/gallery\",\
         \"itemUrl\":\"https://open-vsx.org/vscode/item\",\
         \"resourceUrlTemplate\":\"https://openvsxorg.blob.core.windows.net/resources/{{publisher}}/{{name}}/{{version}}/{{path}}\"}}}}}}",
        VERSION
    )
}

fn escape_json(s: &str) -> String {
    s.replace('\\', "\\\\").replace('"', "\\\"")
}
