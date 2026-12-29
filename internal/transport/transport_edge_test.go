package transport

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
)

func TestReadMessageLengthBoundaries(t *testing.T) {
	frameWithHeader := func(length uint32, body string) []byte {
		buf := make([]byte, 4+len(body))
		binary.BigEndian.PutUint32(buf[:4], length)
		copy(buf[4:], body)
		return buf
	}

	t.Run("zero length rejected without reading payload", func(t *testing.T) {
		conn := &stubConn{reader: bytes.NewReader(frameWithHeader(0, "abcd"))}
		msg, err := ReadMessage(conn)
		if err == nil || msg != nil {
			t.Fatalf("got msg=%v err=%v, want error for zero length", msg, err)
		}
		if !strings.Contains(err.Error(), "invalid message length 0") {
			t.Fatalf("error = %q, want invalid message length", err)
		}
		if conn.payloadHit || conn.readCalls != 1 {
			t.Fatalf("payload read attempted: readCalls=%d payloadHit=%v", conn.readCalls, conn.payloadHit)
		}
	})

	t.Run("one byte over max rejected without reading payload", func(t *testing.T) {
		conn := &stubConn{reader: bytes.NewReader(frameWithHeader(maxMessageSize+1, "abcd"))}
		msg, err := ReadMessage(conn)
		if err == nil || msg != nil {
			t.Fatalf("got msg=%v err=%v, want error for oversized length", msg, err)
		}
		if !strings.Contains(err.Error(), "invalid message length") {
			t.Fatalf("error = %q, want invalid message length", err)
		}
		if conn.payloadHit {
			t.Fatal("payload read attempted for oversized frame")
		}
	})

	t.Run("max uint32 length rejected", func(t *testing.T) {
		conn := &stubConn{reader: bytes.NewReader(frameWithHeader(^uint32(0), ""))}
		_, err := ReadMessage(conn)
		if err == nil || !strings.Contains(err.Error(), "invalid message length") {
			t.Fatalf("err = %v, want invalid message length error", err)
		}
		if conn.payloadHit {
			t.Fatal("payload read attempted for max uint32 frame")
		}
	})

	t.Run("exact maxMessageSize passes length check", func(t *testing.T) {
		conn := &stubConn{reader: bytes.NewReader(frameWithHeader(maxMessageSize, ""))}
		msg, err := ReadMessage(conn)
		if err == nil || msg != nil {
			t.Fatalf("got msg=%v err=%v, want truncated payload error", msg, err)
		}
		if strings.Contains(err.Error(), "invalid message length") {
			t.Fatalf("maxMessageSize wrongly rejected by length check: %v", err)
		}
		if !strings.Contains(err.Error(), "read payload") || !errors.Is(err, io.EOF) {
			t.Fatalf("error = %v, want wrapped EOF reading payload", err)
		}
		if !conn.payloadHit {
			t.Fatal("expected payload read attempt at exact maxMessageSize")
		}
	})
}

func TestReadMessageMalformedStreams(t *testing.T) {
	t.Run("empty stream EOF in length", func(t *testing.T) {
		_, err := ReadMessage(&stubConn{reader: bytes.NewReader(nil)})
		if !errors.Is(err, io.EOF) || !strings.Contains(err.Error(), "read length:") {
			t.Fatalf("err = %v, want read length wrapping io.EOF", err)
		}
	})

	t.Run("partial length prefix unexpected EOF", func(t *testing.T) {
		_, err := ReadMessage(&stubConn{reader: bytes.NewReader([]byte{0x00, 0x00})})
		if !errors.Is(err, io.ErrUnexpectedEOF) || !strings.Contains(err.Error(), "read length:") {
			t.Fatalf("err = %v, want read length wrapping io.ErrUnexpectedEOF", err)
		}
	})

	t.Run("truncated payload unexpected EOF", func(t *testing.T) {
		buf := make([]byte, 4, 8)
		binary.BigEndian.PutUint32(buf, 10)
		buf = append(buf, 1, 2, 3, 4)
		_, err := ReadMessage(&stubConn{reader: bytes.NewReader(buf)})
		if !errors.Is(err, io.ErrUnexpectedEOF) || !strings.Contains(err.Error(), "read payload:") {
			t.Fatalf("err = %v, want read payload wrapping io.ErrUnexpectedEOF", err)
		}
	})

	t.Run("invalid JSON payload returns unmarshal error", func(t *testing.T) {
		body := `{"type":"hello","payload":`
		buf := make([]byte, 4, 4+len(body))
		binary.BigEndian.PutUint32(buf, uint32(len(body)))
		buf = append(buf, body...)
		msg, err := ReadMessage(&stubConn{reader: bytes.NewReader(buf)})
		if err == nil || msg != nil || !strings.Contains(err.Error(), "unmarshal:") {
			t.Fatalf("msg=%v err=%v, want unmarshal error", msg, err)
		}
	})
}

