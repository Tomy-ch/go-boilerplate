package pgverify

import (
	"bytes"
	"encoding/json"
	"slices"
)

const (
	actionPass = "pass"
	actionFail = "fail"

	actionStart = "start"
	actionRun   = "run"
)

// TestLog は、go test -json の出力から読んだ、試験とパッケージごとの結果です。
type TestLog struct {
	tests    map[string]string
	owners   map[string]string
	packages map[string]string
	broken   bool
}

// ParseTestLog は b を読みます。読めない行や、2 つのパッケージに同じ名前の試験があっても残りを読み、そのログの
// Healthy は false になります。
func ParseTestLog(b []byte) TestLog {
	log := TestLog{tests: map[string]string{}, owners: map[string]string{}, packages: map[string]string{}}
	for raw := range bytes.Lines(b) {
		// 出力の項目名は大文字で始まりますが、encoding/json は大文字と小文字を区別せずに読みます。
		var line struct {
			Action  string `json:"action"`
			Package string `json:"package"`
			Test    string `json:"test"`
		}
		if err := json.Unmarshal(raw, &line); err != nil {
			log.broken = true
			continue
		}
		addTestEvent(&log, line.Package, line.Test, line.Action)
	}
	return log
}

// Healthy は、すべてのパッケージが成功で終わった記録があり、失敗した試験が無いかを返します。
func (l TestLog) Healthy() bool {
	for _, action := range l.packages {
		if action != actionPass {
			return false
		}
	}
	return len(l.packages) > 0 && !l.broken && len(l.failed()) == 0
}

func (l TestLog) failed() []string {
	var names []string
	for name, action := range l.tests {
		if action == actionFail {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

func addTestEvent(l *TestLog, pkg, test, action string) {
	if pkg == "" {
		return
	}
	results, name := l.packages, pkg
	if test != "" {
		results, name = l.tests, test
		if owner, ok := l.owners[test]; ok && owner != pkg {
			l.broken = true
		}
		l.owners[test] = pkg
	}
	last := results[name]
	if last == actionPass && (action == actionStart || action == actionRun) {
		last = ""
	}
	if action == actionFail || (action == actionPass && last != actionFail) {
		last = action
	}
	results[name] = last
}
