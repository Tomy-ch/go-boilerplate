package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go-boilerplate/pkg/xerrors"
)

const (
	userID      = "099bfa4f-4e6f-586d-af12-9bfce82cc552"
	eventType   = "user.withdrawn.v1"
	workerName  = "withdrawal-archive"
	apiURL      = "http://127.0.0.1:8080"
	eventFilter = "aggregate_id = '" + userID + "' AND event_type = '" + eventType + "' AND delivery_channel = 'http'"
	objectKey   = "withdrawals/" + userID + ".json"
)

var (
	errProcessExited                = xerrors.New("検査中に実プロセスが終了しました")
	errUnexpectedHTTPStatus         = xerrors.New("応答ステータスが期待値と一致しません")
	errInvalidInitialState          = xerrors.New("退会前に対象ユーザーが未退会で outbox が空である必要があります")
	errArchiveMismatch              = xerrors.New("証跡キーまたは本文が一致しません")
	errDeliveryMismatch             = xerrors.New("初回配送と outbox の内容が一致しません")
	errRepeatedDeliveryID           = xerrors.New("再投入の配送 ID が区別できません")
	errDirtyBucket                  = xerrors.New("初期バケットが空ではありません")
	errWorkerAck                    = xerrors.New("worker の Ack が失敗しました")
	errDeniedWithdrawalChangedState = xerrors.New("未認証の退会要求がユーザー状態または outbox を変更しました")
	errEventSkipped                 = xerrors.New("退会イベントがスキップされました")
)

type process struct {
	name string
	done chan struct{}
	err  error
}

type journey struct {
	ctx       context.Context
	binary    string
	baseURL   string
	dir       string
	processes []*process
}

type delivery struct {
	MessageId         string                      `json:"MessageId"`
	Body              string                      `json:"Body"`
	ReceiptHandle     string                      `json:"ReceiptHandle"`
	MessageAttributes map[string]messageAttribute `json:"MessageAttributes"`
}

type messageAttribute struct {
	DataType    string `json:"DataType"`
	StringValue string `json:"StringValue"`
}

