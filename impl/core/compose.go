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
	// codeBlockReserve covers the fences and line breaks of the code block the
	// transport puts the payload into.
	codeBlockReserve = 10
	// minDetailsLength is the shortest piece of details worth showing.
	minDetailsLength = 40
)

// template builds the text of one kind of message from its data. The text must
// fit into limit UTF-16 code units.
type template func(data json.RawMessage, limit int) (string, error)

// detailedTemplate builds the text and the details of a message: the details go
// out as the payload, a code block under the text, kept as sent (line breaks
// included) and cut only to fit the message.
type detailedTemplate func(data json.RawMessage, limit int) (text, details string, err error)

var templates = map[string]detailedTemplate{
	entity.KindMarketingShipments: plain(marketingShipments),
	entity.KindTTNFiscalization:   plain(ttnFiscalization),
	entity.KindReserveCancels:     plain(reserveCancellations),
	entity.KindEventLog:           eventLog,
	entity.KindSiteExchangeError:  siteExchangeError,
	entity.KindTechLogDaily:       plain(techLogDaily),
	entity.KindTechLogAlert:       plain(techLogAlert),
	entity.KindDailySummary:       plain(dailySummary),
	entity.KindMetricsSummary:     metricsSummary,
}

// plain makes a template without details.
func plain(build template) detailedTemplate {
	return func(data json.RawMessage, limit int) (string, string, error) {
		text, err := build(data, limit)
		return text, "", err
	}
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
	text, details, err := build(msg.Data, limit)
	if err != nil {
		return nil, err
	}
	composed := *msg
	composed.Text = text
	composed.Payload = nil
	if details = fitDetails(details, limit-textLength(text)-codeBlockReserve); details != "" {
		composed.Payload = details
	}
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

// fitDetails trims the details and cuts them to room UTF-16 code units; details
// that would be left shorter than minDetailsLength are dropped.
func fitDetails(details string, room int) string {
	details = strings.TrimSpace(details)
	if details == "" || textLength(details) <= room {
		return details
	}
	if room < minDetailsLength {
		return ""
	}
	var sb strings.Builder
	used := 1 // the ellipsis
	for _, r := range details {
		n := len(utf16.Encode([]rune{r}))
		if used+n > room {
			break
		}
		sb.WriteRune(r)
		used += n
	}
	return sb.String() + "…"
}

type eventLogData struct {
	Date    string `json:"date"`
	Level   string `json:"level"`
	Event   string `json:"event"`
	User    string `json:"user"`
	Source  string `json:"source"`
	Comment string `json:"comment"`
	Repeats *struct {
		Count int `json:"count"`
		Hours int `json:"hours"`
	} `json:"repeats"`
}

var eventLogLevels = map[string]string{
	"error":   "Помилка",
	"warning": "Попередження",
}

// eventLog reports an error or a warning of the 1C event log; the comment of the
// record goes out as the details.
func eventLog(raw json.RawMessage, _ int) (string, string, error) {
	var data eventLogData
	if err := json.Unmarshal(raw, &data); err != nil {
		return "", "", dataError(err)
	}
	date, err := dateTimeValue("date", data.Date)
	if err != nil {
		return "", "", err
	}
	level, ok := eventLogLevels[data.Level]
	if !ok {
		return "", "", invalid("data.level must be error or warning")
	}
	event, err := requiredValue("event", data.Event)
	if err != nil {
		return "", "", err
	}
	lines := []string{date, "Рівень: " + level, "Подія: " + event}
	if user := plainValue(data.User); user != "" {
		lines = append(lines, "Користувач: "+user)
	}
	if source := plainValue(data.Source); source != "" {
		lines = append(lines, "Об'єкт: "+source)
	}
	if data.Repeats != nil {
		if data.Repeats.Count < 1 || data.Repeats.Hours < 1 {
			return "", "", invalid("data.repeats.count and data.repeats.hours must be positive")
		}
		lines = append(lines, fmt.Sprintf("Повторюється: %d раз за %d год", data.Repeats.Count, data.Repeats.Hours))
	}
	return strings.Join(lines, "\n"), data.Comment, nil
}

type siteExchangeErrorData struct {
	Site       string `json:"site"`
	Driver     string `json:"driver"`
	Action     string `json:"action"`
	Code       string `json:"code"`
	Operation  string `json:"operation"`
	EventKey   string `json:"event_key"`
	Target     string `json:"target"`
	ExternalID string `json:"external_id"`
	Details    string `json:"details"`
}

// siteExchangeError reports an ERROR or FATAL event of an exchange with a site;
// the text of the error goes out as the details.
func siteExchangeError(raw json.RawMessage, _ int) (string, string, error) {
	var data siteExchangeErrorData
	if err := json.Unmarshal(raw, &data); err != nil {
		return "", "", dataError(err)
	}
	site, err := requiredValue("site", data.Site)
	if err != nil {
		return "", "", err
	}
	action, err := requiredValue("action", data.Action)
	if err != nil {
		return "", "", err
	}
	code, err := requiredValue("code", data.Code)
	if err != nil {
		return "", "", err
	}
	operation, err := requiredValue("operation", data.Operation)
	if err != nil {
		return "", "", err
	}
	head := fmt.Sprintf("Сайт: %s\nДія: %s, код: %s", site, action, code)
	if driver := plainValue(data.Driver); driver != "" {
		head = fmt.Sprintf("Сайт: %s (%s)\nДія: %s, код: %s", site, driver, action, code)
	}
	lines := []string{head}
	if key := plainValue(data.EventKey); key != "" {
		operation += " " + key
	}
	lines = append(lines, "Операція: "+operation)
	if target := plainValue(data.Target); target != "" {
		lines = append(lines, "Об'єкт: "+target)
	}
	if id := plainValue(data.ExternalID); id != "" {
		lines = append(lines, "Зовнішній ID: "+id)
	}
	return strings.Join(lines, "\n"), data.Details, nil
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

// dateTimeValue turns a YYYY-MM-DDTHH:MM:SS local time into the form people read.
func dateTimeValue(field, value string) (string, error) {
	if value == "" {
		return "", invalid("data.%s is required", field)
	}
	moment, err := time.Parse("2006-01-02T15:04:05", value)
	if err != nil {
		return "", invalid("data.%s must be a YYYY-MM-DDTHH:MM:SS time", field)
	}
	return moment.Format("02.01.2006 15:04:05"), nil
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
