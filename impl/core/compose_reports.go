package core

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Templates of the reports 1C sends once a day or an hour: the technological
// log, the sales summary and the metrics.

type counter struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type techLogIssue struct {
	Code      string `json:"code"`
	Value     int    `json:"value"`
	Threshold int    `json:"threshold"`
	Prev      int    `json:"prev"`
	Signature string `json:"signature"`
}

type exchangeHealth struct {
	Site     string  `json:"site"`
	Runs     int     `json:"runs"`
	Requests float64 `json:"requests"`
	Peak     float64 `json:"peak"`
	Errors   int     `json:"errors"`
}

type techLogDailyData struct {
	Date            string           `json:"date"`
	Records         *int             `json:"records"`
	RecordsPrev     *int             `json:"records_prev"`
	Exceptions      *int             `json:"exceptions"`
	ExceptionsPrev  *int             `json:"exceptions_prev"`
	Deadlocks       int              `json:"deadlocks"`
	Timeouts        int              `json:"timeouts"`
	UsersWithErrors int              `json:"users_with_errors"`
	Issues          []techLogIssue   `json:"issues"`
	Exchanges       []exchangeHealth `json:"exchanges"`
	Files           int              `json:"files"`
	Processes       int              `json:"processes"`
	Foreign         int              `json:"foreign"`
	Admin           int              `json:"admin"`
	Proc            int              `json:"proc"`
	TopExceptions   []counter        `json:"top_exceptions"`
	TopContexts     []counter        `json:"top_contexts"`
	TopUsers        []counter        `json:"top_users"`
}

// techLogDaily is the daily report of the technological log. On a normal day it
// stays short; when there are issues or failing exchanges it lists the details.
func techLogDaily(raw json.RawMessage, limit int) (string, error) {
	var data techLogDailyData
	if err := json.Unmarshal(raw, &data); err != nil {
		return "", dataError(err)
	}
	date, err := dateValue("date", data.Date)
	if err != nil {
		return "", err
	}
	if data.Records == nil {
		return "", invalid("data.records is required")
	}
	if data.Exceptions == nil {
		return "", invalid("data.exceptions is required")
	}

	issues := make([]string, 0, len(data.Issues))
	for i, issue := range data.Issues {
		line, err := techLogIssueLine(fmt.Sprintf("issues[%d]", i), issue)
		if err != nil {
			return "", err
		}
		issues = append(issues, line)
	}
	exchanges := make([]string, 0, len(data.Exchanges))
	for i, row := range data.Exchanges {
		site, err := requiredValue(fmt.Sprintf("exchanges[%d].site", i), row.Site)
		if err != nil {
			return "", err
		}
		exchanges = append(exchanges, fmt.Sprintf("%s: запусків %d, запитів %s, пік %s с, помилок %d",
			site, row.Runs, number(row.Requests), number(row.Peak), row.Errors))
	}
	alarm := len(issues) > 0 || len(exchanges) > 0

	state := "норма"
	if alarm {
		state = "увага"
	}
	lines := []string{
		fmt.Sprintf("*Технологічний журнал за %s: %s*", date, state),
		fmt.Sprintf("Записів %d%s", *data.Records, trend(*data.Records, data.RecordsPrev)),
		fmt.Sprintf("Винятків %d%s", *data.Exceptions, trend(*data.Exceptions, data.ExceptionsPrev)),
	}
	if !alarm {
		lines = append(lines, fmt.Sprintf("Взаємоблокування %d, таймаути %d, користувачів з помилками %d",
			data.Deadlocks, data.Timeouts, data.UsersWithErrors))
		return fitText(strings.Join(lines, "\n"), limit), nil
	}

	lines = appendBlock(lines, "Перевищення", issues)
	lines = appendBlock(lines, "Обміни з помилками", exchanges)

	stability := []string{fmt.Sprintf("Файлів %d, процесів %d", data.Files, data.Processes)}
	if data.Foreign > 0 {
		stability = append(stability, fmt.Sprintf("Винятків сусідніх баз пропущено: %d", data.Foreign))
	}
	stability = append(stability, fmt.Sprintf("Адміністративні операції %d, події процесів %d", data.Admin, data.Proc))
	lines = appendBlock(lines, "Стабільність", stability)

	lines = appendBlock(lines, "Винятки", counterLines(data.TopExceptions))
	lines = appendBlock(lines, "Контексти", counterLines(data.TopContexts))
	lines = appendBlock(lines, fmt.Sprintf("Користувачі з помилками: %d", data.UsersWithErrors), counterLines(data.TopUsers))

	return fitText(strings.Join(lines, "\n"), limit), nil
}