func main() {
	if err := run((*journey).check); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(check func(*journey) error) error {
	dir, err := os.MkdirTemp("", "withdrawal-journey-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	j := &journey{ctx: ctx, dir: dir, binary: "./bin/journey-app", baseURL: apiURL}
	defer func() {
		cancel()
		for _, p := range j.processes {
			<-p.done
		}
	}()
	return check(j)
}

func (j *journey) start(name, port string, args ...string) error {
	logFile, err := os.Create(filepath.Join(j.dir, name+".log"))
	if err != nil {
		return err
	}
	defer logFile.Close()
	cmd := exec.CommandContext(j.ctx, j.binary, args...)
	cmd.Env = append(os.Environ(), "METRICS_PORT="+port)
	cmd.Stdout, cmd.Stderr = logFile, logFile
	if err := cmd.Start(); err != nil {
		return xerrors.Wrap(err, name+" の起動")
	}
	p := &process{name: name, done: make(chan struct{})}
	j.processes = append(j.processes, p)
	go func() { p.err = cmd.Wait(); close(p.done) }()
	return nil
}

func (j *journey) until(stage string, probe func(context.Context) (bool, error)) error {
	ctx, cancel := context.WithTimeout(j.ctx, 45*time.Second)
	defer cancel()
	for {
		for _, p := range j.processes {
			select {
			case <-p.done:
				return xerrors.Wrap(errProcessExited, fmt.Sprintf("%s: %s (%v)", stage, p.name, p.err))
			default:
			}
		}
		ok, err := probe(ctx)
		if err != nil {
			return xerrors.Wrap(err, stage)
		}
		if ok {
			return nil
		}
		select {
		case <-ctx.Done():
			return xerrors.Wrap(ctx.Err(), stage)
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func query(ctx context.Context, sql string) (string, error) {
	cmd := exec.CommandContext(
		ctx, "docker", "exec", os.Getenv("POSTGRES_CONTAINER"), "psql", "-XAt", "-v", "ON_ERROR_STOP=1",
		"-U", "postgres", "-d", "test", "-c", sql,
	)
	out, err := cmd.Output()
	return strings.TrimSuffix(string(out), "\n"), err
}

func (j *journey) request(ctx context.Context, method, path, token string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, method, j.baseURL+path, nil)
	if err != nil {
		return 0, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, err = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, err
}

func (j *journey) withdraw() (string, string, error) {
	var readinessStatus int
	var readinessErr error
	if err := j.until("API readiness", func(ctx context.Context) (bool, error) {
		readinessStatus, readinessErr = j.request(ctx, http.MethodGet, "/ready", "")
		return readinessErr == nil && readinessStatus == http.StatusOK, nil
	}); err != nil {
		return "", "", xerrors.Wrap(err, fmt.Sprintf("最終 /ready: HTTP %d (%v)", readinessStatus, readinessErr))
	}
	const activeUser = "SELECT EXISTS (SELECT 1 FROM users WHERE id='" + userID + "' AND deleted_at IS NULL)"
	const untouchedUser = activeUser + ", NOT EXISTS (SELECT 1 FROM outbox WHERE " + eventFilter + ")"
	initial, err := query(j.ctx, untouchedUser)
	if err != nil {
		return "", "", xerrors.Wrap(err, "退会前の状態を取得")
	}
	if initial != "t|t" {
		return "", "", errInvalidInitialState
	}

	path := "/v1/users/" + userID
	status, err := j.request(j.ctx, http.MethodDelete, path, "")
	if err != nil {
		return "", "", xerrors.Wrap(err, "未認証の退会要求")
	}
	if status != http.StatusUnauthorized {
		return "", "", xerrors.Wrap(errUnexpectedHTTPStatus, fmt.Sprintf("未認証の退会 HTTP %d (期待値 %d)", status, http.StatusUnauthorized))
	}
	afterDenial, err := query(j.ctx, untouchedUser)
	if err != nil {
		return "", "", xerrors.Wrap(err, "未認証の退会後の状態を取得")
	}
	if afterDenial != initial {
		return "", "", errDeniedWithdrawalChangedState
	}
	status, err = j.request(j.ctx, http.MethodDelete, path, "debug:"+userID)
	if err != nil {
		return "", "", xerrors.Wrap(err, "認証済みの退会要求")
	}
	if status != http.StatusNoContent {
		return "", "", xerrors.Wrap(errUnexpectedHTTPStatus, fmt.Sprintf("認証済みの退会 HTTP %d (期待値 %d)", status, http.StatusNoContent))
	}
	sql := `SELECT json_build_object('id', message_id, 'body', payload::text)
FROM outbox
JOIN users ON users.id::text = outbox.aggregate_id
WHERE ` + eventFilter + `
  AND status = 'pending'
  AND payload->>'userId' = users.id::text
  AND abs(extract(epoch FROM users.deleted_at - (payload->>'deletedAt')::timestamptz)) < 0.000002`
	raw, err := query(j.ctx, sql)
	if err != nil {
		return "", "", err
	}
	var row struct {
		ID   string `json:"id"`
		Body string `json:"body"`
	}
	if err := json.Unmarshal([]byte(raw), &row); err != nil {
		return "", "", xerrors.Wrap(err, "退会と一致する pending 行が1件必要です")
	}
	return row.ID, row.Body, nil
}

func awsCLI(ctx context.Context, endpoint, service string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "aws", append([]string{"--endpoint-url", endpoint, "--output", "json", service}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		return nil, xerrors.Wrap(err, service+" "+args[0])
	}
	return out, nil
}

func queue(ctx context.Context, operation string, args ...string) ([]byte, error) {
	params := append([]string{operation, "--queue-url", os.Getenv("CONSUMER_QUEUE_URL")}, args...)
	return awsCLI(ctx, os.Getenv("ENDPOINT_CONSUMER_QUEUE"), "sqs", params...)
}

func (j *journey) receive(id, body string) (delivery, error) {
	var msg delivery
	err := j.until("初回配送", func(ctx context.Context) (bool, error) {
		data, err := queue(ctx, "receive-message", "--wait-time-seconds", "2", "--max-number-of-messages", "1", "--message-attribute-names", "All")
		if err != nil {
			return false, err
		}
		var envelope struct {
			Messages []delivery `json:"Messages"`
		}
		if len(bytes.TrimSpace(data)) == 0 {
			return false, nil
		}
		if err := json.Unmarshal(data, &envelope); err != nil {
			return false, err
		}
		if len(envelope.Messages) == 0 {
			return false, nil
		}
		msg = envelope.Messages[0]
		if msg.MessageId == "" || msg.ReceiptHandle == "" || msg.Body != body ||
			msg.MessageAttributes["event_type"].StringValue != eventType || msg.MessageAttributes["message_id"].StringValue != id {
			return false, errDeliveryMismatch
		}
		_, err = queue(ctx, "change-message-visibility", "--receipt-handle", msg.ReceiptHandle, "--visibility-timeout", "0")
		return err == nil, err
	})
	return msg, err
}

func replay(ctx context.Context, msg delivery) (string, error) {
	attrs, err := json.Marshal(msg.MessageAttributes)
	if err != nil {
		return "", err
	}
	data, err := queue(ctx, "send-message", "--message-body", msg.Body, "--message-attributes", string(attrs))
	if err != nil {
		return "", err
	}
	var result struct {
		MessageId string `json:"MessageId"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return "", err
	}
	if result.MessageId == "" || result.MessageId == msg.MessageId {
		return "", errRepeatedDeliveryID
	}
	return result.MessageId, nil
}

func completed(logData, id string) (bool, error) {
	found := false
	for _, line := range strings.Split(logData, "\n") {
		cols := strings.Split(line, "\t")
		if len(cols) < 6 {
			continue
		}
		logger, message := cols[2], cols[4]
		if logger == "worker.ack" && message == "ack error" {
			return false, errWorkerAck
		}
		if message != "message processed" && message != "skipped a message of another event type" {
			continue
		}
		var fields struct {
			Worker string `json:"worker_name"`
			ID     string `json:"message_id"`
		}
		if err := json.Unmarshal([]byte(cols[5]), &fields); err != nil {
			continue
		}
		if id == "" || fields.ID != id {
			continue
		}
		if logger == workerName && message == "skipped a message of another event type" {
			return false, errEventSkipped
		}
		if logger == "worker.process" && message == "message processed" && fields.Worker == workerName {
			found = true
		}
	}
	return found, nil
}

func (j *journey) keys() (keys []string, err error) {
	data, err := awsCLI(j.ctx, os.Getenv("ENDPOINT_OBJECT_STORAGE"), "s3api", "list-objects-v2",
		"--bucket", os.Getenv("OBJECT_STORAGE_BUCKET"), "--query", "Contents[].Key")
	if err != nil {
		return nil, err
	}
	err = json.Unmarshal(data, &keys)
	return keys, err
}

func archiveMatches(keys []string, body, expected []byte) bool {
	return slices.Equal(keys, []string{objectKey}) && len(expected) > 0 && bytes.Equal(body, expected)
}

func (j *journey) verifyArchive(id, body string) error {
	if err := j.until("worker "+id, func(_ context.Context) (bool, error) {
		logData, err := os.ReadFile(filepath.Join(j.dir, "worker.log"))
		if err != nil {
			return false, err
		}
		return completed(string(logData), id)
	}); err != nil {
		return err
	}
	keys, err := j.keys()
	if err != nil {
		return err
	}
	dest := filepath.Join(j.dir, "archive.json")
	_, err = awsCLI(j.ctx, os.Getenv("ENDPOINT_OBJECT_STORAGE"), "s3api", "get-object",
		"--bucket", os.Getenv("OBJECT_STORAGE_BUCKET"), "--key", objectKey, dest)
	if err != nil {
		return err
	}
	actual, err := os.ReadFile(dest)
	if err != nil {
		return err
	}
	if !archiveMatches(keys, actual, []byte(body)) {
		return xerrors.Wrap(errArchiveMismatch, "配送 "+id)
	}
	fmt.Fprintf(os.Stdout, "配送 %s 完了: %s 1件 SHA-256 %x\n", id, objectKey, sha256.Sum256(actual))
	return nil
}

func (j *journey) check() error {
	keys, err := j.keys()
	if err != nil {
		return err
	}
	if len(keys) != 0 {
		return errDirtyBucket
	}
	if err := j.start("api", "6060", "serve"); err != nil {
		return err
	}
	id, body, err := j.withdraw()
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stdout, "退会 HTTP 401/204、outbox %s pending\n", id)
	if err := j.start("relay", "6061", "outbox-relay", "--channel=http"); err != nil {
		return err
	}
	if err := j.until("outbox publish", func(ctx context.Context) (bool, error) {
		status, err := query(ctx, "SELECT message_id FROM outbox WHERE "+eventFilter+" AND status='published' AND published_at IS NOT NULL")
		return status == id, err
	}); err != nil {
		return err
	}
	fmt.Fprintf(os.Stdout, "outbox %s published\n", id)
	msg, err := j.receive(id, body)
	if err != nil {
		return err
	}
	if err := j.start("worker", "6062", "worker", workerName); err != nil {
		return err
	}
	if err := j.verifyArchive(msg.MessageId, msg.Body); err != nil {
		return err
	}
	replayID, err := replay(j.ctx, msg)
	if err != nil {
		return err
	}
	return j.verifyArchive(replayID, msg.Body)
}
