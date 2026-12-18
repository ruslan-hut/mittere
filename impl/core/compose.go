package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"mittere/entity"
	"strings"
	"time"
	"unicode/utf16"
)

const (
	// maxMessageLength is the Telegram limit on one message, counted in UTF-16
	// code units after the markup is parsed.
	maxMessageLength = 4096
	// headerReserve covers what the transport adds around type, subject and
	// text: the colon, the hash, spaces and line breaks.
	headerReserve = 16
	// maxValueLength caps one value of the data, in characters, so a single
	// runaway name cannot push the rest out of the message.
	maxValueLength = 200
)

// template builds the text of one kind of message from its data. The text must
// fit into limit UTF-16 code units.
type template func(data json.RawMessage, limit int) (string, error)

var templates = map[string]template{
	entity.KindMarketingShipments: marketingShipments,
	entity.KindTTNFiscalization:   ttnFiscalization,
	entity.KindReserveCancels:     reserveCancellations,
}

// compose builds the text of a message that carries data instead of text. The
// message of the caller is left as it was; one without a kind is returned as is.
func compose(msg *entity.Message, topic string) (*entity.Message, error) {
	hasData := len(msg.Data) > 0 && string(bytes.TrimSpace(msg.Data)) != "null"
	if msg.Kind == "" {
		if hasData {
			return nil, invalid("data needs a kind")
		}
		return msg, nil
	}
	build, ok := templates[msg.Kind]
	if !ok {
		return nil, invalid("unknown kind %q", msg.Kind)
	}
	if !hasData {
		return nil, invalid("kind %q needs data", msg.Kind)
	}

	subject := msg.Subject
	if subject == "" {
		subject = topic
	}
	limit := maxMessageLength - headerReserve - textLength(msg.Type) - textLength(subject)
	text, err := build(msg.Data, limit)
	if err != nil {
		return nil, err
	}
	composed := *msg
	composed.Text = text
	composed.Payload = nil
	return &composed, nil
}

// journalData decodes the data of a composed message for the journal.
func journalData(msg *entity.Message) (map[string]interface{}, error) {
	if msg.Kind == "" {
		return nil, nil
	}
	var data map[string]interface{}
	if err := json.Unmarshal(msg.Data, &data); err != nil {
		return nil, dataError(err)
	}
	return data, nil
}

type marketingShipmentsData struct {
	Warehouse string `json:"warehouse"`
	Customer  string `json:"customer"`
	Deadline  string `json:"deadline"`
	DaysLeft  *int   `json:"days_left"`
	Documents []struct {
		Number string `json:"number"`
		Date   string `json:"date"`
		Status string `json:"status"`
	} `json:"documents"`
}

// marketingShipments reminds of the last day to ship marketing materials: one
// message per warehouse, customer and number of days left.
func marketingShipments(raw json.RawMessage, limit int) (string, error) {
	var data marketingShipmentsData
	if err := json.Unmarshal(raw, &data); err != nil {
		return "", dataError(err)
	}
	warehouse, err := requiredValue("warehouse", data.Warehouse)
	if err != nil {
		return "", err
	}
	customer, err := requiredValue("customer", data.Customer)
	if err != nil {
		return "", err
	}
	deadline, err := dateValue("deadline", data.Deadline)
	if err != nil {
		return "", err
	}
	if data.DaysLeft == nil {
		return "", invalid("data.days_left is required")
	}
	if *data.DaysLeft < 0 {
		return "", invalid("data.days_left must not be negative")
	}
	if len(data.Documents) == 0 {
		return "", invalid("data.documents must not be empty")
	}

	title := fmt.Sprintf("До крайньої дати відвантаження маркетингової відправки — %d дн. (%s)", *data.DaysLeft, deadline)
	if *data.DaysLeft == 0 {
		title = fmt.Sprintf("Сьогодні крайня дата відвантаження маркетингової відправки (%s)", deadline)
	}
	head := fmt.Sprintf("%s\nКонтрагент: %s\nСклад: %s\nНакладні:", title, customer, warehouse)

	lines := make([]string, 0, len(data.Documents))
	for i, document := range data.Documents {
		field := fmt.Sprintf("documents[%d]", i)
		number, err := requiredValue(field+".number", document.Number)
		if err != nil {
			return "", err
		}
		date, err := dateValue(field+".date", document.Date)
		if err != nil {
			return "", err
		}
		status := "статус не вказано"
		if value := plainValue(document.Status); value != "" {
			status = "статус: " + value
		}
		lines = append(lines, fmt.Sprintf("• № %s від %s — %s", number, date, status))
	}
	return joinList(head, lines, limit)
}

type ttnFiscalizationData struct {
	Documents []struct {
		Number       string `json:"number"`
		Date         string `json:"date"`
		TTN          string `json:"ttn"`
		FiscalNumber string `json:"fiscal_number"`
	} `json:"documents"`
}

