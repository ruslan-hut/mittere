package core

import (
	"encoding/json"
	"errors"
	"mittere/entity"
	"mittere/impl/telegram"
	"strings"
	"testing"
)

func composeText(t *testing.T, kind, data string) *entity.Message {
	t.Helper()
	got, err := compose(&entity.Message{Type: "t", Kind: kind, Data: json.RawMessage(data)}, "ops")
	if err != nil {
		t.Fatalf("compose() error = %v", err)
	}
	return got
}

func TestComposeTechLogDaily(t *testing.T) {
	tests := []struct {
		name string
		data string
		want string
	}{
		{
			name: "normal day without the previous one",
			data: `{"date":"2026-12-17","records":12345,"exceptions":120,"deadlocks":0,"timeouts":1,"users_with_errors":3}`,
			want: "*Технологічний журнал за 17.12.2026: норма*\nЗаписів 12345\nВинятків 120\n" +
				"Взаємоблокування 0, таймаути 1, користувачів з помилками 3",
		},
		{
			name: "normal day against the previous one",
			data: `{"date":"2026-12-17","records":100,"records_prev":90,"exceptions":5,"exceptions_prev":5,"users_with_errors":0}`,
			want: "*Технологічний журнал за 17.12.2026: норма*\nЗаписів 100 (+10 до попередньої доби)\nВинятків 5 (без змін)\n" +
				"Взаємоблокування 0, таймаути 0, користувачів з помилками 0",
		},
		{
			name: "day with issues and a failing exchange",
			data: `{"date":"2026-12-17","records":100,"records_prev":110,"exceptions":300,"users_with_errors":2,
				"issues":[{"code":"deadlocks","value":2},{"code":"exceptions_over","threshold":200},
					{"code":"exceptions_growth","value":300,"prev":100},{"code":"users","value":12,"threshold":10},
					{"code":"duration","value":90,"threshold":60},{"code":"signature","signature":"SQL Server","value":3},
					{"code":"timeouts","value":4}],
				"exchanges":[{"site":"Cherry Pick","runs":0,"requests":0,"peak":0,"errors":0},{"site":"B2B","runs":96,"requests":1200,"peak":3.5,"errors":2}],
				"files":24,"processes":5,"foreign":7,"admin":1,"proc":3,
				"top_exceptions":[{"name":"Помилка *X*","count":5}],"top_contexts":[{"name":"ОбщийМодуль.Y","count":4}],
				"top_users":[{"name":"Руслан","count":2}]}`,
			want: "*Технологічний журнал за 17.12.2026: увага*\nЗаписів 100 (-10 до попередньої доби)\nВинятків 300\n" +
				"\n*Перевищення*\nВзаємоблокування: 2\nВинятків більше за поріг 200 за добу\n" +
				"Зростання винятків: 300 проти 100 за попередню добу\nКористувачів з помилками 12 при порозі 10\n" +
				"Найдовша подія 90 с при порозі 60 с\nКонтрольована сигнатура «SQL Server»: 3\nТаймаути на блокуваннях: 4\n" +
				"\n*Обміни з помилками*\nCherry Pick: запусків 0, запитів 0, пік 0 с, помилок 0\n" +
				"B2B: запусків 96, запитів 1200, пік 3.5 с, помилок 2\n" +
				"\n*Стабільність*\nФайлів 24, процесів 5\nВинятків сусідніх баз пропущено: 7\nАдміністративні операції 1, події процесів 3\n" +
				"\n*Винятки*\n5 x Помилка X\n\n*Контексти*\n4 x ОбщийМодуль.Y\n\n*Користувачі з помилками: 2*\n2 x Руслан",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := composeText(t, entity.KindTechLogDaily, tt.data); got.Text != tt.want {
				t.Errorf("text = %q\nwant   %q", got.Text, tt.want)
			}
		})
	}
}

func TestComposeTechLogAlert(t *testing.T) {
	got := composeText(t, entity.KindTechLogAlert,
		`{"hour":"2026-12-18T13:00:00","deadlocks":1,"timeouts":0,"signatures":[{"signature":"SQL Server","count":2}]}`)
	want := "Технологічний журнал, тривога 18.12.2026 13:00\nВзаємоблокування: 1\nКонтрольована сигнатура «SQL Server»: 2"
	if got.Text != want {
		t.Errorf("text = %q, want %q", got.Text, want)
	}
}

