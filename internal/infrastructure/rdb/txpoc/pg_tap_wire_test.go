package txpoc

import (
	"encoding/binary"
	"io"
	"net"
	"strings"

	"go-boilerplate/internal/infrastructure/rdb/testkit/pgrelay"
	"go-boilerplate/pkg/xerrors"
)

const (
	cancelRequestCode = 80877102
	sslRequestCode    = 80877103
	gssEncRequestCode = 80877104
	maxStartupLength  = 10000
	startupHeaderLen  = 8
	messageHeaderLen  = 5
)

var errStartupTooLong = xerrors.New("startup message too long")

func readStartup(c net.Conn) ([]byte, uint32, error) {
	head := make([]byte, startupHeaderLen)
	if _, err := io.ReadFull(c, head); err != nil {
		return nil, 0, err
	}
	length := binary.BigEndian.Uint32(head[:4])
	if length < startupHeaderLen || length > maxStartupLength {
		return nil, 0, errStartupTooLong
	}
	msg := make([]byte, length)
	copy(msg, head)
	if _, err := io.ReadFull(c, msg[startupHeaderLen:]); err != nil {
		return nil, 0, err
	}
	return msg, binary.BigEndian.Uint32(head[4:8]), nil
}

func readMessage(c net.Conn) (byte, []byte, error) {
	head := make([]byte, messageHeaderLen)
	if _, err := io.ReadFull(c, head); err != nil {
		return 0, nil, err
	}
	length := binary.BigEndian.Uint32(head[1:5])
	msg := make([]byte, 1+int(length))
	copy(msg, head)
	if _, err := io.ReadFull(c, msg[messageHeaderLen:]); err != nil {
		return 0, nil, err
	}
	return head[0], msg, nil
}

func classifySQL(sql string) pgrelay.Command {
	s := strings.ToLower(strings.TrimSpace(sql))
	switch {
	case strings.HasPrefix(s, "begin"), strings.HasPrefix(s, "start transaction"):
		return pgrelay.CommandBegin
	case strings.HasPrefix(s, "commit"), s == "end":
		return pgrelay.CommandCommit
	case strings.HasPrefix(s, "rollback to"):
		return pgrelay.CommandSavepoint
	case strings.HasPrefix(s, "rollback"), s == "abort":
		return pgrelay.CommandRollback
	case strings.HasPrefix(s, "savepoint"), strings.HasPrefix(s, "release"):
		return pgrelay.CommandSavepoint
	default:
		return pgrelay.CommandOther
	}
}

func cString(b []byte) string {
	for i, c := range b {
		if c == 0 {
			return string(b[:i])
		}
	}
	return string(b)
}
