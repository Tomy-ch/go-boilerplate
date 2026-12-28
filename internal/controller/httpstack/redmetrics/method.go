package redmetrics

import "net/http"

// methodOther は、標準でない HTTP メソッドに対する method label の値です。
const methodOther = "other"

// methodLabel は、標準の HTTP メソッドをそのまま返し、それ以外は other に丸めます。
// 任意のメソッドを送るクライアントが、時系列を増やせないようにするためです。
func methodLabel(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodConnect, http.MethodOptions, http.MethodTrace:
		return method
	default:
		return methodOther
	}
}
