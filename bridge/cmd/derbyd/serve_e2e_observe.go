//go:build derby_e2e

package main

import (
	"bufio"
	"encoding/binary"
	"net"
	"net/http"
)

// upgrade records the socket so /drop can close it while poo owns the transport.
type upgrade struct {
	http.ResponseWriter
	control *control
	id      int
	done    chan struct{}
}

func (u *upgrade) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(u.ResponseWriter).Hijack()
	if err != nil {
		return nil, nil, err
	}
	u.control.mu.Lock()
	u.control.Accepted++
	u.id = u.control.Accepted
	tap := &socketTap{Conn: conn, pong: make(chan struct{}), done: u.done,
		observeText: func(text []byte) { u.control.observe(u.id, text) }}
	u.control.alive[u.id] = tap
	u.control.mu.Unlock()
	// net/http may have read ahead during the handshake. Leave those bytes
	// buffered for poo while feeding an independent copy to the observer.
	prefix, _ := rw.Reader.Peek(rw.Reader.Buffered())
	tap.observe(prefix)
	return tap, rw, nil
}

// socketTap passively counts requests and the first pong from this fixture's
// client (which sends unfragmented, uncompressed text). It never handles a
// frame on poo's behalf, modifies transport bytes, or changes a read result.
type socketTap struct {
	net.Conn
	observeText func([]byte)
	pong, done  chan struct{}
	sawPong     bool
	buf         []byte
	disabled    bool
}

func (s *socketTap) Read(p []byte) (int, error) {
	n, err := s.Conn.Read(p)
	s.observe(p[:n])
	return n, err
}

func (s *socketTap) observe(p []byte) {
	if s.disabled {
		return
	}
	s.buf = append(s.buf, p...)
	for len(s.buf) >= 2 {
		frame := s.buf
		length, header := uint64(frame[1]&0x7f), 2
		switch length {
		case 126:
			if len(frame) < 4 {
				return
			}
			length, header = uint64(binary.BigEndian.Uint16(frame[2:4])), 4
		case 127:
			if len(frame) < 10 {
				return
			}
			length, header = binary.BigEndian.Uint64(frame[2:10]), 10
		}
		if length > maxText || frame[1]&0x80 == 0 {
			s.disabled, s.buf = true, nil
			return
		}
		end := header + 4 + int(length)
		if len(frame) < end {
			return
		}
		switch frame[0] {
		case 0x81: // final text frame
			payload := frame[header+4 : end]
			for i := range payload {
				payload[i] ^= frame[header+i%4]
			}
			s.observeText(payload)
		case 0x8a: // final pong frame
			if !s.sawPong {
				s.sawPong = true
				close(s.pong)
			}
		}
		s.buf = s.buf[end:]
	}
	if len(s.buf) == 0 {
		s.buf = nil
	}
}
