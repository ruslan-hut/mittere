package api

import (
	"encoding/json"
	"fmt"
	"mittere/entity"
	"mittere/internal/lib/memrepo"
	"net/http"
	"testing"
	"time"
)

// TestResolveAnswer checks the HTTP contract of POST /events/resolve.
func TestResolveAnswer(t *testing.T) {
	resolve := func(key, text string) map[string]interface{} {
		return map[string]interface{}{"task_key": key, "text": text}
	}
	network := errString("Post \"https://api.telegram.org/deleteMessage\": connection reset by peer")
	tooOld := fmt.Errorf("%w: Bad Request: message can't be deleted", entity.ErrNotDeletable)
	tests := []struct {
		name      string
		token     string
		body      interface{}
		deleteErr error
		sentAgo   time.Duration
		want      int
	}{
		{"resolved", agentToken, resolve("T1", "fixed"), nil, 0, http.StatusOK},
		{"a deletion failed on the network", agentToken, resolve("T1", "fixed"), network, 0, http.StatusMultiStatus},
		{"a deletion refused as too old", agentToken, resolve("T1", "fixed"), tooOld, 0, http.StatusOK},
		{"the alert is older than 48 hours", agentToken, resolve("T1", "fixed"), network, 49 * time.Hour, http.StatusOK},
		{"no text", agentToken, resolve("T1", ""), nil, 0, http.StatusBadRequest},
		{"unknown task", agentToken, resolve("T9", "fixed"), nil, 0, http.StatusNotFound},
		{"task of another topic", agentToken, resolve("T2", "fixed"), nil, 0, http.StatusNotFound},
		{"send token", "send-only", resolve("T1", "fixed"), nil, 0, http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := agentRepo()
			own, foreign := repo.Events["own"], repo.Events["foreign"]
			own.Triage = &entity.Triage{Verdict: entity.VerdictTask, TaskKey: "T1", By: "hermes", At: time.Now().UTC()}
			foreign.Triage = &entity.Triage{Verdict: entity.VerdictTask, TaskKey: "T2", By: "admin", At: time.Now().UTC()}
			if tt.sentAgo > 0 {
				sentAt := time.Now().UTC().Add(-tt.sentAgo)
				own.Deliveries[0].SentAt = &sentAt
			}
			repo.Events["own"], repo.Events["foreign"] = own, foreign
			transport := memrepo.NewTransport()
			if tt.deleteErr != nil {
				transport.DeleteFailFor[111] = tt.deleteErr
			}
			router := testServer(repo, transport)

			recorder := post(t, router, "/events/resolve", tt.token, tt.body)
			if recorder.Code != tt.want {
				t.Fatalf("status = %d, want %d (%s)", recorder.Code, tt.want, recorder.Body.String())
			}
			if tt.want != http.StatusOK {
				return
			}
			// the task's list holds the alert and the outcome
			recorder = call(t, router, http.MethodGet, "/events?task_key=T1", agentToken, nil)
			if recorder.Code != http.StatusOK {
				t.Fatalf("GET /events?task_key status = %d", recorder.Code)
			}
			var body struct {
				Data []entity.Event `json:"data"`
			}
			if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if len(body.Data) != 2 {
				t.Errorf("events of the task = %d, want 2", len(body.Data))
			}
		})
	}
}
