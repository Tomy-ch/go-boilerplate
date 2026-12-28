package redmetrics

import (
	"net/http"

	"github.com/labstack/echo/v5"
)

const methodOther = "other"

func methodLabel(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodConnect, http.MethodOptions, http.MethodTrace, echo.QUERY:
		return method
	default:
		return methodOther
	}
}
