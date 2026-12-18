package management

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/benwiebe/udb-core/internal/config"
)

func registerPlaylists(mux *http.ServeMux, lookup func() *config.ScheduleEditor) {
	mux.HandleFunc("GET /api/playlists", func(w http.ResponseWriter, _ *http.Request) {
		editor := lookup()
		if editor == nil {
			writeError(w, http.StatusServiceUnavailable, "Playlists will be available when UDB finishes starting.")
			return
		}
		view, revision, err := editor.Playlists()
		writeConfigEdit(w, view, revision, err)
	})
	mux.HandleFunc("PUT /api/playlists", func(w http.ResponseWriter, r *http.Request) {
		var edit config.PlaylistSettings
		if !readMutation(w, r, 256*1024, &edit) {
			return
		}
		editor := lookup()
		if editor == nil {
			writeError(w, http.StatusServiceUnavailable, "Playlists will be available when UDB finishes starting.")
			return
		}
		if edit.Playlists == nil {
			writeError(w, http.StatusBadRequest, "Include the list of playlists in the edit.")
			return
		}
		expected := r.Header.Get("If-Match")
		if expected == "" {
			writeError(w, http.StatusPreconditionRequired, "Reload the playlists before saving changes.")
			return
		}
		view, revision, err := editor.SavePlaylists(r.Context(), expected, edit)
		writeConfigEdit(w, view, revision, err)
	})
}

func writeConfigEdit(w http.ResponseWriter, view any, revision string, err error) {
	switch {
	case err == nil:
		w.Header().Set("ETag", revision)
		writeJSON(w, http.StatusOK, view)
	case errors.Is(err, config.ErrConfigChanged):
		writeError(w, http.StatusPreconditionFailed, err.Error())
	case errors.Is(err, config.ErrConfigRestart), errors.Is(err, config.ErrConfigUnreadable):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, config.ErrPlaylistInvalid), errors.Is(err, config.ErrBoardInvalid):
		writeError(w, http.StatusUnprocessableEntity, err.Error())
	default:
		slog.Error("could not save config", "err", err)
		writeError(w, http.StatusInternalServerError, "Could not save config.json. Check the UDB log and the config directory permissions.")
	}
}
