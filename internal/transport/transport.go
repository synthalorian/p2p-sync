package transport

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
)

type MessageType string

const (
	MsgHello       MessageType = "hello"
	MsgFileList    MessageType = "file_list"
	MsgFileRequest MessageType = "file_request"
	MsgFileData    MessageType = "file_data"
	MsgFileDone    MessageType = "file_done"

	maxMessageSize = 64 << 20
)

type Message struct {
	Type    MessageType     `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

type HelloPayload struct {
	Name string `json:"name"`
}

type FileInfo struct {
	Name string `json:"name"`
	Hash string `json:"hash"`
	Size int64  `json:"size"`
}

type FileListPayload struct {
	Files []FileInfo `json:"files"`
}

type FileRequestPayload struct {
	Name string `json:"name"`
}

type FileDataPayload struct {
	Name string `json:"name"`
	Data []byte `json:"data"`
	Size int64  `json:"size"`
}

type FileDonePayload struct {
	Name string `json:"name"`
}

func ReadMessage(conn net.Conn) (*Message, error) {
	var length uint32
	if err := binary.Read(conn, binary.BigEndian, &length); err != nil {
		return nil, fmt.Errorf("read length: %w", err)
	}
	if length == 0 || length > maxMessageSize {
		return nil, fmt.Errorf("invalid message length %d", length)
	}
	buf := make([]byte, length)
	if _, err := io.ReadFull(conn, buf); err != nil {
		return nil, fmt.Errorf("read payload: %w", err)
	}
	var msg Message
	if err := json.Unmarshal(buf, &msg); err != nil {
		return nil, fmt.Errorf("unmarshal: %w", err)
	}
	return &msg, nil
}

func WriteMessage(conn net.Conn, msg *Message) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	if len(data) > maxMessageSize {
		return fmt.Errorf("message size %d exceeds maximum %d", len(data), maxMessageSize)
	}
	frame := make([]byte, 4+len(data))
	binary.BigEndian.PutUint32(frame[:4], uint32(len(data)))
	copy(frame[4:], data)
	for len(frame) > 0 {
		n, err := conn.Write(frame)
		if n < 0 || n > len(frame) {
			return fmt.Errorf("invalid write count %d", n)
		}
		frame = frame[n:]
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}

func SendPayload(conn net.Conn, msgType MessageType, payload interface{}) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	msg := &Message{
		Type:    msgType,
		Payload: json.RawMessage(data),
	}
	return WriteMessage(conn, msg)
}
