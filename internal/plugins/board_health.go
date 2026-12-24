package plugins

import "sync"

// BoardHealth persists across schedule updates that reuse an instance.
type BoardHealth struct {
	mu       sync.Mutex
	failures int
	disabled bool
	reason   string
}

func (h *BoardHealth) Disabled() bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.disabled
}
func (h *BoardHealth) Status() (int, bool, string) {
	if h == nil {
		return 0, false, ""
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.failures, h.disabled, h.reason
}
func (h *BoardHealth) Failed() (int, bool) { return h.FailedReason("Rendering failed.") }
func (h *BoardHealth) FailedReason(reason string) (int, bool) {
	if h == nil {
		return 0, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.failures++
	h.reason = reason
	if h.failures >= 3 {
		h.disabled = true
	}
	return h.failures, h.disabled
}
func (h *BoardHealth) Succeeded() {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.failures = 0
	h.reason = ""
}

func (e BoardEntry) Health() *BoardHealth {
	if e.Instance == nil {
		return nil
	}
	return &e.Instance.health
}
func (e AlertBoardEntry) Health() *BoardHealth {
	if e.Binding == nil {
		return nil
	}
	return &e.Binding.health
}
