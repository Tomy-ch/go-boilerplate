package main

import "testing"

func Test_serveRun(t *testing.T) {
	t.Run("異常系", func(t *testing.T) {
		t.Run("設定が壊れていると、読み込みのエラーを包まずに返す", func(t *testing.T) {
			restoreEnvAfterTest(t)
			t.Setenv("APP_SHUTDOWN_TIMEOUT", "not-a-duration")

			requireConfigLoadError(t, serveRun(nil, nil))
		})
	})
}