// ttnFiscalization lists the invoices whose cash-on-delivery payments were
// registered in the cash register during one run.
func ttnFiscalization(raw json.RawMessage, limit int) (string, error) {
	var data ttnFiscalizationData
	if err := json.Unmarshal(raw, &data); err != nil {
		return "", dataError(err)
	}
	if len(data.Documents) == 0 {
		return "", invalid("data.documents must not be empty")
	}
	lines := make([]string, 0, len(data.Documents))
	for i, document := range data.Documents {
		field := fmt.Sprintf("documents[%d]", i)
		number, date, err := documentValues(field, document.Number, document.Date)
		if err != nil {
			return "", err
		}
		ttn, err := requiredValue(field+".ttn", document.TTN)
		if err != nil {
			return "", err
		}
		line := fmt.Sprintf("• № %s від %s — ТТН %s", number, date, ttn)
		if fn := plainValue(document.FiscalNumber); fn != "" {
			line += ", ФН " + fn
		}
		lines = append(lines, line)
	}
	return joinList(fmt.Sprintf("Фіскалізовано накладних: %d", len(lines)), lines, limit)
}

type reserveCancellationsData struct {
	Documents []struct {
		Number string `json:"number"`
		Date   string `json:"date"`
	} `json:"documents"`
	Errors  int `json:"errors"`
	Skipped int `json:"skipped"`
}

// reserveCancellations reports the reserves whose term ran out and whose
// posting was cancelled during one run, with the counts of the failed and the
// skipped ones.
func reserveCancellations(raw json.RawMessage, limit int) (string, error) {
	var data reserveCancellationsData
	if err := json.Unmarshal(raw, &data); err != nil {
		return "", dataError(err)
	}
	if len(data.Documents) == 0 {
		return "", invalid("data.documents must not be empty")
	}
	if data.Errors < 0 {
		return "", invalid("data.errors must not be negative")
	}
	if data.Skipped < 0 {
		return "", invalid("data.skipped must not be negative")
	}
	lines := make([]string, 0, len(data.Documents))
	for i, document := range data.Documents {
		number, date, err := documentValues(fmt.Sprintf("documents[%d]", i), document.Number, document.Date)
		if err != nil {
			return "", err
		}
		lines = append(lines, fmt.Sprintf("• № %s від %s", number, date))
	}
	head := fmt.Sprintf("Контроль резервів: скасовано документів: %d", len(lines))
	if data.Errors > 0 {
		head += fmt.Sprintf("\nПомилок скасування: %d (подробиці в журналі реєстрації)", data.Errors)
	}
	if data.Skipped > 0 {
		head += fmt.Sprintf("\nПропущено (у роботі на складі): %d", data.Skipped)
	}
	return joinList(head+"\nДокументи:", lines, limit)
}

// documentValues checks the number and the date of one document of a list.
func documentValues(field, number, date string) (string, string, error) {
	number, err := requiredValue(field+".number", number)
	if err != nil {
		return "", "", err
	}
	date, err = dateValue(field+".date", date)
	if err != nil {
		return "", "", err
	}
	return number, date, nil
}

// joinList puts the lines under the head, replacing those that do not fit into
// the limit with their number.
func joinList(head string, lines []string, limit int) (string, error) {
	full := head + "\n" + strings.Join(lines, "\n")
	if textLength(full) <= limit {
		return full, nil
	}
	rest := func(n int) string { return fmt.Sprintf("\n… ще %d", n) }
	room := limit - textLength(head) - textLength(rest(len(lines)))
	if room < 0 {
		return "", invalid("type and subject leave no room for the text")
	}
	var sb strings.Builder
	sb.WriteString(head)
	shown := 0
	for _, line := range lines {
		room -= textLength(line) + 1
		if room < 0 {
			break
		}
		sb.WriteString("\n" + line)
		shown++
	}
	sb.WriteString(rest(len(lines) - shown))
	return sb.String(), nil
}

// plainValue makes a value safe to put into a text: the transport keeps "*" as
// bold markup, so it is removed, and line breaks are folded into spaces.
func plainValue(value string) string {
	value = strings.Join(strings.Fields(strings.ReplaceAll(value, "*", "")), " ")
	if runes := []rune(value); len(runes) > maxValueLength {
		value = string(runes[:maxValueLength-1]) + "…"
	}
	return value
}

func requiredValue(field, value string) (string, error) {
	value = plainValue(value)
	if value == "" {
		return "", invalid("data.%s is required", field)
	}
	return value, nil
}

// dateValue turns a YYYY-MM-DD date into the form people read.
func dateValue(field, value string) (string, error) {
	if value == "" {
		return "", invalid("data.%s is required", field)
	}
	date, err := time.Parse(time.DateOnly, value)
	if err != nil {
		return "", invalid("data.%s must be a YYYY-MM-DD date", field)
	}
	return date.Format("02.01.2006"), nil
}

func textLength(text string) int {
	return len(utf16.Encode([]rune(text)))
}

func invalid(format string, args ...interface{}) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// dataError names the field of the data that has the wrong type.
func dataError(err error) error {
	var typeErr *json.UnmarshalTypeError
	if !errors.As(err, &typeErr) {
		return invalid("data: %s", err)
	}
	if typeErr.Field == "" {
		return invalid("data must be an object, got %s", typeErr.Value)
	}
	return invalid("data.%s has a wrong type: %s", typeErr.Field, typeErr.Value)
}
