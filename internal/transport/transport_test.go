package transport

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"testing"
	"time"
)

type stubConn struct {
	reader     io.Reader
	writeFunc  func(p []byte) (int, error)
	readCalls  int
	payloadHit bool
}

func (c *stubConn) Read(p []byte) (int, error) {
	c.readCalls++
	if c.readCalls > 1 {
		c.payloadHit = true
	}
	if c.reader == nil {
		return 0, io.EOF
	}
	return c.reader.Read(p)
}

func (c *stubConn) Write(p []byte) (int, error) {
	if c.writeFunc != nil {
		return c.writeFunc(p)
	}
	return len(p), nil
}

func (c *stubConn) Close() error                     { return nil }
func (c *stubConn) LocalAddr() net.Addr              { return nil }
func (c *stubConn) RemoteAddr() net.Addr             { return nil }
func (c *stubConn) SetDeadline(t time.Time) error      { return nil }
func (c *stubConn) SetReadDeadline(t time.Time) error  { return nil }
func (c *stubConn) SetWriteDeadline(t time.Time) error { return nil }

type trickleReader struct {
	r io.Reader
	n int
}

func (t *trickleReader) Read(p []byte) (int, error) {
	if len(p) > t.n {
		p = p[:t.n]
	}
	return t.r.Read(p)
}

func TestReadMessageRoundTripFragmented(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteMessage(&stubConn{writeFunc: func(p []byte) (int, error) {
		return buf.Write(p)
	}}, &Message{
		Type:    MsgHello,
		Payload: json.RawMessage(`{"name":"peer-a"}`),
	}); err != nil {
		t.Fatalf("WriteMessage: %v", err)
	}

	conn := &stubConn{reader: &trickleReader{r: &buf, n: 2}}
	msg, err := ReadMessage(conn)
	if err != nil {
		t.Fatalf("ReadMessage: %v", err)
	}
	if msg.Type != MsgHello {
		t.Fatalf("Type = %q, want %q", msg.Type, MsgHello)
	}
	var hello HelloPayload
	if err := json.Unmarshal(msg.Payload, &hello); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if hello.Name != "peer-a" {
		t.Fatalf("hello.Name = %q, want %q", hello.Name, "peer-a")
	}
}

func TestReadMessageRejectsOversizedFrameBeforeAllocation(t *testing.T) {
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(128<<20))

	conn := &stubConn{reader: bytes.NewReader(hdr[:])}
	_, err := ReadMessage(conn)
	if err == nil {
		t.Fatal("expected error for oversized frame, got nil")
	}
	if conn.payloadHit {
		t.Fatal("ReadMessage read payload bytes for oversized frame")
	}
}

func TestWriteMessageHandlesShortWrites(t *testing.T) {
	var buf bytes.Buffer
	conn := &stubConn{writeFunc: func(p []byte) (int, error) {
		if len(p) > 5 {
			p = p[:5]
		}
		return buf.Write(p)
	}}

	payload := `{"name":"a-peer-with-a-longer-name-and-fields"}`
	if err := WriteMessage(conn, &Message{Type: MsgHello, Payload: json.RawMessage(payload)}); err != nil {
		t.Fatalf("WriteMessage: %v", err)
	}

	got, err := ReadMessage(&stubConn{reader: &buf})
	if err != nil {
		t.Fatalf("ReadMessage on written frame: %v", err)
	}
	if got.Type != MsgHello || string(got.Payload) != payload {
		t.Fatalf("unexpected message: type=%q payload=%s", got.Type, got.Payload)
	}
	if buf.Len() != 0 {
		t.Fatalf("trailing %d unread bytes after frame", buf.Len())
	}
}

func TestWriteMessageZeroProgressReturnsError(t *testing.T) {
	conn := &stubConn{writeFunc: func(p []byte) (int, error) {
		return 0, nil
	}}
	err := WriteMessage(conn, &Message{Type: MsgHello, Payload: json.RawMessage(`{}`)})
	if err == nil {
		t.Fatal("expected error when Write makes no progress, got nil")
	}
}

func TestWriteMessageRejectsOversizedFrame(t *testing.T) {
	big := make([]byte, maxMessageSize)
	for i := range big {
		big[i] = 'a'
	}
	payload, err := json.Marshal(string(big))
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}

	wrote := false
	conn := &stubConn{writeFunc: func(p []byte) (int, error) {
		wrote = true
		return len(p), nil
	}}
	if err := WriteMessage(conn, &Message{Type: MsgFileData, Payload: json.RawMessage(payload)}); err == nil {
		t.Fatal("expected error for oversized outbound frame, got nil")
	}
	if wrote {
		t.Fatal("WriteMessage wrote bytes for oversized frame")
	}
}