func TestReadMessageMultipleFramesFromSingleStream(t *testing.T) {
	var wire bytes.Buffer
	w := &stubConn{writeFunc: wire.Write}
	msgs := []*Message{
		{Type: MsgHello, Payload: json.RawMessage(`{"name":"n1"}`)},
		{Type: MsgFileList, Payload: json.RawMessage(`{"files":[{"name":"a.txt","hash":"h1","size":7}]}`)},
		{Type: MsgFileDone, Payload: json.RawMessage(`{"name":"a.txt"}`)},
	}
	for _, m := range msgs {
		if err := WriteMessage(w, m); err != nil {
			t.Fatalf("WriteMessage: %v", err)
		}
	}

	r := &stubConn{reader: &wire}
	for i, want := range msgs {
		got, err := ReadMessage(r)
		if err != nil {
			t.Fatalf("ReadMessage #%d: %v", i, err)
		}
		if got.Type != want.Type || string(got.Payload) != string(want.Payload) {
			t.Fatalf("frame %d = type %q payload %s, want type %q payload %s", i, got.Type, got.Payload, want.Type, want.Payload)
		}
	}
	if wire.Len() != 0 {
		t.Fatalf("%d unread trailing bytes after 3 frames", wire.Len())
	}
	if _, err := ReadMessage(r); !errors.Is(err, io.EOF) {
		t.Fatalf("fourth ReadMessage err = %v, want io.EOF", err)
	}
}

func TestWriteMessageWriteFailuresAndBadCounts(t *testing.T) {
	msg := &Message{Type: MsgHello, Payload: json.RawMessage(`{"name":"peer"}`)}

	t.Run("write count beyond slice length rejected", func(t *testing.T) {
		err := WriteMessage(&stubConn{writeFunc: func(p []byte) (int, error) {
			return len(p) + 1, nil
		}}, msg)
		if err == nil || !strings.Contains(err.Error(), "invalid write count") {
			t.Fatalf("err = %v, want invalid write count error", err)
		}
	})

	t.Run("negative write count rejected", func(t *testing.T) {
		err := WriteMessage(&stubConn{writeFunc: func(p []byte) (int, error) {
			return -1, nil
		}}, msg)
		if err == nil || !strings.Contains(err.Error(), "invalid write count") {
			t.Fatalf("err = %v, want invalid write count error", err)
		}
	})

	t.Run("partial write with error stops and returns error", func(t *testing.T) {
		errBoom := errors.New("connection reset")
		calls := 0
		err := WriteMessage(&stubConn{writeFunc: func(p []byte) (int, error) {
			calls++
			if len(p) < 3 {
				t.Fatalf("unexpected tiny write buffer %d", len(p))
			}
			return 3, errBoom
		}}, msg)
		if !errors.Is(err, errBoom) {
			t.Fatalf("err = %v, want errBoom", err)
		}
		if calls != 1 {
			t.Fatalf("Write called %d times after error, want 1", calls)
		}
	})
}

func TestWriteMessageNilPayloadAndInvalidRawJSON(t *testing.T) {
	t.Run("nil payload marshals as JSON null", func(t *testing.T) {
		var buf bytes.Buffer
		if err := WriteMessage(&stubConn{writeFunc: buf.Write}, &Message{Type: MsgHello}); err != nil {
			t.Fatalf("WriteMessage: %v", err)
		}
		got, err := ReadMessage(&stubConn{reader: &buf})
		if err != nil {
			t.Fatalf("ReadMessage: %v", err)
		}
		if got.Type != MsgHello || string(got.Payload) != "null" {
			t.Fatalf("got type=%q payload=%s, want hello/null", got.Type, got.Payload)
		}
	})

	t.Run("invalid RawMessage fails marshal without writing", func(t *testing.T) {
		wrote := false
		err := WriteMessage(&stubConn{writeFunc: func(p []byte) (int, error) {
			wrote = true
			return len(p), nil
		}}, &Message{Type: MsgHello, Payload: json.RawMessage(`{"name":`)})
		if err == nil {
			t.Fatal("expected marshal error for invalid RawMessage")
		}
		if wrote {
			t.Fatal("bytes written to connection despite marshal failure")
		}
	})
}

