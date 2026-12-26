package worker

import (
	"sync"

	"go-boilerplate/internal/usecase/boundary/worker"
)

type state struct {
	mu sync.Mutex

	name string
	done chan error
}

// NewState は、新しい State インスタンスを生成します。
func NewState() worker.State {
	return &state{}
}

// Set は、起動対象の worker 名と done チャネルを設定します。
func (s *state) Set(name string, done chan error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.name = name
	s.done = done
}

// Snapshot は、現在の起動対象と done チャネルをスナップショットとして取得します。
func (s *state) Snapshot() (string, chan error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.name, s.done
}
