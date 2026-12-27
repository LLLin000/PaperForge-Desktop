// Package asterlink implements the AsterLink v1 native inter-app IPC protocol:
// a full-duplex, multiplexed, binary-framed protocol running over OS-native
// Unix Domain Sockets (0600, zero TCP port conflict, zero firewall prompt,
// works natively on macOS, Linux, and Windows 10/11 via Go stdlib net).
//
// Design goals:
//   - Sub-millisecond bidirectional RPC on a single persistent connection
//     (AsterLab <-> PaperForge Desktop require zero reverse HTTP callback servers).
//   - Native raw binary frames (FrameBinary) for zero-Base64 figure/tile streaming.
//   - Instant per-request cancellation (FrameCancel) wired to context.Context.
//   - Bidirectional real-time events (host.anchor, host.context, host.theme,
//     paper.focused, basket.updated, fetch.progress, ocr.ready).
//   - Zero third-party dependencies (Go standard library only).
package asterlink

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	// ProtocolName identifies the native wire protocol in handshake discovery files.
	ProtocolName = "asterlink/1"
	// WireVersion is the current binary frame header version byte.
	WireVersion uint8 = 1
	// HeaderSize is the fixed 16-byte big-endian frame header length.
	HeaderSize = 16
	// MaxPayloadBytes bounds individual frames to 16 MiB to prevent unbounded RAM growth.
	MaxPayloadBytes uint32 = 16 << 20
)

// MagicBytes prefixes every AsterLink v1 wire frame ("ALNK").
var MagicBytes = [4]byte{'A', 'L', 'N', 'K'}

// FrameType classifies the 9 wire-level frame primitives.
type FrameType uint8

const (
	FrameHello    FrameType = 0x01 // Client -> Server handshake + capability/token exchange
	FrameHelloAck FrameType = 0x02 // Server -> Client handshake result + initial snapshot
	FrameRequest  FrameType = 0x03 // Bidirectional multiplexed RPC request (StreamID > 0)
	FrameResponse FrameType = 0x04 // Correlated RPC response (matches StreamID)
	FrameEvent    FrameType = 0x05 // Bidirectional push event (StreamID == 0)
	FrameBinary   FrameType = 0x06 // Zero-Base64 raw binary chunk correlated to StreamID
	FrameCancel   FrameType = 0x07 // Instant cancellation of an in-flight StreamID
	FramePing     FrameType = 0x08 // Keepalive / dead-peer probe
	FramePong     FrameType = 0x09 // Keepalive reply
)

// Frame flags bitmask.
const (
	FlagEndOfStream uint16 = 1 << 0 // Marks final FrameBinary chunk for StreamID
	FlagError       uint16 = 1 << 1 // Marks FrameResponse as carrying an error envelope
)

var (
	ErrInvalidMagic   = errors.New("asterlink: invalid frame magic")
	ErrUnsupportedVer = errors.New("asterlink: unsupported wire version")
	ErrPayloadTooBig  = errors.New("asterlink: payload exceeds 16 MiB limit")
)

// Frame represents one framed AsterLink v1 wire message.
type Frame struct {
	Version  uint8
	Type     FrameType
	Flags    uint16
	StreamID uint32
	Payload  []byte
}

// WriteFrame encodes and writes a single binary-framed message to w.
func WriteFrame(w io.Writer, f Frame) error {
	if uint64(len(f.Payload)) > uint64(MaxPayloadBytes) {
		return ErrPayloadTooBig
	}
	ver := f.Version
	if ver == 0 {
		ver = WireVersion
	}
	var hdr [HeaderSize]byte
	copy(hdr[0:4], MagicBytes[:])
	hdr[4] = ver
	hdr[5] = uint8(f.Type)
	binary.BigEndian.PutUint16(hdr[6:8], f.Flags)
	binary.BigEndian.PutUint32(hdr[8:12], f.StreamID)
	binary.BigEndian.PutUint32(hdr[12:16], uint32(len(f.Payload)))

	if err := writeFull(w, hdr[:]); err != nil {
		return err
	}
	if len(f.Payload) > 0 {
		if err := writeFull(w, f.Payload); err != nil {
			return err
		}
	}
	return nil
}

// ReadFrame decodes a single binary-framed message from r.
func ReadFrame(r io.Reader) (Frame, error) {
	var hdr [HeaderSize]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return Frame{}, err
	}
	if hdr[0] != MagicBytes[0] || hdr[1] != MagicBytes[1] || hdr[2] != MagicBytes[2] || hdr[3] != MagicBytes[3] {
		return Frame{}, ErrInvalidMagic
	}
	ver := hdr[4]
	if ver != WireVersion {
		return Frame{}, fmt.Errorf("%w: %d", ErrUnsupportedVer, ver)
	}
	length := binary.BigEndian.Uint32(hdr[12:16])
	if length > MaxPayloadBytes {
		return Frame{}, fmt.Errorf("%w: %d bytes", ErrPayloadTooBig, length)
	}
	var payload []byte
	if length > 0 {
		payload = make([]byte, length)
		if _, err := io.ReadFull(r, payload); err != nil {
			return Frame{}, err
		}
	}
	return Frame{
		Version:  ver,
		Type:     FrameType(hdr[5]),
		Flags:    binary.BigEndian.Uint16(hdr[6:8]),
		StreamID: binary.BigEndian.Uint32(hdr[8:12]),
		Payload:  payload,
	}, nil
}

func writeFull(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n, err := w.Write(b)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		b = b[n:]
	}
	return nil
}
