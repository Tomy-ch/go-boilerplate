package awsclient

import (
	"bytes"
	"testing"

	"github.com/aws/smithy-go/logging"
	"github.com/stretchr/testify/assert"
)

func Test_newSDKLogger(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("SDK の既定と同じ見出しで、渡した先へ書く", func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer
			newSDKLogger(&out).Logf(logging.Warn, "retrying")

			assert.Regexp(t, `^SDK .* WARN retrying\n$`, out.String())
		})
	})
}

func Test_sdkLogger_Logf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("警告は、埋め込む値を除いて書く", func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer
			newSDKLogger(&out).Logf(logging.Warn, "failed to parse %v, url %q, wait %.2f", "responsemark", "responsemark", 1.5)

			assert.Contains(t, out.String(), "failed to parse (omitted), url (omitted), wait (omitted)")
			assert.NotContains(t, out.String(), "responsemark")
		})

		t.Run("debug は書かない", func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer
			newSDKLogger(&out).Logf(logging.Debug, "Request\n%v", "requestmark")

			assert.Empty(t, out.String())
		})
	})
}
