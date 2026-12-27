package awsclient

import (
	"io"
	"regexp"

	"github.com/aws/smithy-go/logging"
)

// formatVerb は、SDK が渡す書式のうち、値を埋め込む部分です。
var formatVerb = regexp.MustCompile(`%[-+# 0-9.]*[a-zA-Z]`)

// sdkLogger は、AWS SDK の警告を、埋め込む値を除いて書くロガーです。
type sdkLogger struct {
	inner logging.Logger
}

// newSDKLogger は、w へ書く sdkLogger を返します。
func newSDKLogger(w io.Writer) sdkLogger {
	return sdkLogger{inner: logging.NewStandardLogger(w)}
}

// Logf は、警告の書式だけを書きます。値には相手が送った文字が入るため書きません。debug は、要求と応答の中身を含むため書きません。
func (l sdkLogger) Logf(classification logging.Classification, format string, _ ...any) {
	if classification != logging.Warn {
		return
	}
	l.inner.Logf(classification, "%s", formatVerb.ReplaceAllString(format, "(omitted)"))
}
