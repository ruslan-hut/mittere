package database

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mittere/entity"
	"mittere/impl/core"
	"mittere/internal/lib/memrepo"
	"reflect"
	"strings"
	"testing"
)

// TestComposedEventOverMongo checks that the journal returns the built text and
// the data as the JSON object that was sent, and that a retry keeps both.
func TestComposedEventOverMongo(t *testing.T) {
	db := testDB(t)
	prepare(t, db)

	topic := entity.NewTopic("marketing.shipments", "Відправки")
	if err := db.CreateTopic(&topic); err != nil {
		t.Fatalf("CreateTopic() error = %v", err)
	}
	channel := entity.NewChannel(-1001, 0, entity.ChannelGroup)
	if err := db.SaveChannel(&channel); err != nil {
		t.Fatalf("SaveChannel() error = %v", err)
	}
	sub := entity.NewSubscription(topic.Code, channel.ChannelID, "test")
	if err := db.Subscribe(&sub); err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	transport := memrepo.NewTransport()
	transport.FailFor[-1001] = errors.New("network")
	handler := core.New(db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	handler.SetTransport(transport)

	const sent = `{"warehouse":"DARK B2B","customer":"ФОП *Приклад*","deadline":"2026-12-16","days_left":4,
		"documents":[{"number":"0000032244","date":"2026-12-09","status":""}]}`
	msg := &entity.Message{Topic: topic.Code, Type: "alert", DedupKey: "group-1",
		Kind: entity.KindMarketingShipments, Data: json.RawMessage(sent)}

	for _, wantStatus := range []string{entity.EventFailed, entity.EventDelivered, entity.EventDelivered} {
		event, err := handler.Publish(context.Background(), msg, nil)
		if err != nil {
			t.Fatalf("Publish() error = %v", err)
		}
		if event.Status != wantStatus {
			t.Fatalf("status = %q, want %q", event.Status, wantStatus)
		}
		delete(transport.FailFor, -1001)

		found, err := db.FindEvents(entity.EventFilter{Topic: topic.Code})
		if err != nil || len(found) != 1 {
			t.Fatalf("journal holds %d events (%v), want 1", len(found), err)
		}
		if found[0].Kind != entity.KindMarketingShipments || !strings.Contains(found[0].Text, "Контрагент: ФОП Приклад\n") {
			t.Errorf("journalled kind %q, text %q", found[0].Kind, found[0].Text)
		}
		stored, err := json.Marshal(found[0].Data)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		var got, want interface{}
		if err = json.Unmarshal(stored, &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if err = json.Unmarshal([]byte(sent), &want); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("journalled data = %s, want %s", stored, sent)
		}
	}
	if len(transport.Messages) != 1 {
		t.Errorf("sent %d messages, want 1", len(transport.Messages))
	}
}
