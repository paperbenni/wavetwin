package web

import (
	"net/http"

	fw "go.laravel.com/web"
)

// NotFound renders the Inertia error page for unknown routes.
func NotFound(r *fw.Request) *fw.Response {
	return renderErrorPage(r, http.StatusNotFound, http.StatusText(http.StatusNotFound))
}