func TestComposeDailySummary(t *testing.T) {
	got := composeText(t, entity.KindDailySummary, `{"date":"2026-12-18",
		"channels":[{"channel":"Роздріб","orders":5,"new_clients":1,"total":12345.6},{"channel":"","orders":1,"new_clients":0,"total":10}],
		"total":12355.6,"orders":6,"new_clients":1,
		"top_clients":[{"name":"ФОП Приклад","total":5000}],"top_products":[{"name":"Гель","total":700.49}]}`)
	want := "Очікувані продажі за 18.12.2026\n= = = = =\n*Роздріб* = [5:1] 12346\n*...* = [1:0] 10\n= = = = =\n" +
		"Всього замовлень на суму: *12356*\nКількість замовлень: 6\nНові клієнти: 1\n" +
		"\n*Топ 5 клієнтів*:\n= = = = =\nФОП Приклад: 5000\n\n*Топ 5 товарів*:\n= = = = =\nГель: 700"
	if got.Text != want {
		t.Errorf("text = %q\nwant   %q", got.Text, want)
	}
}

func TestComposeMetricsSummary(t *testing.T) {
	got := composeText(t, entity.KindMetricsSummary, `{"date":"2026-12-18","rows":[
		{"ref":"Cherry Pick","parameter":"Request count","counter":true,"total":96},
		{"ref":"Cherry Pick","parameter":"Request duration","counter":true,"total":3725},
		{"parameter":"Queue size","counter":false,"min":0,"max":12.5}]}`)
	if got.Text != "Метрики за 18.12.2026" {
		t.Errorf("text = %q", got.Text)
	}
	want := "[Cherry Pick] Request count = 96\n[Cherry Pick] Request duration = 1h 2m 5s\nQueue size MIN/MAX 0/12.5"
	if got.Payload != want {
		t.Errorf("details = %q, want %q", got.Payload, want)
	}

	empty := composeText(t, entity.KindMetricsSummary, `{"date":"2026-12-18","rows":[]}`)
	if empty.Text != "Метрики за 18.12.2026: записів немає" || empty.Payload != nil {
		t.Errorf("empty = %q, %v", empty.Text, empty.Payload)
	}
}

func TestComposeReportsFitTelegramLimit(t *testing.T) {
	long := strings.Repeat("дуже довгий текст винятку ", 20)
	top := `[` + strings.TrimSuffix(strings.Repeat(`{"name":"`+long+`","count":1},`, 5), ",") + `]`
	data := `{"date":"2026-12-17","records":1,"exceptions":1,"issues":[{"code":"deadlocks","value":1}],` +
		`"top_exceptions":` + top + `,"top_contexts":` + top + `,"top_users":` + top + `}`
	got := composeText(t, entity.KindTechLogDaily, data)
	got.Topic = "ops"
	if n := textLength(strings.ReplaceAll((&telegram.TgBot{}).Format(got), `\`, "")); n > maxMessageLength {
		t.Errorf("rendered length = %d, want at most %d", n, maxMessageLength)
	}
}

func TestComposeReportsRefuse(t *testing.T) {
	tests := []struct {
		name string
		kind string
		data string
		want string
	}{
		{"techlog without date", entity.KindTechLogDaily, `{"records":1,"exceptions":1}`, "data.date is required"},
		{"techlog without records", entity.KindTechLogDaily, `{"date":"2026-12-17","exceptions":1}`, "data.records is required"},
		{"techlog without exceptions", entity.KindTechLogDaily, `{"date":"2026-12-17","records":1}`, "data.exceptions is required"},
		{"techlog unknown issue", entity.KindTechLogDaily, `{"date":"2026-12-17","records":1,"exceptions":1,"issues":[{"code":"x"}]}`, `data.issues[0].code "x" is unknown`},
		{"techlog signature without text", entity.KindTechLogDaily, `{"date":"2026-12-17","records":1,"exceptions":1,"issues":[{"code":"signature","value":1}]}`, "data.issues[0].signature is required"},
		{"techlog exchange without site", entity.KindTechLogDaily, `{"date":"2026-12-17","records":1,"exceptions":1,"exchanges":[{"runs":0}]}`, "data.exchanges[0].site is required"},
		{"alert with nothing", entity.KindTechLogAlert, `{"hour":"2026-12-18T13:00:00","deadlocks":0}`, "nothing to alert of"},
		{"alert hour without time", entity.KindTechLogAlert, `{"hour":"2026-12-18","deadlocks":1}`, "data.hour must be"},
		{"summary without channels", entity.KindDailySummary, `{"date":"2026-12-18","channels":[]}`, "data.channels must not be empty"},
		{"metrics without date", entity.KindMetricsSummary, `{"rows":[]}`, "data.date is required"},
		{"metrics row without parameter", entity.KindMetricsSummary, `{"date":"2026-12-18","rows":[{"counter":true}]}`, "data.rows[0].parameter is required"},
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
