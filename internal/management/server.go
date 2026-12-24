package management

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-core/internal/plugins"
	"github.com/benwiebe/udb-core/internal/scheduler"
)

const (
	unscheduledOverrideDuration = time.Hour
)

// Start opens a listener for the UI and its API. An empty listen value uses all interfaces.
func Start(ctx context.Context, settings config.ManagementConfig, power *scheduler.PowerController, playback *scheduler.PlaybackController, editor func() *config.ScheduleEditor, runtime ...func() plugins.RuntimeSnapshot) (func(), error) {
	handler, err := configuredHandler(power, playback, editor, settings, runtime...)
	if err != nil {
		return nil, err
	}
	address, err := listenAddress(settings.Listen)
	if err != nil {
		return nil, err
	}
	var listenerConfig net.ListenConfig
	listener, err := listenerConfig.Listen(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	server := &http.Server{
		Handler: handler, ReadTimeout: 5 * time.Second,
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
	return (config.ManagementConfig{Listen: listen}).ListenAddress()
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

type allowedOriginKey struct{}

func newHandler(power *scheduler.PowerController, playback *scheduler.PlaybackController, editor func() *config.ScheduleEditor) http.Handler {
	handler, _ := configuredHandler(power, playback, editor, config.ManagementConfig{})
	return handler
}

func configuredHandler(power *scheduler.PowerController, playback *scheduler.PlaybackController, editor func() *config.ScheduleEditor, settings config.ManagementConfig, runtime ...func() plugins.RuntimeSnapshot) (http.Handler, error) {
	if err := settings.Validate(); err != nil {
		return nil, err
	}
	origins := make(map[string]config.ManagementOrigin)
	for _, raw := range settings.AllowedOrigins {
		origin, _ := config.ParseManagementOrigin(raw)
		origins[origin.Origin] = origin
	}
	var usernameHash, passwordHash [32]byte
	if settings.BasicAuth != nil {
		usernameHash = sha256.Sum256([]byte(settings.BasicAuth.Username))
		passwordHash = sha256.Sum256([]byte(settings.BasicAuth.Password))
	}
	mux := http.NewServeMux()
	writeStatus := func(w http.ResponseWriter, _ *http.Request) {
		view := struct {
			powerStatus
			Playback *scheduler.PlaybackStatus `json:"playback,omitempty"`
			Runtime  *plugins.RuntimeSnapshot  `json:"runtime,omitempty"`
		}{powerStatus: powerStatus(power.Status())}
		if len(runtime) > 0 && runtime[0] != nil {
			current := runtime[0]()
			view.Runtime = &current
		}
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
		direct := localHost(r) != "" && r.Host == localHost(r)
		allowedHost, allowedOrigin := direct, direct && r.Header.Get("Origin") == "http://"+r.Host
		incoming, incomingErr := config.ParseManagementOrigin(r.Header.Get("Origin"))
		for _, origin := range origins {
			hostOrigin, err := config.ParseManagementOrigin(origin.Scheme + "://" + r.Host)
			if err == nil && hostOrigin.Origin == origin.Origin {
				allowedHost = true
				if incomingErr == nil && incoming.Origin == origin.Origin {
					allowedOrigin = true
				}
			}
		}
		if !allowedHost {
			writeError(w, http.StatusMisdirectedRequest, "Open this page using the device IP address or a configured management origin.")
			return
		}
		if settings.BasicAuth != nil {
			username, password, ok := r.BasicAuth()
			u, p := sha256.Sum256([]byte(username)), sha256.Sum256([]byte(password))
			valid := subtle.ConstantTimeCompare(u[:], usernameHash[:]) & subtle.ConstantTimeCompare(p[:], passwordHash[:])
			if !ok || valid != 1 {
				w.Header().Set("WWW-Authenticate", `Basic realm="UDB", charset="UTF-8"`)
				writeError(w, http.StatusUnauthorized, "Authentication required.")
				return
			}
		}
		r = r.WithContext(context.WithValue(r.Context(), allowedOriginKey{}, allowedOrigin))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'")
		mux.ServeHTTP(w, r)
	}), nil
}

func readMutation(w http.ResponseWriter, r *http.Request, limit int64, body any) bool {
	if allowed, _ := r.Context().Value(allowedOriginKey{}).(bool); !allowed {
		writeError(w, http.StatusForbidden, "This action must come from the UDB page.")
		return false
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "Send the request as JSON.")
		return false
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil || config.ValidateJSONKeys(data, body) != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON request.")
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(data))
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
