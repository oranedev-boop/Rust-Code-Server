// 极简 WebSocket 帧编解码：支持分片、掩码、控制帧。
// 服务端发出的帧不掩码；作为客户端连接 Go 时发出的帧必须掩码。

use std::io::{self, Read, Write};
use std::time::{SystemTime, UNIX_EPOCH};

pub const OP_CONT: u8 = 0x0;
pub const OP_TEXT: u8 = 0x1;
pub const OP_BINARY: u8 = 0x2;
pub const OP_CLOSE: u8 = 0x8;
pub const OP_PING: u8 = 0x9;
pub const OP_PONG: u8 = 0xA;

pub const MAX_PAYLOAD: usize = 8 * 1024 * 1024;

pub enum Msg {
    Text(Vec<u8>),
    Binary(Vec<u8>),
    Ping(Vec<u8>),
    Pong(Vec<u8>),
    Close,
}

fn read_exact(r: &mut impl Read, buf: &mut [u8]) -> io::Result<()> {
    r.read_exact(buf)
}

fn read_frame(r: &mut impl Read) -> io::Result<(bool, u8, Vec<u8>)> {
    let mut head = [0u8; 2];
    read_exact(r, &mut head)?;

    let fin = head[0] & 0x80 != 0;
    let opcode = head[0] & 0x0f;
    let masked = head[1] & 0x80 != 0;
    let mut len = (head[1] & 0x7f) as usize;

    match len {
        126 => {
            let mut ext = [0u8; 2];
            read_exact(r, &mut ext)?;
            len = u16::from_be_bytes(ext) as usize;
        }
        127 => {
            let mut ext = [0u8; 8];
            read_exact(r, &mut ext)?;
            let n = u64::from_be_bytes(ext);
            if n > MAX_PAYLOAD as u64 {
                return Err(io::Error::new(io::ErrorKind::InvalidData, "帧过大"));
            }
            len = n as usize;
        }
        _ => {}
    }

    if len > MAX_PAYLOAD {
        return Err(io::Error::new(io::ErrorKind::InvalidData, "帧过大"));
    }

    let mut mask_key = [0u8; 4];
    if masked {
        read_exact(r, &mut mask_key)?;
    }

    let mut payload = vec![0u8; len];
    if len > 0 {
        read_exact(r, &mut payload)?;
    }
    if masked {
        for (i, byte) in payload.iter_mut().enumerate() {
            *byte ^= mask_key[i % 4];
        }
    }

    Ok((fin, opcode, payload))
}

/// 读取一条完整消息；控制帧直接返回。
pub fn next_message(r: &mut impl Read) -> io::Result<Msg> {
    let mut first_opcode: Option<u8> = None;
    let mut payload: Vec<u8> = Vec::new();

    loop {
        let (fin, opcode, data) = read_frame(r)?;

        match opcode {
            OP_PING => return Ok(Msg::Ping(data)),
            OP_PONG => return Ok(Msg::Pong(data)),
            OP_CLOSE => return Ok(Msg::Close),
            OP_TEXT | OP_BINARY => {
                first_opcode = Some(opcode);
                payload = data;
            }
            OP_CONT => {
                if first_opcode.is_none() {
                    return Err(io::Error::new(io::ErrorKind::InvalidData, "孤立的续帧"));
                }
                payload.extend_from_slice(&data);
            }
            other => {
                return Err(io::Error::new(
                    io::ErrorKind::InvalidData,
                    format!("不支持的 opcode {}", other),
                ))
            }
        }

        if payload.len() > MAX_PAYLOAD {
            return Err(io::Error::new(io::ErrorKind::InvalidData, "消息过大"));
        }

        if fin {
            let op = first_opcode.unwrap_or(OP_TEXT);
            return Ok(if op == OP_TEXT {
                Msg::Text(payload)
            } else {
                Msg::Binary(payload)
            });
        }
    }
}

fn random_mask() -> [u8; 4] {
    let nanos = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_nanos() as u64)
        .unwrap_or(0x1234_5678_9abc_def0);
    let mix = nanos ^ (nanos >> 17) ^ 0x9E37_79B9_7F4A_7C15;
    [
        (mix & 0xff) as u8,
        ((mix >> 8) & 0xff) as u8,
        ((mix >> 16) & 0xff) as u8,
        ((mix >> 24) & 0xff) as u8,
    ]
}

pub fn write_frame(w: &mut impl Write, opcode: u8, payload: &[u8], mask: bool) -> io::Result<()> {
    let mut header = Vec::with_capacity(14);
    header.push(0x80 | opcode);

    let mask_bit: u8 = if mask { 0x80 } else { 0x00 };
    let n = payload.len();
    if n < 126 {
        header.push(mask_bit | n as u8);
    } else if n <= 0xFFFF {
        header.push(mask_bit | 126);
        header.extend_from_slice(&(n as u16).to_be_bytes());
    } else {
        header.push(mask_bit | 127);
        header.extend_from_slice(&(n as u64).to_be_bytes());
    }

    if mask {
        let key = random_mask();
        header.extend_from_slice(&key);
        let mut masked = Vec::with_capacity(n);
        for (i, b) in payload.iter().enumerate() {
            masked.push(b ^ key[i % 4]);
        }
        w.write_all(&header)?;
        w.write_all(&masked)?;
    } else {
        w.write_all(&header)?;
        w.write_all(payload)?;
    }
    w.flush()
}

pub fn write_close(w: &mut impl Write, mask: bool) -> io::Result<()> {
    write_frame(w, OP_CLOSE, &[0x03, 0xE8], mask)
}
