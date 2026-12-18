//go:build !webui

package management

import "net/http"

func webUI() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "Open the Vite dev server or build a UDB package to use the management UI.", http.StatusNotFound)
	})
}
