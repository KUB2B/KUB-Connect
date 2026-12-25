// Package tgproxy is a local MTProto proxy for Telegram that reaches Telegram's
// data centers through their WebSocket endpoints (the ones the web client
// uses), so it needs no VPN server. The idea and the endpoint details come from
// https://github.com/Flowseal/tg-ws-proxy (MIT, © 2026 Flowseal).
package tgproxy

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
)

// Every obfuscated MTProto connection starts with 64 random-looking bytes:
// [8:40] key, [40:56] IV, and, encrypted, [56:60] framing tag, [60:62] DC.
// https://core.telegram.org/mtproto/mtproto-transports#transport-obfuscation
const initLen = 64

const (
	tagAbridged     = 0xefefefef
	tagIntermediate = 0xeeeeeeee
	tagPadded       = 0xdddddddd
)

// maxPacket bounds one client packet; Telegram's own limit is far lower.
const maxPacket = 16 << 20

func newCTR(key, iv []byte) cipher.Stream {
	b, err := aes.NewCipher(key)
	if err != nil {
		panic(err) // the key is always 32 bytes
	}
	return cipher.NewCTR(b, iv)
}

// streams derives the cipher pair of a connection from its init. forward
// covers initiator→responder. secret is nil on the Telegram side.
func streams(init, secret []byte) (forward, backward cipher.Stream) {
	derive := func(b []byte) cipher.Stream {
		key := b[:32]
		if secret != nil {
			h := sha256.Sum256(slices.Concat(key, secret))
			key = h[:]
		}
		return newCTR(key, b[32:48])
	}
	fwd := bytes.Clone(init[8:56])
	rev := bytes.Clone(fwd)
	slices.Reverse(rev)
	return derive(fwd), derive(rev)
}

// parseInit decrypts a client's init. toProxy is already advanced past it.
func parseInit(init, secret []byte) (tag uint32, dc int16, toProxy, toClient cipher.Stream, err error) {
	toProxy, toClient = streams(init, secret)
	plain := make([]byte, initLen)
	toProxy.XORKeyStream(plain, init)
	tag = binary.LittleEndian.Uint32(plain[56:])
	if tag != tagAbridged && tag != tagIntermediate && tag != tagPadded {
		return 0, 0, nil, nil, errors.New("wrong secret or not an MTProto proxy client")
	}
	return tag, int16(binary.LittleEndian.Uint16(plain[60:])), toProxy, toClient, nil
}

// newInit makes the init of a connection we open.
func newInit(tag uint32, dc int16, secret []byte) (init []byte, out, in cipher.Stream) {
	init = make([]byte, initLen)
	for {
		rand.Read(init)
		if !reservedInit(init) {
			break
		}
	}
	plain := bytes.Clone(init)
	binary.LittleEndian.PutUint32(plain[56:], tag)
	binary.LittleEndian.PutUint16(plain[60:], uint16(dc))
	out, in = streams(init, secret)
	enc := make([]byte, initLen)
	out.XORKeyStream(enc, plain)
	copy(init[56:], enc[56:])
	return init, out, in
}

// reservedInit reports starts that a server would take for another protocol.
func reservedInit(b []byte) bool {
	if b[0] == 0xef || binary.LittleEndian.Uint32(b[4:]) == 0 {
		return true
	}
	switch string(b[:4]) {
	case "HEAD", "POST", "GET ", "OPTI", "\xee\xee\xee\xee", "\xdd\xdd\xdd\xdd", "\x16\x03\x01\x02":
		return true
	}
	return false
}

// readPacket reads one whole transport packet, header included. The top bit of
// the length asks for a quick ack and is not part of the size.
func readPacket(r io.Reader, tag uint32) ([]byte, error) {
	hdr := make([]byte, 4)
	n, size := 4, 0
	if tag == tagAbridged {
		if _, err := io.ReadFull(r, hdr[:1]); err != nil {
			return nil, err
		}
		if n, size = 1, int(hdr[0]&0x7f)*4; hdr[0]&0x7f == 0x7f {
			if _, err := io.ReadFull(r, hdr[1:]); err != nil {
				return nil, err
			}
			n, size = 4, int(hdr[1])<<2|int(hdr[2])<<10|int(hdr[3])<<18
		}
	} else {
		if _, err := io.ReadFull(r, hdr); err != nil {
			return nil, err
		}
		size = int(binary.LittleEndian.Uint32(hdr) & 0x7fffffff)
	}
	if size == 0 || size > maxPacket {
		return nil, fmt.Errorf("bad packet length %d", size)
	}
	pkt := make([]byte, n+size)
	copy(pkt, hdr[:n])
	_, err := io.ReadFull(r, pkt[n:])
	return pkt, err
}
