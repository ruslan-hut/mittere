package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mittere/entity"
	"mittere/impl/telegram"
	"mittere/internal/lib/memrepo"
	"strings"
	"testing"
)

const oneDocument = `[{"number":"0000032244","date":"2026-12-09","status":""}]`

func shipments(customer string, daysLeft int, documents string) string {
	return fmt.Sprintf(`{"warehouse":"DARK B2B","customer":%q,"deadline":"2026-12-16","days_left":%d,"documents":%s}`,
		customer, daysLeft, documents)
}

func TestComposeMarketingShipments(t *testing.T) {
	const fourDays = "До крайньої дати відвантаження маркетингової відправки — 4 дн. (16.12.2026)\n"
	tests := []struct {
		name string
		data string
		want string
	}{
		{
			name: "four days, one document without a status",
			data: shipments("ФОП Приклад", 4, oneDocument),
			want: fourDays + "Контрагент: ФОП Приклад\nСклад: DARK B2B\nНакладні:\n" +
				"• № 0000032244 від 09.12.2026 — статус не вказано",
		},
		{
			name: "last day",
			data: shipments("ФОП Приклад", 0, oneDocument),
			want: "Сьогодні крайня дата відвантаження маркетингової відправки (16.12.2026)\n" +
				"Контрагент: ФОП Приклад\nСклад: DARK B2B\nНакладні:\n" +
				"• № 0000032244 від 09.12.2026 — статус не вказано",
		},
		{
			name: "several documents keep their order and own status",
			data: shipments("ФОП Приклад", 4, `[{"number":"0000032437","date":"2026-12-11","status":"Зібрано"},
				{"number":"0000032244","date":"2026-12-09"},{"number":"3","date":"2026-12-10","status":" * "}]`),
			want: fourDays + "Контрагент: ФОП Приклад\nСклад: DARK B2B\nНакладні:\n" +
				"• № 0000032437 від 11.12.2026 — статус: Зібрано\n" +
				"• № 0000032244 від 09.12.2026 — статус не вказано\n" +
				"• № 3 від 10.12.2026 — статус не вказано",
		},
		{
			name: "asterisks and line breaks are taken out of values",
			data: shipments("ФОП *Зірка\n* Схід", 4, `[{"number":"*1*","date":"2026-12-09","status":"в*роботі"}]`),
			want: fourDays + "Контрагент: ФОП Зірка Схід\nСклад: DARK B2B\nНакладні:\n" +
				"• № 1 від 09.12.2026 — статус: вроботі",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msg := &entity.Message{Type: "t", Kind: entity.KindMarketingShipments, Data: json.RawMessage(tt.data),
				Text: "ignored", Payload: "ignored"}
			got, err := compose(msg, "ops")
			if err != nil {
				t.Fatalf("compose() error = %v", err)
			}
			if got.Text != tt.want {
				t.Errorf("text = %q, want %q", got.Text, tt.want)
			}
			if got.Payload != nil {
				t.Errorf("payload = %v, want none", got.Payload)
			}
			if msg.Text != "ignored" {
				t.Errorf("the message of the caller was changed: %q", msg.Text)
			}
		})
	}
}

