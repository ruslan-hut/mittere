package api

import (
	"encoding/json"
	"mittere/internal/lib/memrepo"
	"net/http"
	"strings"
	"testing"
)

func TestPublishWithData(t *testing.T) {
	data := func(daysLeft interface{}) map[string]interface{} {
		return map[string]interface{}{
			"warehouse": "DARK B2B", "customer": "ФОП Приклад", "deadline": "2026-12-16", "days_left": daysLeft,
			"documents": []map[string]interface{}{{"number": "0000032244", "date": "2026-12-09"}},
		}
	}
	tests := []struct {
		name       string
		kind       string
		data       interface{}
		want       int
		wantReason string
	}{
		{"valid data", "marketing_shipments", data(4), http.StatusOK, "Success"},
		{"unknown kind", "nope", data(4), http.StatusBadRequest, `unknown kind "nope"`},
		{"wrong data", "marketing_shipments", data(-1), http.StatusBadRequest, "data.days_left must not be negative"},
		{"data is not an object", "marketing_shipments", "x", http.StatusBadRequest, "data must be an object"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := memrepo.New().WithTopic("ops", 111)
			transport := memrepo.NewTransport()
			recorder := post(t, testServer(repo, transport), "/messages", adminToken,
				map[string]interface{}{"topic": "ops", "type": "alert", "kind": tt.kind, "data": tt.data})
			if recorder.Code != tt.want {
				t.Fatalf("status = %d, want %d (%s)", recorder.Code, tt.want, recorder.Body.String())
			}
			var answer struct {
				StatusMessage string `json:"status_message"`
			}
			if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if !strings.Contains(answer.StatusMessage, tt.wantReason) {
				t.Errorf("status_message = %q, want it to contain %q", answer.StatusMessage, tt.wantReason)
			}
			wantSent := 0
			if tt.want == http.StatusOK {
				wantSent = 1
			}
			if len(transport.Messages) != wantSent || len(repo.Events) != wantSent {
				t.Errorf("sent %d, journalled %d, want %d", len(transport.Messages), len(repo.Events), wantSent)
			}
		})
	}
}
