// RustCode-Server :: internal/wsclient/wsclient.go
// 极简 RFC6455 客户端，只给本项目自己的验收工具用。
// 手写原因：项目不允许引入第三方依赖，而验收工具需要连 /ws/pty 与 Chromium 的 CDP。
// 只实现：文本帧收发、分片重组、ping/pong、close。
package wsclient

import (
	"bufio"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	opContinuation byte = 0x0
	opText         byte = 0x1
	opBinary       byte = 0x2
	opClose        byte = 0x8
	opPing         byte = 0x9
	opPong         byte = 0xA

	wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
)

// Conn 是一个已握手的 WebSocket 客户端连接。
type Conn struct {
	conn net.Conn
	br   *bufio.Reader
	wmu  sync.Mutex
	dead bool
}

// Dial 连接 ws:// 地址并完成握手（不发送 Origin 头）。
func Dial(rawURL string, timeout time.Duration) (*Conn, error) {
	return DialOrigin(rawURL, timeout, "")
}

// DialOrigin 同 Dial，但可显式指定 Origin；空字符串表示不发 Origin 头。
// Chromium 的 CDP 端口会按 --remote-allow-origins 校验 Origin，需要按需传入。
func DialOrigin(rawURL string, timeout time.Duration, origin string) (*Conn, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("解析地址失败: %w", err)
	}
	if u.Scheme != "ws" {
		return nil, fmt.Errorf("只支持 ws:// 地址，收到 %q", u.Scheme)
	}

	host := u.Host
	if u.Port() == "" {
		host = net.JoinHostPort(u.Hostname(), "80")
	}
	dialer := net.Dialer{Timeout: timeout}
	raw, err := dialer.Dial("tcp", host)
	if err != nil {
		return nil, fmt.Errorf("连接 %s 失败: %w", host, err)
	}

	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		raw.Close()
		return nil, err
	}
	key := base64.StdEncoding.EncodeToString(nonce[:])
	req := "GET " + u.RequestURI() + " HTTP/1.1\r\n" +
		"Host: " + u.Host + "\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Key: " + key + "\r\n" +
		"Sec-WebSocket-Version: 13\r\n"
	if origin != "" {
		req += "Origin: " + origin + "\r\n"
	}
	req += "\r\n"
	if _, err := io.WriteString(raw, req); err != nil {
		raw.Close()
		return nil, err
	}

	br := bufio.NewReaderSize(raw, 64*1024)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		raw.Close()
		return nil, fmt.Errorf("读取握手响应失败: %w", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		raw.Close()
		return nil, fmt.Errorf("握手被拒绝: %s %s", resp.Status, strings.TrimSpace(string(body)))
	}

	want := acceptKey(key)
	if got := resp.Header.Get("Sec-WebSocket-Accept"); got != want {
		raw.Close()
		return nil, errors.New("Sec-WebSocket-Accept 校验失败")
	}

	return &Conn{conn: raw, br: br}, nil
}

func acceptKey(key string) string {
	h := sha1.New()
	io.WriteString(h, key+wsGUID)
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

// WriteText 发送一个文本帧（客户端必须掩码）。
func (c *Conn) WriteText(payload []byte) error {
	return c.writeFrame(opText, payload)
}

func (c *Conn) writeFrame(opcode byte, payload []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.dead {
		return errors.New("连接已关闭")
	}

	head := make([]byte, 0, 14)
	head = append(head, 0x80|opcode) // FIN=1

	n := len(payload)
	switch {
	case n < 126:
		head = append(head, byte(n)|0x80)
	case n <= 0xFFFF:
		head = append(head, 126|0x80, byte(n>>8), byte(n))
	default:
		head = append(head, 127|0x80)
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(n))
		head = append(head, ext[:]...)
	}

	var mask [4]byte
	if _, err := rand.Read(mask[:]); err != nil {
		return err
	}
	head = append(head, mask[:]...)

	masked := make([]byte, n)
	for i := 0; i < n; i++ {
		masked[i] = payload[i] ^ mask[i%4]
	}

	if _, err := c.conn.Write(head); err != nil {
		c.dead = true
		return err
	}
	if _, err := c.conn.Write(masked); err != nil {
		c.dead = true
		return err
	}
	return nil
}

// ReadMessage 读取一条完整消息（自动处理分片、ping、pong）。
func (c *Conn) ReadMessage() (byte, []byte, error) {
	var (
		msgOp  byte
		buf    []byte
		inFrag bool
	)

	for {
		fin, opcode, payload, err := c.readFrame()
		if err != nil {
			return 0, nil, err
		}

		switch opcode {
		case opPing:
			_ = c.writeFrame(opPong, payload)
			continue
		case opPong:
			continue
		case opClose:
			_ = c.writeFrame(opClose, payload)
			c.dead = true
			c.conn.Close()
			return opClose, payload, io.EOF
		case opText, opBinary:
			if inFrag {
				return 0, nil, errors.New("协议错误：分片中收到新的数据帧")
			}
			if fin {
				return opcode, payload, nil
			}
			inFrag = true
			msgOp = opcode
			buf = payload
		case opContinuation:
			if !inFrag {
				return 0, nil, errors.New("协议错误：收到无起始的续帧")
			}
			buf = append(buf, payload...)
			if fin {
				return msgOp, buf, nil
			}
		default:
			return 0, nil, fmt.Errorf("不支持的 opcode 0x%X", opcode)
		}
	}
}

func (c *Conn) readFrame() (bool, byte, []byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(c.br, hdr[:]); err != nil {
		return false, 0, nil, err
	}

	fin := hdr[0]&0x80 != 0
	opcode := hdr[0] & 0x0F
	masked := hdr[1]&0x80 != 0

	length := uint64(hdr[1] & 0x7F)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return false, 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return false, 0, nil, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	if length > 64*1024*1024 {
		return false, 0, nil, fmt.Errorf("帧过大: %d 字节", length)
	}

	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(c.br, mask[:]); err != nil {
			return false, 0, nil, err
		}
	}

	payload := make([]byte, length)
	if _, err := io.ReadFull(c.br, payload); err != nil {
		return false, 0, nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}

	return fin, opcode, payload, nil
}

// Close 发送 close 帧并关闭底层连接。
func (c *Conn) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	_ = c.writeFrame(opClose, []byte{0x03, 0xE8})
	c.dead = true
	return c.conn.Close()
}
