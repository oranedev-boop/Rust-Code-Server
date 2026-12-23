// RustCode-Server :: ws.go
// 一个只服务于本项目的极简 RFC6455 服务端实现：
// 只处理文本帧、二进制帧、ping/pong 和 close，支持分片，不做扩展协商。
// 手写的原因：Go 侧不允许引入第三方库，避免依赖系统全局环境。
package main

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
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

	// maxFramePayload 限制单帧大小，防止异常连接把内存吃满。
	maxFramePayload = 8 << 20
)

type wsConn struct {
	conn    net.Conn
	br      *bufio.Reader
	writeMu sync.Mutex
	closed  bool
}

// Upgrade 完成 HTTP -> WebSocket 握手。失败时返回错误并已写回 400。
func Upgrade(conn net.Conn) (*wsConn, error) {
	if err := conn.SetReadDeadline(time.Now().Add(15 * time.Second)); err != nil {
		return nil, err
	}
	br := bufio.NewReaderSize(conn, 32*1024)

	requestLine, err := br.ReadString('\n')
	if err != nil {
		return nil, err
	}
	parts := strings.Fields(strings.TrimSpace(requestLine))
	if len(parts) < 3 || !strings.EqualFold(parts[0], "GET") {
		writeHTTPError(conn, "400 Bad Request", "只有 GET 可以升级为 WebSocket")
		return nil, errors.New("非法的请求行")
	}

	headers := map[string]string{}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		if i := strings.IndexByte(line, ':'); i > 0 {
			headers[strings.ToLower(strings.TrimSpace(line[:i]))] = strings.TrimSpace(line[i+1:])
		}
	}

	if !strings.EqualFold(headers["upgrade"], "websocket") {
		writeHTTPError(conn, "426 Upgrade Required", "需要 Upgrade: websocket")
		return nil, errors.New("缺少 Upgrade 头")
	}
	key := headers["sec-websocket-key"]
	if key == "" {
		writeHTTPError(conn, "400 Bad Request", "缺少 Sec-WebSocket-Key")
		return nil, errors.New("缺少 Sec-WebSocket-Key")
	}

	sum := sha1.Sum([]byte(key + wsGUID))
	accept := base64.StdEncoding.EncodeToString(sum[:])

	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"
	if _, err := conn.Write([]byte(resp)); err != nil {
		return nil, err
	}
	// 握手完成后去掉读超时，终端会话可能长时间空闲。
	if err := conn.SetReadDeadline(time.Time{}); err != nil {
		return nil, err
	}
	return &wsConn{conn: conn, br: br}, nil
}

func writeHTTPError(conn net.Conn, status, msg string) {
	body := msg
	resp := fmt.Sprintf("HTTP/1.1 %s\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
		status, len(body), body)
	_, _ = conn.Write([]byte(resp))
}

// ReadMessage 读取一条完整消息，自动处理分片、ping/pong 与 close。
func (c *wsConn) ReadMessage() ([]byte, byte, error) {
	var (
		msgOpcode byte
		payload   []byte
	)

	for {
		fin, opcode, data, err := c.readFrame()
		if err != nil {
			return nil, 0, err
		}

		switch opcode {
		case opPing:
			if err := c.writeFrame(opPong, data); err != nil {
				return nil, 0, err
			}
			continue
		case opPong:
			continue
		case opClose:
			_ = c.writeFrame(opClose, nil)
			return nil, 0, io.EOF
		case opText, opBinary:
			msgOpcode = opcode
			payload = data
		case opContinuation:
			if msgOpcode == 0 {
				return nil, 0, errors.New("收到了没有起始帧的续帧")
			}
			payload = append(payload, data...)
		default:
			return nil, 0, fmt.Errorf("不支持的 opcode: %d", opcode)
		}

		if len(payload) > maxFramePayload {
			return nil, 0, errors.New("消息超过大小限制")
		}
		if fin {
			return payload, msgOpcode, nil
		}
	}
}

func (c *wsConn) readFrame() (bool, byte, []byte, error) {
	var head [2]byte
	if _, err := io.ReadFull(c.br, head[:]); err != nil {
		if err == io.ErrUnexpectedEOF {
			return false, 0, nil, io.EOF
		}
		return false, 0, nil, err
	}

	fin := head[0]&0x80 != 0
	opcode := head[0] & 0x0f
	masked := head[1]&0x80 != 0
	length := int(head[1] & 0x7f)

	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return false, 0, nil, err
		}
		length = int(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return false, 0, nil, err
		}
		n := binary.BigEndian.Uint64(ext[:])
		if n > maxFramePayload {
			return false, 0, nil, errors.New("帧过大")
		}
		length = int(n)
	}
	if length > maxFramePayload {
		return false, 0, nil, errors.New("帧过大")
	}

	var maskKey [4]byte
	if masked {
		if _, err := io.ReadFull(c.br, maskKey[:]); err != nil {
			return false, 0, nil, err
		}
	}

	payload := make([]byte, length)
	if length > 0 {
		if _, err := io.ReadFull(c.br, payload); err != nil {
			return false, 0, nil, err
		}
	}
	if masked {
		for i := 0; i < len(payload); i++ {
			payload[i] ^= maskKey[i%4]
		}
	}
	return fin, opcode, payload, nil
}

// WriteText 发送一条文本消息。
func (c *wsConn) WriteText(payload []byte) error {
	return c.writeFrame(opText, payload)
}

func (c *wsConn) writeFrame(opcode byte, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed {
		return errors.New("WebSocket 已关闭")
	}

	header := make([]byte, 0, 10)
	header = append(header, 0x80|opcode)

	n := len(payload)
	switch {
	case n < 126:
		header = append(header, byte(n))
	case n <= 0xFFFF:
		header = append(header, 126, byte(n>>8), byte(n))
	default:
		header = append(header, 127)
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(n))
		header = append(header, ext[:]...)
	}

	if _, err := c.conn.Write(header); err != nil {
		return err
	}
	if n > 0 {
		if _, err := c.conn.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

// Close 发送 close 帧并关闭底层连接。
func (c *wsConn) Close() error {
	c.writeMu.Lock()
	alreadyClosed := c.closed
	c.closed = true
	c.writeMu.Unlock()

	if !alreadyClosed {
		_ = c.writeFrameNoLock(opClose, []byte{0x03, 0xE8})
	}
	return c.conn.Close()
}

func (c *wsConn) writeFrameNoLock(opcode byte, payload []byte) error {
	header := make([]byte, 0, 10)
	header = append(header, 0x80|opcode)
	n := len(payload)
	switch {
	case n < 126:
		header = append(header, byte(n))
	case n <= 0xFFFF:
		header = append(header, 126, byte(n>>8), byte(n))
	default:
		header = append(header, 127)
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(n))
		header = append(header, ext[:]...)
	}
	if _, err := c.conn.Write(header); err != nil {
		return err
	}
	if n > 0 {
		_, err := c.conn.Write(payload)
		return err
	}
	return nil
}
