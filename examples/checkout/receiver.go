package main

import (
	"io"
	"net/http"
	"sync"

	avatcado "github.com/avatcado/avatcado-go"
)

// An inbox belongs to one account. In production, persist each verified event
// with a unique account and event key in a durable transaction before acknowledging.
type inbox struct {
	secret string
	mu     sync.Mutex
	jobs   map[string]avatcado.WebhookEvent
}

func newInbox(secret string) *inbox {
	return &inbox{secret: secret, jobs: make(map[string]avatcado.WebhookEvent)}
}

func (in *inbox) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<20))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	event, err := avatcado.VerifyWebhook(raw, r.Header, in.secret, nil)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if key, ok := event.EventKey(); ok {
		in.mu.Lock()
		if _, seen := in.jobs[key]; !seen {
			in.jobs[key] = event
		}
		in.mu.Unlock()
	}
	w.WriteHeader(http.StatusNoContent)
}

func (in *inbox) size() int {
	in.mu.Lock()
	defer in.mu.Unlock()
	return len(in.jobs)
}