func TestWriteMessageExactMaxMessageSizeAccepted(t *testing.T) {
	probe, err := json.Marshal(&Message{Type: MsgFileData, Payload: json.RawMessage(`""`)})
	if err != nil {
		t.Fatalf("marshal probe: %v", err)
	}
	overhead := len(probe) - 2
	innerLen := maxMessageSize - overhead - 2
	if innerLen <= 0 {
		t.Fatal("computed inner length must be positive")
	}
	raw := make([]byte, innerLen+2)
	raw[0] = '"'
	for i := 1; i <= innerLen; i++ {
		raw[i] = 'a'
	}
	raw[len(raw)-1] = '"'

	total := 0
	conn := &stubConn{writeFunc: func(p []byte) (int, error) {
		if total == 0 {
			if len(p) < 4 {
				t.Fatalf("first write too short for header: %d", len(p))
			}
			if hdr := binary.BigEndian.Uint32(p[:4]); hdr != maxMessageSize {
				t.Fatalf("frame length prefix = %d, want %d", hdr, maxMessageSize)
			}
		}
		total += len(p)
		return len(p), nil
	}}

	if err := WriteMessage(conn, &Message{Type: MsgFileData, Payload: json.RawMessage(raw)}); err != nil {
		t.Fatalf("WriteMessage at exact max size: %v", err)
	}
	if total != maxMessageSize+4 {
		t.Fatalf("total bytes written = %d, want %d", total, maxMessageSize+4)
	}
}

func TestSendPayloadRoundTrips(t *testing.T) {
	cases := []struct {
		name    string
		msgType MessageType
		want    interface{}
	}{
		{"hello", MsgHello, &HelloPayload{Name: "node-ü-1"}},
		{"file list populated", MsgFileList, &FileListPayload{Files: []FileInfo{
			{Name: "b.txt", Hash: "deadbeef", Size: 12345},
			{Name: "empty", Hash: "0", Size: 0},
		}}},
		{"file list nil files", MsgFileList, &FileListPayload{}},
		{"file request", MsgFileRequest, &FileRequestPayload{Name: "sub/file name.txt"}},
		{"file data binary", MsgFileData, &FileDataPayload{
			Name: "bin.dat",
			Data: []byte{0x00, 0x01, 0x7f, 0x80, 0xfe, 0xff},
			Size: 6,
		}},
		{"file done", MsgFileDone, &FileDonePayload{Name: "done.txt"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var wire bytes.Buffer
			if err := SendPayload(&stubConn{writeFunc: wire.Write}, tc.msgType, tc.want); err != nil {
				t.Fatalf("SendPayload: %v", err)
			}
			got, err := ReadMessage(&stubConn{reader: &wire})
			if err != nil {
				t.Fatalf("ReadMessage: %v", err)
			}
			if wire.Len() != 0 {
				t.Fatalf("leftover %d unread bytes", wire.Len())
			}
			if got.Type != tc.msgType {
				t.Fatalf("Type = %q, want %q", got.Type, tc.msgType)
			}
			dest := reflect.New(reflect.TypeOf(tc.want).Elem()).Interface()
			if err := json.Unmarshal(got.Payload, dest); err != nil {
				t.Fatalf("unmarshal payload: %v", err)
			}
			if !reflect.DeepEqual(dest, tc.want) {
				t.Fatalf("decoded payload = %#v, want %#v", dest, tc.want)
			}
		})
	}
}

func TestSendPayloadErrorsPropagate(t *testing.T) {
	t.Run("unmarshalable payload writes nothing", func(t *testing.T) {
		wrote := false
		err := SendPayload(&stubConn{writeFunc: func(p []byte) (int, error) {
			wrote = true
			return len(p), nil
		}}, MsgHello, make(chan int))
		if err == nil {
			t.Fatal("expected error marshaling channel payload")
		}
		if wrote {
			t.Fatal("bytes written despite payload marshal error")
		}
	})

	t.Run("connection write error returned", func(t *testing.T) {
		err := SendPayload(&stubConn{writeFunc: func(p []byte) (int, error) {
			return 0, io.ErrClosedPipe
		}}, MsgHello, HelloPayload{Name: "x"})
		if !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("err = %v, want io.ErrClosedPipe", err)
		}
	})
}
