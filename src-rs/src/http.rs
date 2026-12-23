// 极简 HTTP/1.1：解析请求行与请求头、输出响应、静态文件、index.html 渲染。

use std::fs;
use std::io::{self, Read, Write};
use std::net::TcpStream;
use std::path::{Component, Path, PathBuf};

pub struct Request {
    pub method: String,
    pub target: String,
    pub headers: Vec<(String, String)>,
}

impl Request {
    /// 返回 URL 路径部分（已做百分号解码，去掉 query）。
    pub fn path(&self) -> String {
        let raw = match self.target.find('?') {
            Some(i) => &self.target[..i],
            None => &self.target[..],
        };
        percent_decode(raw)
    }

    pub fn header(&self, name: &str) -> Option<&str> {
        self.headers
            .iter()
            .find(|(k, _)| k.eq_ignore_ascii_case(name))
            .map(|(_, v)| v.as_str())
    }

    pub fn query_param(&self, name: &str) -> Option<String> {
        let query = match self.target.find('?') {
            Some(i) => &self.target[i + 1..],
            None => return None,
        };
        for pair in query.split('&') {
            let mut it = pair.splitn(2, '=');
            let k = it.next().unwrap_or("");
            if k == name {
                let v = it.next().unwrap_or("");
                return Some(percent_decode(&v.replace('+', "%20")));
            }
        }
        None
    }

    pub fn cookie(&self, name: &str) -> Option<String> {
        let raw = self.header("cookie")?;
        for part in raw.split(';') {
            let part = part.trim();
            if let Some(rest) = part.strip_prefix(&format!("{}=", name)) {
                return Some(rest.to_string());
            }
        }
        None
    }
}

/// 读取一个请求。返回 Ok(None) 表示对端已在发送请求前关闭连接。
pub fn read_request(stream: &mut TcpStream) -> io::Result<Option<Request>> {
    let mut buf: Vec<u8> = Vec::with_capacity(2048);
    let mut chunk = [0u8; 1024];

    loop {
        if buf.windows(4).any(|w| w == b"\r\n\r\n") {
            break;
        }
        if buf.len() > 64 * 1024 {
            return Err(io::Error::new(io::ErrorKind::InvalidData, "请求头过大"));
        }
        match stream.read(&mut chunk) {
            Ok(0) => {
                if buf.is_empty() {
                    return Ok(None);
                }
                return Err(io::Error::new(io::ErrorKind::UnexpectedEof, "请求被截断"));
            }
            Ok(n) => buf.extend_from_slice(&chunk[..n]),
            Err(ref e) if e.kind() == io::ErrorKind::Interrupted => continue,
            Err(e) => return Err(e),
        }
    }

    let text = String::from_utf8_lossy(&buf).to_string();
    let mut lines = text.split("\r\n");
    let request_line = lines.next().unwrap_or("");
    let mut parts = request_line.split_whitespace();
    let method = parts.next().unwrap_or("").to_string();
    let target = parts.next().unwrap_or("/").to_string();

    let mut headers = Vec::new();
    for line in lines {
        if line.is_empty() {
            break;
        }
        if let Some(idx) = line.find(':') {
            headers.push((line[..idx].trim().to_string(), line[idx + 1..].trim().to_string()));
        }
    }

    Ok(Some(Request {
        method,
        target,
        headers,
    }))
}

pub fn write_response(
    stream: &mut TcpStream,
    status: &str,
    content_type: &str,
    body: &[u8],
    extra: &[(String, String)],
    head_only: bool,
) -> io::Result<()> {
    let mut head = String::new();
    head.push_str(&format!("HTTP/1.1 {}\r\n", status));
    head.push_str(&format!("Content-Type: {}\r\n", content_type));
    head.push_str(&format!("Content-Length: {}\r\n", body.len()));
    head.push_str("Connection: close\r\n");
    for (k, v) in extra {
        head.push_str(&format!("{}: {}\r\n", k, v));
    }
    head.push_str("\r\n");

    stream.write_all(head.as_bytes())?;
    if !head_only {
        stream.write_all(body)?;
    }
    stream.flush()
}

pub fn error_page(msg: &str) -> String {
    format!(
        "<!DOCTYPE html><html><head><meta charset=\"utf-8\"><title>RustCode-Server</title></head>\
         <body style=\"font-family:system-ui;padding:40px;background:#1e1e1e;color:#ddd\">\
         <h2>RustCode-Server</h2><p>{}</p></body></html>",
        msg
    )
}

fn percent_decode(input: &str) -> String {
    let bytes = input.as_bytes();
    let mut out: Vec<u8> = Vec::with_capacity(bytes.len());
    let mut i = 0;
    while i < bytes.len() {
        if bytes[i] == b'%' && i + 2 < bytes.len() {
            let hex = &input[i + 1..i + 3];
            if let Ok(v) = u8::from_str_radix(hex, 16) {
                out.push(v);
                i += 3;
                continue;
            }
        }
        out.push(bytes[i]);
        i += 1;
    }
    String::from_utf8_lossy(&out).to_string()
}

/// 把 URL 路径安全地映射到 root 下的文件，拒绝任何 `..` 穿越。
pub fn resolve_static(root: &Path, url_path: &str) -> Option<PathBuf> {
    let rel = url_path.trim_start_matches('/');
    let rel = if rel.is_empty() { "index.html" } else { rel };

    let candidate = Path::new(rel);
    for comp in candidate.components() {
        match comp {
            Component::Normal(_) => {}
            _ => return None,
        }
    }

    let full = root.join(candidate);
    let root_canon = root.canonicalize().ok()?;
    let full_canon = full.canonicalize().ok()?;
    if !full_canon.starts_with(&root_canon) {
        return None;
    }
    if full_canon.is_dir() {
        return None;
    }
    Some(full_canon)
}

pub fn content_type_for(path: &Path) -> &'static str {
    match path
        .extension()
        .and_then(|e| e.to_str())
        .unwrap_or("")
        .to_ascii_lowercase()
        .as_str()
    {
        "html" | "htm" => "text/html; charset=utf-8",
        "js" | "mjs" => "text/javascript; charset=utf-8",
        "css" => "text/css; charset=utf-8",
        "json" | "map" => "application/json; charset=utf-8",
        "svg" => "image/svg+xml",
        "png" => "image/png",
        "jpg" | "jpeg" => "image/jpeg",
        "gif" => "image/gif",
        "ico" => "image/x-icon",
        "ttf" => "font/ttf",
        "woff" => "font/woff",
        "woff2" => "font/woff2",
        "wasm" => "application/wasm",
        "txt" | "md" | "log" => "text/plain; charset=utf-8",
        "webmanifest" => "application/manifest+json",
        _ => "application/octet-stream",
    }
}

/// 读取 index.html 并替换 VS Code Web 需要的占位符。
pub fn render_index(template_path: &Path, workbench_config_json: &str) -> io::Result<Vec<u8>> {
    let template = fs::read_to_string(template_path)?;
    let rendered = template
        .replace("{{WORKBENCH_WEB_CONFIGURATION}}", &escape_attr(workbench_config_json))
        .replace("{{WORKBENCH_AUTH_SESSION}}", "{}");
    Ok(rendered.into_bytes())
}

fn escape_attr(json: &str) -> String {
    // 放在 HTML 属性里：只需要转义 & 与双引号，JSON 本体保持原样。
    json.replace('&', "&amp;").replace('"', "&quot;")
}
