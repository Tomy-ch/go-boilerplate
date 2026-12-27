package pgverify

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestParseTestLog(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("試験とパッケージの結果を分けて読む", func(t *testing.T) {
			t.Parallel()
			log := ParseTestLog([]byte(`{"Action":"start","Package":"p"}
			{"Action":"run","Package":"p","Test":"TestA"}
			{"Action":"pass","Package":"p","Test":"TestA"}
			{"Action":"run","Package":"p","Test":"TestB"}
			{"Action":"build-output","ImportPath":"p"}
			{"Action":"pass","Package":"p"}
			`))
			assert.Equal(t, map[string]string{"TestA": actionPass, "TestB": ""}, log.tests)
			assert.Equal(t, map[string]string{"p": actionPass}, log.packages)
			assert.True(t, log.Healthy())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別のパッケージに同じ名前の試験があれば異常とする", func(t *testing.T) {
			t.Parallel()
			log := ParseTestLog([]byte(`{"Action":"run","Package":"p","Test":"TestA"}
{"Action":"pass","Package":"q","Test":"TestA"}
{"Action":"pass","Package":"p"}
{"Action":"pass","Package":"q"}
`))
			assert.False(t, log.Healthy())
		})

		t.Run("途中で切れた行があれば、読めた分を残して異常とする", func(t *testing.T) {
			t.Parallel()
			log := ParseTestLog([]byte("{\"Action\":\"pass\",\"Package\":\"p\",\"Test\":\"TestA\"}\n{\"Action\":\"pa"))
			assert.Equal(t, actionPass, log.tests["TestA"])
			assert.False(t, log.Healthy())
		})
	})
}

func TestTestLog_Healthy(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべてのパッケージが正常に終わっていれば真", func(t *testing.T) {
			t.Parallel()
			assert.True(t, passedLog().Healthy())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("パッケージの結果が 1 件も無ければ偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, TestLog{}.Healthy())
		})

		t.Run("失敗したパッケージがあれば偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, TestLog{packages: map[string]string{"a": actionPass, "b": actionFail}}.Healthy())
		})

		t.Run("パッケージが成功でも、失敗した試験があれば偽", func(t *testing.T) {
			t.Parallel()
			log := passedLog()
			log.tests["TestX"] = actionFail
			assert.False(t, log.Healthy())
		})

		t.Run("始まったまま終わっていないパッケージがあれば偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, TestLog{packages: map[string]string{"a": ""}}.Healthy())
		})

		t.Run("読めない行があれば偽", func(t *testing.T) {
			t.Parallel()
			log := passedLog()
			log.broken = true
			assert.False(t, log.Healthy())
		})
	})
}

func Test_addTestEvent(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗の後に成功が来ても、失敗のままにする", func(t *testing.T) {
			t.Parallel()
			log := ParseTestLog(nil)
			addTestEvent(&log, "p", "T", actionFail)
			addTestEvent(&log, "p", "T", actionPass)
			assert.Equal(t, actionFail, log.tests["T"])
		})

		t.Run("成功の後にもう一度始まれば、終わるまで成功としない", func(t *testing.T) {
			t.Parallel()
			log := ParseTestLog(nil)
			addTestEvent(&log, "p", "T", actionPass)
			addTestEvent(&log, "p", "T", actionRun)
			addTestEvent(&log, "p", "", actionPass)
			addTestEvent(&log, "p", "", actionStart)
			assert.Empty(t, log.tests["T"])
			assert.False(t, log.Healthy())
		})

		t.Run("成功と失敗のほかの行は、結果を変えない", func(t *testing.T) {
			t.Parallel()
			log := ParseTestLog(nil)
			addTestEvent(&log, "p", "T", actionPass)
			addTestEvent(&log, "p", "T", "output")
			assert.Equal(t, actionPass, log.tests["T"])
		})

		t.Run("パッケージの無い行は無視する", func(t *testing.T) {
			t.Parallel()
			log := ParseTestLog(nil)
			addTestEvent(&log, "", "T", actionPass)
			assert.Empty(t, log.tests)
			assert.Empty(t, log.packages)
		})
	})
}

func TestTestLog_failed(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗した試験だけを名前の順に返す", func(t *testing.T) {
			t.Parallel()
			log := TestLog{tests: map[string]string{"B": actionFail, "A": actionFail, "C": actionPass, "D": ""}}
			assert.Equal(t, []string{"A", "B"}, log.failed())
		})
	})
}
