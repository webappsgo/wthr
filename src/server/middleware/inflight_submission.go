package middleware

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/webappsgo/wthr/src/util"
)

const inFlightSubmissionRetention = 5 * time.Second

type inFlightSubmission struct {
	done      chan struct{}
	status    int
	header    http.Header
	body      []byte
	expiresAt time.Time
}

type inFlightSubmissionGuard struct {
	mu        sync.Mutex
	entries   map[string]*inFlightSubmission
	retention time.Duration
}

// InFlightSubmissionGuard serializes identical POST requests and replays the
// first response for duplicates that arrive during the five-second window.
func InFlightSubmissionGuard() func(http.Handler) http.Handler {
	return newInFlightSubmissionGuard(inFlightSubmissionRetention)
}

func newInFlightSubmissionGuard(retention time.Duration) func(http.Handler) http.Handler {
	guard := &inFlightSubmissionGuard{
		entries:   make(map[string]*inFlightSubmission),
		retention: retention,
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				next.ServeHTTP(w, r)
				return
			}
			var body []byte
			if r.Body != nil {
				var err error
				body, err = io.ReadAll(r.Body)
				if err != nil {
					writeAPIError(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "Request body too large")
					return
				}
				_ = r.Body.Close()
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			key := submissionKey(r, body)
			entry, owner := guard.acquire(key)
			if !owner {
				select {
				case <-entry.done:
					replaySubmission(w, entry)
				case <-r.Context().Done():
				}
				return
			}
			recorder := newSubmissionRecorder()
			next.ServeHTTP(recorder, r)
			guard.complete(key, entry, recorder)
			replaySubmission(w, entry)
		})
	}
}

func (g *inFlightSubmissionGuard) acquire(key string) (*inFlightSubmission, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	if current := g.entries[key]; current != nil && (current.expiresAt.IsZero() || now.Before(current.expiresAt)) {
		return current, false
	}
	entry := &inFlightSubmission{done: make(chan struct{})}
	g.entries[key] = entry
	return entry, true
}

func (g *inFlightSubmissionGuard) complete(key string, entry *inFlightSubmission, response *submissionRecorder) {
	g.mu.Lock()
	entry.status = response.status
	if entry.status == 0 {
		entry.status = http.StatusOK
	}
	entry.header = response.header.Clone()
	entry.body = append([]byte(nil), response.body.Bytes()...)
	entry.expiresAt = time.Now().Add(g.retention)
	close(entry.done)
	g.mu.Unlock()

	time.AfterFunc(g.retention, func() {
		g.mu.Lock()
		if g.entries[key] == entry {
			delete(g.entries, key)
		}
		g.mu.Unlock()
	})
}

func submissionKey(r *http.Request, body []byte) string {
	identity := ""
	for _, name := range []string{AdminSessionCookieName(), UserSessionCookieName()} {
		if cookie, err := r.Cookie(name); err == nil && cookie.Value != "" {
			identity = name + ":" + cookie.Value
			break
		}
	}
	if identity == "" {
		if cookie, err := r.Cookie("owner_token"); err == nil && cookie.Value != "" {
			identity = "owner_token:" + cookie.Value
		}
	}
	if identity == "" {
		identity = "address:" + strings.TrimSpace(util.TrustedGetClientIP(r))
	}
	bodyHash := sha256.Sum256(body)
	key := sha256.Sum256([]byte(identity + "\n" + r.Method + "\n" + r.URL.Path + "\n" + hex.EncodeToString(bodyHash[:])))
	return hex.EncodeToString(key[:])
}

type submissionRecorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func newSubmissionRecorder() *submissionRecorder {
	return &submissionRecorder{header: make(http.Header)}
}

func (w *submissionRecorder) Header() http.Header {
	return w.header
}

func (w *submissionRecorder) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *submissionRecorder) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.body.Write(body)
}

func (w *submissionRecorder) Flush() {}

func replaySubmission(w http.ResponseWriter, entry *inFlightSubmission) {
	for name, values := range entry.header {
		for _, value := range values {
			w.Header().Add(name, value)
		}
	}
	w.WriteHeader(entry.status)
	_, _ = w.Write(entry.body)
}

var _ http.Flusher = (*submissionRecorder)(nil)
