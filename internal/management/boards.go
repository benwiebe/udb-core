package management

import (
	"net/http"

	"github.com/benwiebe/udb-core/internal/config"
)

func registerBoards(mux *http.ServeMux, lookup func() *config.ScheduleEditor) {
	mux.HandleFunc("GET /api/boards", func(w http.ResponseWriter, _ *http.Request) {
		editor := lookup()
		if editor == nil {
			writeError(w, http.StatusServiceUnavailable, "Boards will be available when UDB finishes starting.")
			return
		}
		view, revision, err := editor.Boards()
		writeConfigEdit(w, view, revision, err)
	})
	mux.HandleFunc("PUT /api/boards", func(w http.ResponseWriter, r *http.Request) {
		var edit config.BoardSettings
		if !readMutation(w, r, 256*1024, &edit) {
			return
		}
		editor := lookup()
		if editor == nil {
			writeError(w, http.StatusServiceUnavailable, "Boards will be available when UDB finishes starting.")
			return
		}
		if edit.Boards == nil || edit.AlertBoards == nil || edit.Overrides == nil {
			writeError(w, http.StatusBadRequest, "Include the regular boards, alert boards, and override rules in the edit.")
			return
		}
		expected := r.Header.Get("If-Match")
		if expected == "" {
			writeError(w, http.StatusPreconditionRequired, "Reload the boards before saving changes.")
			return
		}
		view, revision, err := editor.SaveBoards(r.Context(), expected, edit)
		writeConfigEdit(w, view, revision, err)
	})
}
