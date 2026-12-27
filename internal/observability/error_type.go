package observability

import semconv "go.opentelemetry.io/otel/semconv/v1.37.0"

// ErrorType は、err について計装が error.type 属性に記録する値を返します。
func ErrorType(err error) string {
	return semconv.ErrorType(err).Value.AsString()
}
