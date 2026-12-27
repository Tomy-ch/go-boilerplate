package pgverify

import (
	"bytes"
	"encoding/json"
)

const (
	actionPass = "pass"
	actionFail = "fail"
)

// TestLog は、go test -json の出力から読んだ、試験とパッケージごとの結果です。
type TestLog struct {
	tests    map[string]string
	packages map[string]string
	broken   bool
}

// ParseTestLog は b を読みます。読めない行があっても残りを読み、そのログの Healthy は false になります。
func ParseTestLog(b []byte) TestLog {
	log := TestLog{tests: map[string]string{}, packages: map[string]string{}}
	for raw := range bytes.Lines(b) {
		var line struct {
			Action  string `json:"Action"`
			Package string `json:"Package"`
			Test    string `json:"Test"`
		}
		if err := json.Unmarshal(raw, &line); err != nil {
			log.broken = true
			continue
		}
		log.add(line.Package, line.Test, line.Action)
	}
	return log
}

// Healthy は、すべてのパッケージが成功で終わった記録があるかを返します。
func (l TestLog) Healthy() bool {
	for _, action := range l.packages {
		if action != actionPass {
			return false
		}
	}
	return len(l.packages) > 0 && !l.broken
}

func (l TestLog) add(pkg, test, action string) {
	if pkg == "" {
		return
	}
	results, name := l.packages, pkg
	if test != "" {
		results, name = l.tests, test
	}
	last := results[name]
	if action == actionFail || (action == actionPass && last != actionFail) {
		last = action
	}
	results[name] = last
}