func TestComposeFitsTelegramLimit(t *testing.T) {
	tests := []struct {
		name      string
		documents int
		typeLen   int
		customer  string
		shortened bool
	}{
		{"short list", 10, 20, "ФОП Приклад", false},
		{"long list", 500, 20, "ФОП Приклад", true},
		{"long header leaves less room", 60, 2000, "ФОП Приклад", true},
		{"long name of characters outside the BMP", 500, 20, strings.Repeat("😀", 5000), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			documents := make([]string, tt.documents)
			for i := range documents {
				documents[i] = fmt.Sprintf(`{"number":"%010d","date":"2026-12-09","status":"Зібрано"}`, i)
			}
			msg := &entity.Message{Type: strings.Repeat("т", tt.typeLen), Kind: entity.KindMarketingShipments,
				Data: json.RawMessage(shipments(tt.customer, 4, "["+strings.Join(documents, ",")+"]"))}
			got, err := compose(msg, "marketing.shipments")
			if err != nil {
				t.Fatalf("compose() error = %v", err)
			}
			got.Topic = "marketing.shipments"
			rendered := strings.ReplaceAll((&telegram.TgBot{}).Format(got), `\`, "")
			if n := textLength(rendered); n > maxMessageLength {
				t.Errorf("rendered length = %d, want at most %d", n, maxMessageLength)
			}

			shown := strings.Count(got.Text, "• №")
			rest := fmt.Sprintf("\n… ще %d", tt.documents-shown)
			if strings.HasSuffix(got.Text, rest) != tt.shortened {
				t.Errorf("shortened = %v, want %v (%d shown)", !tt.shortened, tt.shortened, shown)
			}
			if shown == 0 || (!tt.shortened && shown != tt.documents) {
				t.Errorf("shown %d of %d documents", shown, tt.documents)
			}
		})
	}
}

func TestComposeRefuses(t *testing.T) {
	valid := shipments("ФОП", 4, oneDocument)
	replace := func(old, new string) string { return strings.Replace(valid, old, new, 1) }
	tests := []struct {
		name string
		kind string
		data string
		want string
	}{
		{"unknown kind", "nope", valid, `unknown kind "nope"`},
		{"kind without data", entity.KindMarketingShipments, "", "needs data"},
		{"null data", entity.KindMarketingShipments, "null", "needs data"},
		{"data without kind", "", valid, "data needs a kind"},
		{"data is a string", entity.KindMarketingShipments, `"x"`, "data must be an object"},
		{"data is a list", entity.KindMarketingShipments, `[]`, "data must be an object"},
		{"no customer", entity.KindMarketingShipments, replace(`"ФОП"`, `" "`), "data.customer is required"},
		{"no warehouse", entity.KindMarketingShipments, replace(`"warehouse"`, `"store"`), "data.warehouse is required"},
		{"no deadline", entity.KindMarketingShipments, replace(`"deadline"`, `"until"`), "data.deadline is required"},
		{"deadline with time", entity.KindMarketingShipments, replace("2026-12-16", "2026-12-16T00:00:00"), "data.deadline must be"},
		{"no days left", entity.KindMarketingShipments, replace(`"days_left"`, `"days"`), "data.days_left is required"},
		{"negative days left", entity.KindMarketingShipments, replace(`:4`, `:-1`), "data.days_left must not be negative"},
		{"days left is a string", entity.KindMarketingShipments, replace(`:4`, `:"4"`), "data.days_left has a wrong type"},
		{"fractional days left", entity.KindMarketingShipments, replace(`:4`, `:4.5`), "data.days_left has a wrong type"},
		{"no documents", entity.KindMarketingShipments, shipments("ФОП", 4, `[]`), "data.documents must not be empty"},
		{"document without a number", entity.KindMarketingShipments, replace("0000032244", ""), "data.documents[0].number is required"},
		{"document with a wrong date", entity.KindMarketingShipments, replace("2026-12-09", "09.12.2026"), "data.documents[0].date must be"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := compose(&entity.Message{Type: "t", Kind: tt.kind, Data: json.RawMessage(tt.data)}, "ops")
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("compose() error = %v, want ErrInvalid", err)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %q, want it to contain %q", err, tt.want)
			}
		})
	}

	t.Run("header leaves no room", func(t *testing.T) {
		msg := &entity.Message{Type: strings.Repeat("т", 4000), Kind: entity.KindMarketingShipments, Data: json.RawMessage(valid)}
		if _, err := compose(msg, "ops"); !errors.Is(err, ErrInvalid) {
			t.Errorf("compose() error = %v, want ErrInvalid", err)
		}
	})
}

func TestPublishWithoutKindIsUnchanged(t *testing.T) {
	repo := memrepo.New().WithTopic("ops", 111)
	transport := memrepo.NewTransport()
	msg := &entity.Message{Topic: "ops", Type: "alert", Text: "*як є*", Payload: "p"}
	event, err := testCore(repo, transport).Publish(context.Background(), msg, nil)
	if err != nil {
		t.Fatalf("Publish() error = %v", err)
	}
	if event.Text != "*як є*" || event.Payload != "p" || event.Kind != "" || event.Data != nil {
		t.Errorf("event = %+v, want the text and payload as sent", event)
	}
	if got := transport.Messages[0].Text; got != "alert: *як є*" {
		t.Errorf("sent %q", got)
	}
}

func TestComposeTTNFiscalization(t *testing.T) {
	tests := []struct {
		name string
		data string
		want string
	}{
		{
			name: "one invoice with a fiscal number",
			data: `{"documents":[{"number":"0000032244","date":"2026-12-09","ttn":"20451551904850","fiscal_number":"4000123"}]}`,
			want: "Фіскалізовано накладних: 1\n• № 0000032244 від 09.12.2026 — ТТН 20451551904850, ФН 4000123",
		},
		{
			name: "several invoices, fiscal number is optional",
			data: `{"documents":[{"number":"1","date":"2026-12-09","ttn":"204"},{"number":"2","date":"2026-12-10","ttn":"205","fiscal_number":" "}]}`,
			want: "Фіскалізовано накладних: 2\n• № 1 від 09.12.2026 — ТТН 204\n• № 2 від 10.12.2026 — ТТН 205",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := compose(&entity.Message{Type: "t", Kind: entity.KindTTNFiscalization, Data: json.RawMessage(tt.data)}, "ops")
			if err != nil {
				t.Fatalf("compose() error = %v", err)
			}
			if got.Text != tt.want {
				t.Errorf("text = %q, want %q", got.Text, tt.want)
			}
		})
	}
}

func TestComposeReserveCancellations(t *testing.T) {
	const docs = `"documents":[{"number":"0000001","date":"2026-12-09"},{"number":"0000002","date":"2026-12-10"}]`
	const list = "Документи:\n• № 0000001 від 09.12.2026\n• № 0000002 від 10.12.2026"
	tests := []struct {
		name string
		data string
		want string
	}{
		{
			name: "only cancelled",
			data: `{` + docs + `}`,
			want: "Контроль резервів: скасовано документів: 2\n" + list,
		},
		{
			name: "with errors and skipped",
			data: `{` + docs + `,"errors":1,"skipped":3}`,
			want: "Контроль резервів: скасовано документів: 2\n" +
				"Помилок скасування: 1 (подробиці в журналі реєстрації)\n" +
				"Пропущено (у роботі на складі): 3\n" + list,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := compose(&entity.Message{Type: "t", Kind: entity.KindReserveCancels, Data: json.RawMessage(tt.data)}, "ops")
			if err != nil {
				t.Fatalf("compose() error = %v", err)
			}
			if got.Text != tt.want {
				t.Errorf("text = %q, want %q", got.Text, tt.want)
			}
		})
	}
}

func TestComposeListKindsRefuse(t *testing.T) {
	tests := []struct {
		name string
		kind string
		data string
		want string
	}{
		{"fiscalization without documents", entity.KindTTNFiscalization, `{"documents":[]}`, "data.documents must not be empty"},
		{"fiscalization without ttn", entity.KindTTNFiscalization, `{"documents":[{"number":"1","date":"2026-12-09"}]}`, "data.documents[0].ttn is required"},
		{"fiscalization without number", entity.KindTTNFiscalization, `{"documents":[{"date":"2026-12-09","ttn":"1"}]}`, "data.documents[0].number is required"},
		{"fiscalization date with time", entity.KindTTNFiscalization, `{"documents":[{"number":"1","date":"2026-12-09T00:00:00","ttn":"1"}]}`, "data.documents[0].date must be"},
		{"reserves without documents", entity.KindReserveCancels, `{"documents":[],"errors":1}`, "data.documents must not be empty"},
		{"reserves negative errors", entity.KindReserveCancels, `{"documents":[{"number":"1","date":"2026-12-09"}],"errors":-1}`, "data.errors must not be negative"},
		{"reserves negative skipped", entity.KindReserveCancels, `{"documents":[{"number":"1","date":"2026-12-09"}],"skipped":-1}`, "data.skipped must not be negative"},
		{"reserves errors is a string", entity.KindReserveCancels, `{"documents":[{"number":"1","date":"2026-12-09"}],"errors":"1"}`, "data.errors has a wrong type"},
		{"reserves wrong date", entity.KindReserveCancels, `{"documents":[{"number":"1","date":"09.12.2026"}]}`, "data.documents[0].date must be"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := compose(&entity.Message{Type: "t", Kind: tt.kind, Data: json.RawMessage(tt.data)}, "ops")
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("compose() error = %v, want ErrInvalid", err)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %q, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestComposeEventLog(t *testing.T) {
	const record = `{"date":"2026-12-18T13:05:32","level":"error","event":"Помилка виконання","user":"Руслан",` +
		`"source":"Довідник. Сайти: Cherry Pick","comment":"Метод не виявлено\n{ОбщийМодуль.X(296)}"%s}`
	tests := []struct {
		name string
		data string
		want string
	}{
		{
			name: "error with user and source",
			data: fmt.Sprintf(record, ""),
			want: "18.12.2026 13:05:32\nРівень: Помилка\nПодія: Помилка виконання\nКористувач: Руслан\nОб'єкт: Довідник. Сайти: Cherry Pick",
		},
		{
			name: "repeated issue",
			data: fmt.Sprintf(record, `,"repeats":{"count":5,"hours":24}`),
			want: "18.12.2026 13:05:32\nРівень: Помилка\nПодія: Помилка виконання\nКористувач: Руслан\n" +
				"Об'єкт: Довідник. Сайти: Cherry Pick\nПовторюється: 5 раз за 24 год",
		},
		{
			name: "warning without user and source",
			data: `{"date":"2026-12-18T13:05:32","level":"warning","event":"Site","comment":"x"}`,
			want: "18.12.2026 13:05:32\nРівень: Попередження\nПодія: Site",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := compose(&entity.Message{Type: "t", Kind: entity.KindEventLog, Data: json.RawMessage(tt.data), Payload: "ignored"}, "ops")
			if err != nil {
				t.Fatalf("compose() error = %v", err)
			}
			if got.Text != tt.want {
				t.Errorf("text = %q, want %q", got.Text, tt.want)
			}
		})
	}

	t.Run("comment goes out as details with its line breaks", func(t *testing.T) {
		got, err := compose(&entity.Message{Type: "t", Kind: entity.KindEventLog, Data: json.RawMessage(fmt.Sprintf(record, ""))}, "ops")
		if err != nil {
			t.Fatalf("compose() error = %v", err)
		}
		if got.Payload != "Метод не виявлено\n{ОбщийМодуль.X(296)}" {
			t.Errorf("payload = %q", got.Payload)
		}
	})

	t.Run("no comment, no details", func(t *testing.T) {
		got, err := compose(&entity.Message{Type: "t", Kind: entity.KindEventLog,
			Data: json.RawMessage(`{"date":"2026-12-18T13:05:32","level":"error","event":"e","comment":"  "}`)}, "ops")
		if err != nil {
			t.Fatalf("compose() error = %v", err)
		}
		if got.Payload != nil {
			t.Errorf("payload = %q, want none", got.Payload)
		}
	})
}

func TestComposeSiteExchangeError(t *testing.T) {
	tests := []struct {
		name    string
		data    string
		want    string
		details string
	}{
		{
			name: "all fields",
			data: `{"site":"Cherry Pick","driver":"Site_CherryPick","action":"DOWNLOAD","code":"ERROR","operation":"order_load",` +
				`"event_key":"UA-1798","target":"Видаткова накладна 0000032244","external_id":"1798","details":"HTTP 400\nbad"}`,
			want: "Сайт: Cherry Pick (Site_CherryPick)\nДія: DOWNLOAD, код: ERROR\nОперація: order_load UA-1798\n" +
				"Об'єкт: Видаткова накладна 0000032244\nЗовнішній ID: 1798",
			details: "HTTP 400\nbad",
		},
		{
			name: "required fields only",
			data: `{"site":"B2B Україна","action":"DIFF_UPLOAD","code":"FATAL","operation":"session"}`,
			want: "Сайт: B2B Україна\nДія: DIFF_UPLOAD, код: FATAL\nОперація: session",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := compose(&entity.Message{Type: "t", Kind: entity.KindSiteExchangeError, Data: json.RawMessage(tt.data)}, "ops")
			if err != nil {
				t.Fatalf("compose() error = %v", err)
			}
			if got.Text != tt.want {
				t.Errorf("text = %q, want %q", got.Text, tt.want)
			}
			details, _ := got.Payload.(string)
			if details != tt.details {
				t.Errorf("details = %q, want %q", details, tt.details)
			}
		})
	}
}

func TestComposeDetailsFitTelegramLimit(t *testing.T) {
	tests := []struct {
		name    string
		comment string
		cut     bool
	}{
		{"short comment", "стек\nрядок 2", false},
		{"long comment", strings.Repeat("рядок стеку викликів\n", 400), true},
		{"long comment outside the BMP", strings.Repeat("😀", 5000), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data, _ := json.Marshal(map[string]string{"date": "2026-12-18T13:05:32", "level": "error", "event": "e", "comment": tt.comment})
			got, err := compose(&entity.Message{Type: "Журнал", Kind: entity.KindEventLog, Data: data}, "ops")
			if err != nil {
				t.Fatalf("compose() error = %v", err)
			}
			got.Topic = "ops"
			rendered := strings.ReplaceAll((&telegram.TgBot{}).Format(got), `\`, "")
			if n := textLength(rendered); n > maxMessageLength {
				t.Errorf("rendered length = %d, want at most %d", n, maxMessageLength)
			}
			details, _ := got.Payload.(string)
			if strings.HasSuffix(details, "…") != tt.cut {
				t.Errorf("cut = %v, want %v", !tt.cut, tt.cut)
			}
		})
	}
}

func TestComposeDetailedKindsRefuse(t *testing.T) {
	tests := []struct {
		name string
		kind string
		data string
		want string
	}{
		{"event without date", entity.KindEventLog, `{"level":"error","event":"e"}`, "data.date is required"},
		{"event date without time", entity.KindEventLog, `{"date":"2026-12-18","level":"error","event":"e"}`, "data.date must be"},
		{"event unknown level", entity.KindEventLog, `{"date":"2026-12-18T13:05:32","level":"info","event":"e"}`, "data.level must be"},
		{"event without name", entity.KindEventLog, `{"date":"2026-12-18T13:05:32","level":"error"}`, "data.event is required"},
		{"event zero repeats", entity.KindEventLog, `{"date":"2026-12-18T13:05:32","level":"error","event":"e","repeats":{"count":0,"hours":24}}`, "must be positive"},
		{"exchange without site", entity.KindSiteExchangeError, `{"action":"A","code":"ERROR","operation":"o"}`, "data.site is required"},
		{"exchange without action", entity.KindSiteExchangeError, `{"site":"s","code":"ERROR","operation":"o"}`, "data.action is required"},
		{"exchange without code", entity.KindSiteExchangeError, `{"site":"s","action":"A","operation":"o"}`, "data.code is required"},
		{"exchange without operation", entity.KindSiteExchangeError, `{"site":"s","action":"A","code":"ERROR"}`, "data.operation is required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := compose(&entity.Message{Type: "t", Kind: tt.kind, Data: json.RawMessage(tt.data)}, "ops")
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("compose() error = %v, want ErrInvalid", err)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %q, want it to contain %q", err, tt.want)
			}
		})
	}
}
