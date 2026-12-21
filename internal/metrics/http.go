package metrics

import (
	"context"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"
)

type holderKey struct{}

// Under http.TimeoutHandler the inner handler runs in another goroutine.
type routeHolder struct{ pattern atomic.Pointer[string] }

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		holder := &routeHolder{}
		r = r.WithContext(context.WithValue(r.Context(), holderKey{}, holder))
		sw := &statusWriter{ResponseWriter: w}

		HTTPInFlight.Inc()
		start := time.Now()
		defer func() {
			HTTPInFlight.Dec()
			method := methodLabel(r.Method)
			route := "unmatched"
			if p := holder.pattern.Load(); p != nil {
				route = *p
			}
			status := sw.status
			if status == 0 {
				status = http.StatusOK
			}
			HTTPRequests.WithLabelValues(method, route, strconv.Itoa(status)).Inc()
			HTTPDuration.WithLabelValues(method, route).Observe(time.Since(start).Seconds())
		}()
		next.ServeHTTP(sw, r)
	})
}

func RecordRoute(mux *http.ServeMux, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// CONNECT is skipped: for a trailing-slash redirect ServeMux returns the
		// raw request path as the "pattern", which would be a free-form label.
		if h, ok := r.Context().Value(holderKey{}).(*routeHolder); ok && r.Method != http.MethodConnect {
			if _, pattern := mux.Handler(r); pattern != "" {
				h.pattern.Store(&pattern)
			}
		}
		next.ServeHTTP(w, r)
	})
}

func methodLabel(m string) string {
	switch m {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodHead, http.MethodOptions:
		return m
	}
	return "OTHER"
}