// techLogIssueLine describes one threshold the day went over.
func techLogIssueLine(field string, issue techLogIssue) (string, error) {
	switch issue.Code {
	case "deadlocks":
		return fmt.Sprintf("Взаємоблокування: %d", issue.Value), nil
	case "timeouts":
		return fmt.Sprintf("Таймаути на блокуваннях: %d", issue.Value), nil
	case "exceptions_over":
		return fmt.Sprintf("Винятків більше за поріг %d за добу", issue.Threshold), nil
	case "exceptions_growth":
		return fmt.Sprintf("Зростання винятків: %d проти %d за попередню добу", issue.Value, issue.Prev), nil
	case "users":
		return fmt.Sprintf("Користувачів з помилками %d при порозі %d", issue.Value, issue.Threshold), nil
	case "duration":
		return fmt.Sprintf("Найдовша подія %d с при порозі %d с", issue.Value, issue.Threshold), nil
	case "signature":
		signature, err := requiredValue(field+".signature", issue.Signature)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Контрольована сигнатура «%s»: %d", signature, issue.Value), nil
	}
	return "", invalid("data.%s.code %q is unknown", field, issue.Code)
}

type techLogAlertData struct {
	Hour       string `json:"hour"`
	Deadlocks  int    `json:"deadlocks"`
	Timeouts   int    `json:"timeouts"`
	Signatures []struct {
		Signature string `json:"signature"`
		Count     int    `json:"count"`
	} `json:"signatures"`
}

// techLogAlert warns of deadlocks, lock timeouts and watched signatures found in
// one hour of the technological log.
func techLogAlert(raw json.RawMessage, limit int) (string, error) {
	var data techLogAlertData
	if err := json.Unmarshal(raw, &data); err != nil {
		return "", dataError(err)
	}
	hour, err := dateTimeValue("hour", data.Hour)
	if err != nil {
		return "", err
	}
	lines := []string{"Технологічний журнал, тривога " + strings.TrimSuffix(hour, ":00")}
	if data.Deadlocks > 0 {
		lines = append(lines, fmt.Sprintf("Взаємоблокування: %d", data.Deadlocks))
	}
	if data.Timeouts > 0 {
		lines = append(lines, fmt.Sprintf("Таймаути на блокуваннях: %d", data.Timeouts))
	}
	for i, s := range data.Signatures {
		signature, err := requiredValue(fmt.Sprintf("signatures[%d].signature", i), s.Signature)
		if err != nil {
			return "", err
		}
		lines = append(lines, fmt.Sprintf("Контрольована сигнатура «%s»: %d", signature, s.Count))
	}
	if len(lines) == 1 {
		return "", invalid("data has nothing to alert of")
	}
	return fitText(strings.Join(lines, "\n"), limit), nil
}

type amount struct {
	Name  string  `json:"name"`
	Total float64 `json:"total"`
}

type dailySummaryData struct {
	Date     string `json:"date"`
	Channels []struct {
		Channel    string  `json:"channel"`
		Orders     int     `json:"orders"`
		NewClients int     `json:"new_clients"`
		Total      float64 `json:"total"`
	} `json:"channels"`
	Total       float64  `json:"total"`
	Orders      int      `json:"orders"`
	NewClients  int      `json:"new_clients"`
	TopClients  []amount `json:"top_clients"`
	TopProducts []amount `json:"top_products"`
}

// dailySummary is the expected sales of a day by sales channel, with the top
// clients and products.
func dailySummary(raw json.RawMessage, limit int) (string, error) {
	var data dailySummaryData
	if err := json.Unmarshal(raw, &data); err != nil {
		return "", dataError(err)
	}
	date, err := dateValue("date", data.Date)
	if err != nil {
		return "", err
	}
	if len(data.Channels) == 0 {
		return "", invalid("data.channels must not be empty")
	}
	const rule = "= = = = ="
	lines := []string{"Очікувані продажі за " + date, rule}
	for _, ch := range data.Channels {
		channel := plainValue(ch.Channel)
		if channel == "" {
			channel = "..."
		}
		lines = append(lines, fmt.Sprintf("*%s* = [%d:%d] %s", channel, ch.Orders, ch.NewClients, money(ch.Total)))
	}
	lines = append(lines, rule,
		fmt.Sprintf("Всього замовлень на суму: *%s*", money(data.Total)),
		fmt.Sprintf("Кількість замовлень: %d", data.Orders),
		fmt.Sprintf("Нові клієнти: %d", data.NewClients))
	lines = appendTop(lines, "Топ 5 клієнтів", data.TopClients, rule)
	lines = appendTop(lines, "Топ 5 товарів", data.TopProducts, rule)
	return fitText(strings.Join(lines, "\n"), limit), nil
}

