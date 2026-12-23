// 浏览器 <-> Rust <-> Go 的 WebSocket 双向转发。
// 只做消息级透传：不解码、不重组、不截断终端字节。

use std::io::{BufRead, BufReader, Read, Write};
use std::net::TcpStream;
use std::sync::Arc;
use std::thread;

use crate::codec;
use crate::log::Logger;
use crate::ws;

/// 与浏览器完成 101 握手后，把该连接桥接到 Go 的 pty WebSocket。
pub fn bridge(mut browser: TcpStream, client_key: &str, go_addr: &str, log: Arc<Logger>) -> std::io::Result<()> {
    let accept = codec::ws_accept(client_key);
    let response = format!(
        "HTTP/1.1 101 Switching Protocols\r\n\
         Upgrade: websocket\r\n\
         Connection: Upgrade\r\n\
         Sec-WebSocket-Accept: {}\r\n\r\n",
        accept
    );
    browser.write_all(response.as_bytes())?;
    browser.flush()?;

    let go = TcpStream::connect(go_addr)?;
    go.set_nodelay(true)?;
    let mut go_writer = go.try_clone()?;

    let key = "rustcode-server-bridge-key";
    let request = format!(
        "GET /pty HTTP/1.1\r\n\
         Host: {}\r\n\
         Upgrade: websocket\r\n\
         Connection: Upgrade\r\n\
         Sec-WebSocket-Key: {}\r\n\
         Sec-WebSocket-Version: 13\r\n\r\n",
        go_addr, key
    );
    go_writer.write_all(request.as_bytes())?;
    go_writer.flush()?;

    // 读取 Go 的握手响应头
    let mut go_reader = BufReader::new(go.try_clone()?);
    let mut status = String::new();
    go_reader.read_line(&mut status)?;
    if !status.starts_with("HTTP/1.1 101") {
        return Err(std::io::Error::new(
            std::io::ErrorKind::ConnectionRefused,
            format!("Go pty 服务握手失败: {}", status.trim()),
        ));
    }
    loop {
        let mut line = String::new();
        let n = go_reader.read_line(&mut line)?;
        if n == 0 || line.trim().is_empty() {
            break;
        }
    }

    let browser_read = BufReader::new(browser.try_clone()?);
    let browser_write = browser.try_clone()?;

    let log_b2g = log.clone();
    let b2g = thread::spawn(move || {
        forward_browser_to_go(browser_read, go_writer, log_b2g);
    });

    let log_g2b = log.clone();
    let g2b = thread::spawn(move || {
        forward_go_to_browser(go_reader, browser_write, log_g2b);
    });

    let _ = b2g.join();
    let _ = g2b.join();
    Ok(())
}

fn forward_browser_to_go(mut browser: impl Read, mut go: TcpStream, log: Arc<Logger>) {
    loop {
        match ws::next_message(&mut browser) {
            Ok(ws::Msg::Text(data)) | Ok(ws::Msg::Binary(data)) => {
                if let Err(e) = ws::write_frame(&mut go, ws::OP_TEXT, &data, true) {
                    log.log(&format!("转发浏览器 -> Go 失败: {}", e));
                    break;
                }
            }
            Ok(ws::Msg::Ping(data)) => {
                let _ = ws::write_frame(&mut go, ws::OP_PING, &data, true);
            }
            Ok(ws::Msg::Pong(_)) => {}
            Ok(ws::Msg::Close) => {
                let _ = ws::write_close(&mut go, true);
                break;
            }
            Err(e) => {
                if e.kind() != std::io::ErrorKind::UnexpectedEof {
                    log.log(&format!("读取浏览器消息结束: {}", e));
                }
                break;
            }
        }
    }
    let _ = go.shutdown(std::net::Shutdown::Both);
}

fn forward_go_to_browser(mut go: impl Read, mut browser: TcpStream, log: Arc<Logger>) {
    loop {
        match ws::next_message(&mut go) {
            Ok(ws::Msg::Text(data)) | Ok(ws::Msg::Binary(data)) => {
                if let Err(e) = ws::write_frame(&mut browser, ws::OP_TEXT, &data, false) {
                    log.log(&format!("转发 Go -> 浏览器失败: {}", e));
                    break;
                }
            }
            Ok(ws::Msg::Ping(data)) => {
                let _ = ws::write_frame(&mut browser, ws::OP_PONG, &data, false);
            }
            Ok(ws::Msg::Pong(_)) => {}
            Ok(ws::Msg::Close) => {
                let _ = ws::write_close(&mut browser, false);
                break;
            }
            Err(e) => {
                if e.kind() != std::io::ErrorKind::UnexpectedEof {
                    log.log(&format!("读取 Go 消息结束: {}", e));
                }
                break;
            }
        }
    }
    let _ = browser.shutdown(std::net::Shutdown::Both);
}
