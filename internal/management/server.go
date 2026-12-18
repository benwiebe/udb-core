package management

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-core/internal/scheduler"
)

const (
	defaultListen               = ":8081"
	unscheduledOverrideDuration = time.Hour
)

// Start opens a listener for the UI and its API. An empty listen value uses all interfaces.
func Start(ctx context.Context, listen string, power *scheduler.PowerController, playback *scheduler.PlaybackController, editor func() *config.ScheduleEditor) (func(), error) {
	address, err := listenAddress(listen)
	if err != nil {
		return nil, err
	}
	var listenerConfig net.ListenConfig
	listener, err := listenerConfig.Listen(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	server := &http.Server{
		Handler: newHandler(power, playback, editor), ReadTimeout: 5 * time.Second,
		WriteTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second,
	}
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("management server stopped", "err", err)
		}
	}()
	slog.Info("management server listening", "listen", listener.Addr().String())
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if server.Shutdown(ctx) != nil {
			_ = server.Close()
		}
	}, nil
}

func listenAddress(listen string) (string, error) {
	if listen == "" {
		return defaultListen, nil
	}
	host, port, err := net.SplitHostPort(listen)
	number, portErr := strconv.ParseUint(port, 10, 16)
	if err == nil && portErr == nil && number != 0 {
		if host == "" {
			return listen, nil
		}
		if ip, err := netip.ParseAddr(host); err == nil && (ip.IsUnspecified() || ip.IsLoopback() || ip.IsGlobalUnicast()) {
			return listen, nil
		}
	}
	return "", fmt.Errorf("management.listen must be :port or IP:port, got %q", listen)
}

// localHost is the IP and port reached by the TCP connection. A wildcard bind
// therefore accepts the Pi's current IPs without trusting a hostname supplied by the client.
func localHost(r *http.Request) string {
	local, _ := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	if local == nil {
		return ""
	}
	addr := local.AddrPort()
	host := netip.AddrPortFrom(addr.Addr().Unmap(), addr.Port()).String()
	if addr.Port() == 80 {
		host = strings.TrimSuffix(host, ":80")
	}
	return host
}

type powerStatus struct {
	DisplayOff       bool      `json:"displayOff"`
	DesiredOff       bool      `json:"desiredOff"`
	ScheduledOff     bool      `json:"scheduledOff"`
	TransitionFailed bool      `json:"transitionFailed"`
	Board            string    `json:"board,omitempty"`
	OverrideUntil    time.Time `json:"overrideUntil,omitzero"`
	NextTransition   time.Time `json:"nextTransition,omitzero"`
}

func newHandler(power *scheduler.PowerController, playback *scheduler.PlaybackController, editor func() *config.ScheduleEditor) http.Handler {
	mux := http.NewServeMux()
	writeStatus := func(w http.ResponseWriter, _ *http.Request) {
		view := struct {
			powerStatus
			Playback *scheduler.PlaybackStatus `json:"playback,omitempty"`
		}{powerStatus: powerStatus(power.Status())}
		if playback != nil {
			current := playback.Status()
			view.Playback = &current
		}
		writeJSON(w, http.StatusOK, view)
	}
	mux.HandleFunc("GET /api/status", writeStatus)
	if playback != nil {
		mux.HandleFunc("PUT /api/playback", func(w http.ResponseWriter, r *http.Request) {
			var req scheduler.PlaybackRequest
			if !readMutation(w, r, 1024, &req) {
				return
			}
			current := power.Status()
			switch err := playback.Set(req, !current.DisplayOff && !current.DesiredOff); {
			case err == nil:
				writeStatus(w, r)
			case errors.Is(err, scheduler.ErrPlaybackUnavailable), errors.Is(err, scheduler.ErrPlaybackConflict):
				writeError(w, http.StatusConflict, err.Error())
			default:
				writeError(w, http.StatusBadRequest, err.Error())
			}
		})
	}
	if editor != nil {
		registerPlaylists(mux, editor)
		registerBoards(mux, editor)
	}
	mux.HandleFunc("PUT /api/power/override", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Mode string `json:"mode"`
		}
		if !readMutation(w, r, 1024, &body) {
			return
		}
		var mode scheduler.PowerOverride
		switch body.Mode {
		case "wake":
			mode = scheduler.ForceAwake
		case "sleep":
			mode = scheduler.ForceAsleep
		case "schedule":
			mode = scheduler.FollowSchedule
		default:
			writeError(w, http.StatusBadRequest, "Choose wake, sleep, or schedule.")
			return
		}
		_, err := power.SetOverride(mode, 0)
		if errors.Is(err, scheduler.ErrNoPowerTransition) {
			_, err = power.SetOverride(mode, unscheduledOverrideDuration)
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeStatus(w, r)
	})
	mux.Handle("GET /api/", http.NotFoundHandler())
	mux.Handle("GET /", webUI())
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if host := localHost(r); host == "" || r.Host != host {
			writeError(w, http.StatusMisdirectedRequest, "Open this page using the device's IP address and management port.")
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'")
		mux.ServeHTTP(w, r)
	})
}

func readMutation(w http.ResponseWriter, r *http.Request, limit int64, body any) bool {
	if r.Header.Get("Origin") != "http://"+r.Host {
		writeError(w, http.StatusForbidden, "This action must come from the UDB page.")
		return false
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "Send the request as JSON.")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(body); err != nil || !errors.Is(dec.Decode(new(any)), io.EOF) {
		writeError(w, http.StatusBadRequest, "Invalid JSON request.")
		return false
	}
	return true
}

func writeError(w http.ResponseWriter, code int, message string) {
	writeJSON(w, code, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}