type metricsSummaryData struct {
	Date string `json:"date"`
	Rows []struct {
		Ref       string  `json:"ref"`
		Parameter string  `json:"parameter"`
		Counter   bool    `json:"counter"`
		Total     float64 `json:"total"`
		Min       float64 `json:"min"`
		Max       float64 `json:"max"`
	} `json:"rows"`
}

// metricsSummary lists the metrics of a day: the sum of each counter, the
// minimum and maximum of each gauge. The list goes out as the details.
func metricsSummary(raw json.RawMessage, _ int) (string, string, error) {
	var data metricsSummaryData
	if err := json.Unmarshal(raw, &data); err != nil {
		return "", "", dataError(err)
	}
	date, err := dateValue("date", data.Date)
	if err != nil {
		return "", "", err
	}
	if len(data.Rows) == 0 {
		return "Метрики за " + date + ": записів немає", "", nil
	}
	lines := make([]string, 0, len(data.Rows))
	for i, row := range data.Rows {
		parameter, err := requiredValue(fmt.Sprintf("rows[%d].parameter", i), row.Parameter)
		if err != nil {
			return "", "", err
		}
		if ref := plainValue(row.Ref); ref != "" {
			parameter = "[" + ref + "] " + parameter
		}
		switch {
		case row.Counter && strings.Contains(row.Parameter, "duration"):
			lines = append(lines, parameter+" = "+duration(row.Total))
		case row.Counter:
			lines = append(lines, parameter+" = "+number(row.Total))
		default:
			lines = append(lines, fmt.Sprintf("%s MIN/MAX %s/%s", parameter, number(row.Min), number(row.Max)))
		}
	}
	return "Метрики за " + date, strings.Join(lines, "\n"), nil
}

// appendBlock adds a bold title and its lines after an empty line; a block
// without lines is left out.
func appendBlock(lines []string, title string, block []string) []string {
	if len(block) == 0 {
		return lines
	}
	lines = append(lines, "", "*"+title+"*")
	return append(lines, block...)
}

func appendTop(lines []string, title string, top []amount, rule string) []string {
	if len(top) == 0 {
		return lines
	}
	lines = append(lines, "", "*"+title+"*:", rule)
	for _, row := range top {
		lines = append(lines, fmt.Sprintf("%s: %s", plainValue(row.Name), money(row.Total)))
	}
	return lines
}

func counterLines(rows []counter) []string {
	lines := make([]string, 0, len(rows))
	for _, row := range rows {
		lines = append(lines, fmt.Sprintf("%d x %s", row.Count, plainValue(row.Name)))
	}
	return lines
}

// trend marks the change of a value against the previous day; without the
// previous value there is no mark.
func trend(current int, prev *int) string {
	if prev == nil {
		return ""
	}
	delta := current - *prev
	if delta == 0 {
		return " (без змін)"
	}
	sign := ""
	if delta > 0 {
		sign = "+"
	}
	return fmt.Sprintf(" (%s%d до попередньої доби)", sign, delta)
}

// money rounds an amount to whole units, without digit grouping.
func money(value float64) string {
	return fmt.Sprintf("%.0f", value)
}

// number prints a value without trailing zeros.
func number(value float64) string {
	return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.2f", value), "0"), ".")
}

// duration prints seconds as 1h 2m 3s, the way 1C does.
func duration(value float64) string {
	seconds := int(value + 0.5)
	switch {
	case seconds < 60:
		return fmt.Sprintf("%ds", seconds)
	case seconds < 3600:
		return fmt.Sprintf("%dm %ds", seconds/60, seconds%60)
	}
	return fmt.Sprintf("%dh %dm %ds", seconds/3600, seconds%3600/60, seconds%60)
}

// fitText cuts a text that does not fit into the limit, marking the cut.
func fitText(text string, limit int) string {
	if textLength(text) <= limit {
		return text
	}
	return fitDetails(text, limit)
}
