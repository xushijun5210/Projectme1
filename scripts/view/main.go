package main

import (
	"context"
	"encoding/csv"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	defaultAddr              = "127.0.0.1:7777"
	defaultUsersPath         = "registered_c_users.csv"
	defaultCreatedEventsPath = "created_sports_events.csv"
	defaultActiveEventsPath  = "active_sports_events.csv"
	defaultExpiredEventsPath = "expired_sports_events.csv"
	defaultTradesPath        = "user_trades.csv"
	defaultLatestRows        = 20
	beijingTimeLayout        = "2006-01-02 15:04:05"
	prettyTimeLayout         = "2006年01月02日 15:04:05"
)

var beijingLocation = time.FixedZone("CST", 8*60*60)

type config struct {
	addr              string
	usersPath         string
	createdEventsPath string
	activeEventsPath  string
	expiredEventsPath string
	tradesPath        string
	latestRows        int
}

type record map[string]string

type csvFile struct {
	Label     string
	Path      string
	Exists    bool
	Header    []string
	Rows      []record
	UpdatedAt string
	Error     string
}

type userSummary struct {
	Total                int
	TodayTotal           int
	HistoricalTotal      int
	Registered           int
	TodayRegistered      int
	HistoricalRegistered int
	Failed               int
	WithParent           int
	LastRecordTime       string
}

type eventSummary struct {
	Created              int
	TodayCreated         int
	HistoricalCreated    int
	MainEvents           int
	TodayMainEvents      int
	HistoricalMainEvents int
	SubEvents            int
	TodaySubEvents       int
	HistoricalSubEvents  int
	Active               int
	TodayActive          int
	HistoricalActive     int
	Expired              int
	TodayExpired         int
	HistoricalExpired    int
	Failed               int
	Dirty                int
	Published            int
	Open                 int
	LastEventTime        string
	StatusCounts         []statusCount
	DirtyCounts          []statusCount
}

type statusCount struct {
	Name  string
	Count int
}

type eventRow struct {
	Source string
	Record record
}

type pageData struct {
	GeneratedAt  string
	UsersFile    csvFile
	EventFiles   []csvFile
	TradeFile    csvFile
	Users        userSummary
	Events       eventSummary
	Trades       tradeSummary
	LatestUsers  []record
	LatestEvents []eventRow
	LatestTrades []record
}

type tradeSummary struct {
	Total             int
	Success           int
	TodaySuccess      int
	HistoricalSuccess int
	Placed            int
	TodayPlaced       int
	HistoricalPlaced  int
	Pending           int
	TodayPending      int
	HistoricalPending int
	Settled           int
	TodaySettled      int
	HistoricalSettled int
	Failed            int
	TodayFailed       int
	HistoricalFailed  int
	TotalAmount       string
	TodayAmount       string
	HistoricalAmount  string
	LastTradeTime     string
}

func main() {
	cfg, err := parseConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "config error: %v\n", err)
		os.Exit(2)
	}

	tpl, err := template.New("dashboard").Funcs(template.FuncMap{
		"value":        fieldValue,
		"short":        shortValue,
		"empty":        isEmpty,
		"statusClass":  statusClass,
		"sourceClass":  sourceClass,
		"formatNumber": formatNumber,
		"money":        moneyValue,
		"bjTime":       formatBeijingValue,
		"sourceLabel":  sourceLabel,
		"statusLabel":  statusLabel,
		"tradeStatus":  tradeStatusLabel,
		"tradeClass":   tradeStatusClass,
		"eventType":    eventTypeLabel,
		"playType":     playTypeLabel,
		"category":     categoryLabel,
		"rowErrors":    rowErrors,
	}).Parse(dashboardHTML)
	if err != nil {
		fmt.Fprintf(os.Stderr, "template error: %v\n", err)
		os.Exit(1)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		data := loadPageData(cfg)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := tpl.Execute(w, data); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})

	server := &http.Server{
		Addr:              cfg.addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		fmt.Fprintf(os.Stderr, "walletone view: http://%s\n", cfg.addr)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintf(os.Stderr, "view server error: %v\n", err)
			stop()
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		fmt.Fprintf(os.Stderr, "shutdown error: %v\n", err)
	}
}

func parseConfig() (config, error) {
	var cfg config
	flag.StringVar(&cfg.addr, "addr", envOrDefault(defaultAddr, "WALLETONE_VIEW_ADDR"), "看板监听地址")
	flag.StringVar(&cfg.usersPath, "users", envOrDefault(defaultUsersPath, "WALLETONE_VIEW_USERS"), "用户注册 CSV")
	flag.StringVar(&cfg.createdEventsPath, "events", envOrDefault(defaultCreatedEventsPath, "WALLETONE_VIEW_EVENTS"), "事件创建 CSV")
	flag.StringVar(&cfg.activeEventsPath, "active-events", envOrDefault(defaultActiveEventsPath, "WALLETONE_VIEW_ACTIVE_EVENTS"), "正在上架事件 CSV")
	flag.StringVar(&cfg.expiredEventsPath, "expired-events", envOrDefault(defaultExpiredEventsPath, "WALLETONE_VIEW_EXPIRED_EVENTS"), "已过期事件 CSV")
	flag.StringVar(&cfg.tradesPath, "trades", envOrDefault(defaultTradesPath, "WALLETONE_VIEW_TRADES"), "交易流水 CSV")
	flag.IntVar(&cfg.latestRows, "latest", envIntOrDefault(defaultLatestRows, "WALLETONE_VIEW_LATEST"), "每个列表展示的最新行数")
	flag.Parse()

	cfg.addr = strings.TrimSpace(cfg.addr)
	cfg.usersPath = strings.TrimSpace(cfg.usersPath)
	cfg.createdEventsPath = strings.TrimSpace(cfg.createdEventsPath)
	cfg.activeEventsPath = strings.TrimSpace(cfg.activeEventsPath)
	cfg.expiredEventsPath = strings.TrimSpace(cfg.expiredEventsPath)
	cfg.tradesPath = strings.TrimSpace(cfg.tradesPath)
	if cfg.addr == "" {
		return cfg, errors.New("addr is required")
	}
	if cfg.latestRows <= 0 {
		return cfg, errors.New("latest must be greater than 0")
	}
	return cfg, nil
}

func loadPageData(cfg config) pageData {
	users := loadCSVFile("用户记录", cfg.usersPath)
	created := loadCSVFile("事件流水", cfg.createdEventsPath)
	active := loadCSVFile("正在上架事件", cfg.activeEventsPath)
	expired := loadCSVFile("已过期事件汇总", cfg.expiredEventsPath)
	trades := loadCSVFile("交易流水", cfg.tradesPath)
	eventFiles := []csvFile{active, expired, created}

	return pageData{
		GeneratedAt: formatPrettyBeijingTime(time.Now()),
		UsersFile:   users,
		EventFiles:  eventFiles,
		TradeFile:   trades,
		Users:       summarizeUsers(users),
		Events:      summarizeEvents(created, active, expired),
		Trades:      summarizeTrades(trades),
		LatestUsers: latestRecords(users.Rows, cfg.latestRows),
		LatestEvents: latestEventRows([]eventRow{
			{Source: "active"},
			{Source: "expired"},
			{Source: "created"},
		}, active.Rows, expired.Rows, created.Rows, cfg.latestRows),
		LatestTrades: latestRecords(trades.Rows, cfg.latestRows),
	}
}

func loadCSVFile(label, path string) csvFile {
	result := csvFile{Label: label, Path: path}
	if path == "" {
		result.Error = "path is empty"
		return result
	}
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return result
		}
		result.Error = err.Error()
		return result
	}
	result.Exists = true
	result.UpdatedAt = formatBeijingTime(info.ModTime())

	file, err := os.Open(path)
	if err != nil {
		result.Error = err.Error()
		return result
	}
	defer file.Close()

	reader := csv.NewReader(file)
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true
	reader.TrimLeadingSpace = true

	header, err := reader.Read()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return result
		}
		result.Error = err.Error()
		return result
	}
	result.Header = normalizeHeader(header)

	for {
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			result.Error = err.Error()
			break
		}
		if isBlankRow(row) {
			continue
		}
		if isHeaderEchoRow(result.Header, row) {
			continue
		}
		result.Rows = append(result.Rows, rowToRecord(result.Header, row))
	}
	return result
}

func normalizeHeader(header []string) []string {
	out := make([]string, len(header))
	seen := map[string]int{}
	for i, value := range header {
		key := strings.TrimSpace(value)
		if key == "" {
			key = fmt.Sprintf("column_%d", i+1)
		}
		if n := seen[key]; n > 0 {
			seen[key] = n + 1
			key = fmt.Sprintf("%s_%d", key, n+1)
		} else {
			seen[key] = 1
		}
		out[i] = key
	}
	return out
}

func rowToRecord(header, row []string) record {
	rec := record{}
	for i, key := range header {
		if i < len(row) {
			rec[key] = strings.TrimSpace(row[i])
		} else {
			rec[key] = ""
		}
	}
	for i := len(header); i < len(row); i++ {
		rec[fmt.Sprintf("extra_%d", i-len(header)+1)] = strings.TrimSpace(row[i])
	}
	return rec
}

func isBlankRow(row []string) bool {
	for _, value := range row {
		if strings.TrimSpace(value) != "" {
			return false
		}
	}
	return true
}

func isHeaderEchoRow(header, row []string) bool {
	if len(header) == 0 || len(row) == 0 {
		return false
	}
	matched := 0
	for i := 0; i < len(header) && i < len(row); i++ {
		if strings.TrimSpace(row[i]) != strings.TrimSpace(header[i]) {
			return false
		}
		matched++
	}
	return matched > 0
}

func summarizeUsers(file csvFile) userSummary {
	return summarizeUsersAt(file, time.Now())
}

func summarizeUsersAt(file csvFile, now time.Time) userSummary {
	var s userSummary
	for _, row := range file.Rows {
		s.Total++
		if isRowOnBeijingDay(firstNonEmpty(row["time"], row["created_at"], row["updated_at"]), now) {
			s.TodayTotal++
		} else {
			s.HistoricalTotal++
		}
		if isUserSuccess(row) {
			s.Registered++
			if isRowOnBeijingDay(firstNonEmpty(row["time"], row["created_at"], row["updated_at"]), now) {
				s.TodayRegistered++
			} else {
				s.HistoricalRegistered++
			}
		} else {
			s.Failed++
		}
		if strings.TrimSpace(row["parent_address"]) != "" {
			s.WithParent++
		}
		if t := row["time"]; t != "" {
			s.LastRecordTime = t
		}
	}
	return s
}

func isUserSuccess(row record) bool {
	if strings.TrimSpace(row["error"]) != "" {
		return false
	}
	code := strings.TrimSpace(row["register_code"])
	return code == "2000" || strings.EqualFold(row["register_message"], "dry run")
}

func summarizeEvents(created, active, expired csvFile) eventSummary {
	return summarizeEventsAt(created, active, expired, time.Now())
}

func summarizeEventsAt(created, active, expired csvFile, now time.Time) eventSummary {
	var s eventSummary
	statuses := map[string]int{}
	dirtyStatuses := map[string]int{}
	mainEvents := map[string]struct{}{}
	todayMainEvents := map[string]struct{}{}
	historicalMainEvents := map[string]struct{}{}
	subEvents := map[string]struct{}{}
	todaySubEvents := map[string]struct{}{}
	historicalSubEvents := map[string]struct{}{}
	for _, row := range created.Rows {
		isToday := isRowOnBeijingDay(firstNonEmpty(row["time"], row["created_at"], row["updated_at"]), now)
		if strings.TrimSpace(row["error"]) == "" {
			s.Created++
			if isToday {
				s.TodayCreated++
			} else {
				s.HistoricalCreated++
			}
			addEventUniqCount(mainEvents, todayMainEvents, historicalMainEvents, row["event_id"], isToday)
			addEventUniqCount(subEvents, todaySubEvents, historicalSubEvents, row["sub_id"], isToday)
		} else {
			s.Failed++
		}
		accumulateEventStatus(row, statuses, dirtyStatuses, &s)
		if t := firstNonEmpty(row["time"], row["created_at"], row["updated_at"]); t != "" {
			s.LastEventTime = t
		}
	}
	for _, row := range active.Rows {
		s.Active++
		if isRowOnBeijingDay(firstNonEmpty(row["time"], row["created_at"], row["updated_at"]), now) {
			s.TodayActive++
		} else {
			s.HistoricalActive++
		}
		accumulateEventStatus(row, statuses, dirtyStatuses, &s)
		if t := firstNonEmpty(row["time"], row["created_at"], row["updated_at"]); t != "" {
			s.LastEventTime = t
		}
	}
	for _, row := range expired.Rows {
		count := expiredRowCount(row)
		s.Expired += count
		if isExpiredSummaryRow(row) {
			if isRowOnBeijingDay(firstNonEmpty(row["last_archived_at"], row["date"], row["archived_at"]), now) {
				s.TodayExpired += count
			} else {
				s.HistoricalExpired += count
			}
			continue
		}
		if isRowOnBeijingDay(firstNonEmpty(row["archived_at"], row["time"], row["created_at"], row["updated_at"]), now) {
			s.TodayExpired += count
		} else {
			s.HistoricalExpired += count
		}
		accumulateEventStatus(row, statuses, dirtyStatuses, &s)
	}
	s.MainEvents = len(mainEvents)
	s.TodayMainEvents = len(todayMainEvents)
	s.HistoricalMainEvents = len(historicalMainEvents)
	s.SubEvents = len(subEvents)
	s.TodaySubEvents = len(todaySubEvents)
	s.HistoricalSubEvents = len(historicalSubEvents)
	s.StatusCounts = sortedStatusCounts(statuses)
	s.DirtyCounts = sortedStatusCounts(dirtyStatuses)
	return s
}

func summarizeTrades(file csvFile) tradeSummary {
	return summarizeTradesAt(file, time.Now())
}

func summarizeTradesAt(file csvFile, now time.Time) tradeSummary {
	var s tradeSummary
	var totalAmount float64
	var todayAmount float64
	var historicalAmount float64
	for _, row := range file.Rows {
		s.Total++
		isToday := isRowOnBeijingDay(firstNonEmpty(row["time"], row["created_at"], row["updated_at"]), now)
		success := strings.TrimSpace(row["error"]) == ""
		if success {
			s.Success++
			if isToday {
				s.TodaySuccess++
			} else {
				s.HistoricalSuccess++
			}
		} else {
			s.Failed++
			if isToday {
				s.TodayFailed++
			} else {
				s.HistoricalFailed++
			}
		}
		if isTradePlaced(row) {
			s.Placed++
			if isToday {
				s.TodayPlaced++
			} else {
				s.HistoricalPlaced++
			}
			if isTradePending(row) {
				s.Pending++
				if isToday {
					s.TodayPending++
				} else {
					s.HistoricalPending++
				}
			}
			if isTradeSettled(row) {
				s.Settled++
				if isToday {
					s.TodaySettled++
				} else {
					s.HistoricalSettled++
				}
			}
			if amt := strings.TrimSpace(row["amount"]); amt != "" {
				if parsed, err := strconv.ParseFloat(amt, 64); err == nil {
					totalAmount += parsed
					if isToday {
						todayAmount += parsed
					} else {
						historicalAmount += parsed
					}
				}
			}
		}
		if t := row["time"]; t != "" {
			s.LastTradeTime = t
		}
	}
	s.TotalAmount = formatAmount(totalAmount)
	s.TodayAmount = formatAmount(todayAmount)
	s.HistoricalAmount = formatAmount(historicalAmount)
	return s
}

func rowErrors(row record) string {
	return strings.TrimSpace(row["error"])
}

func addEventUniqCount(all, today, historical map[string]struct{}, raw string, isToday bool) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return
	}
	all[value] = struct{}{}
	if isToday {
		today[value] = struct{}{}
		return
	}
	historical[value] = struct{}{}
}

func isTradePlaced(row record) bool {
	return strings.TrimSpace(row["error"]) == "" && strings.TrimSpace(row["order_guid"]) != ""
}

func isTradePending(row record) bool {
	return isTradePlaced(row) && strings.EqualFold(strings.TrimSpace(row["status"]), "PENDING")
}

func isTradeSettled(row record) bool {
	return isTradePlaced(row) && strings.EqualFold(strings.TrimSpace(row["status"]), "SETTLED")
}

func accumulateEventStatus(row record, statuses, dirtyStatuses map[string]int, s *eventSummary) {
	mainStatus := strings.TrimSpace(firstNonEmpty(row["main_status"], row["event_status"], row["status"]))
	subStatus := strings.TrimSpace(firstNonEmpty(row["sub_status"], row["sub_event_status"]))
	if mainStatus != "" {
		if isDirtyEventStatus(mainStatus) {
			dirtyStatuses[mainStatus]++
			s.Dirty++
		} else {
			statuses[mainStatus]++
		}
		if strings.EqualFold(mainStatus, "PUBLISHED") {
			s.Published++
		}
	}
	if subStatus != "" {
		if isDirtyEventStatus(subStatus) {
			dirtyStatuses[subStatus]++
			s.Dirty++
		} else {
			statuses[subStatus]++
		}
		if strings.EqualFold(subStatus, "OPEN") {
			s.Open++
		}
	}
}

func isDirtyEventStatus(status string) bool {
	return strings.EqualFold(strings.TrimSpace(status), "PENDING")
}

func sortedStatusCounts(values map[string]int) []statusCount {
	out := make([]statusCount, 0, len(values))
	for name, count := range values {
		out = append(out, statusCount{Name: name, Count: count})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count == out[j].Count {
			return out[i].Name < out[j].Name
		}
		return out[i].Count > out[j].Count
	})
	return out
}

func latestRecords(rows []record, limit int) []record {
	if limit > len(rows) {
		limit = len(rows)
	}
	out := make([]record, 0, limit)
	for i := len(rows) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, rows[i])
	}
	return out
}

func latestEventRows(sources []eventRow, active, expired, created []record, limit int) []eventRow {
	var rows []eventRow
	if len(sources) != 3 {
		return rows
	}
	for _, row := range active {
		rows = append(rows, eventRow{Source: sources[0].Source, Record: row})
	}
	_ = expired
	for _, row := range created {
		rows = append(rows, eventRow{Source: sources[2].Source, Record: row})
	}
	if len(rows) == 0 {
		return rows
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return eventRowTime(rows[i]).After(eventRowTime(rows[j]))
	})
	if limit > len(rows) {
		limit = len(rows)
	}
	return rows[:limit]
}

func eventRowTime(row eventRow) time.Time {
	raw := firstNonEmpty(row.Record["time"], row.Record["archived_at"], row.Record["created_at"], row.Record["updated_at"])
	if parsed, ok := parseFlexibleTime(raw); ok {
		return parsed
	}
	return time.Time{}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func formatBeijingTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.In(beijingLocation).Format(beijingTimeLayout)
}

func formatBeijingValue(raw string) string {
	t, ok := parseFlexibleTime(raw)
	if !ok {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return "-"
		}
		return raw
	}
	return formatBeijingTime(t)
}

func formatPrettyBeijingTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	weekday := chineseWeekday(t.In(beijingLocation).Weekday())
	return fmt.Sprintf("%s %s", t.In(beijingLocation).Format(prettyTimeLayout), weekday)
}

func chineseWeekday(day time.Weekday) string {
	switch day {
	case time.Monday:
		return "星期一"
	case time.Tuesday:
		return "星期二"
	case time.Wednesday:
		return "星期三"
	case time.Thursday:
		return "星期四"
	case time.Friday:
		return "星期五"
	case time.Saturday:
		return "星期六"
	case time.Sunday:
		return "星期日"
	default:
		return ""
	}
}

func parseFlexibleTime(raw string) (time.Time, bool) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return time.Time{}, false
	}
	if len(value) == len("2006-01-02") {
		if parsed, err := time.ParseInLocation("2006-01-02", value, beijingLocation); err == nil {
			return parsed, true
		}
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05-07:00",
		"2006-01-02 15:04:05-07",
		"2006-01-02 15:04:05",
	}
	for _, layout := range layouts {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

func isRowOnBeijingDay(raw string, now time.Time) bool {
	parsed, ok := parseFlexibleTime(raw)
	if !ok {
		return false
	}
	rowDay := parsed.In(beijingLocation)
	nowDay := now.In(beijingLocation)
	return rowDay.Year() == nowDay.Year() && rowDay.YearDay() == nowDay.YearDay()
}

func isExpiredSummaryRow(row record) bool {
	return strings.TrimSpace(row["archived_count"]) != "" || (strings.TrimSpace(row["date"]) != "" && strings.TrimSpace(row["event_id"]) == "")
}

func expiredRowCount(row record) int {
	if value := strings.TrimSpace(row["archived_count"]); value != "" {
		if parsed, err := strconv.Atoi(value); err == nil && parsed > 0 {
			return parsed
		}
	}
	return 1
}

func fieldValue(row record, names ...string) string {
	for _, name := range names {
		if value := strings.TrimSpace(row[name]); value != "" {
			return value
		}
	}
	return "-"
}

func shortValue(value string, limit int) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "-"
	}
	if limit <= 0 || len(value) <= limit {
		return value
	}
	if strings.HasPrefix(value, "0x") && len(value) > 14 {
		return value[:8] + "..." + value[len(value)-6:]
	}
	return value[:limit-1] + "..."
}

func isEmpty(value string) bool {
	return strings.TrimSpace(value) == "" || strings.TrimSpace(value) == "-"
}

func statusClass(value string) string {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "PUBLISHED", "OPEN", "SETTLED", "OK", "SUCCESS", "2000":
		return "badge badge--good"
	case "DRAFT", "LOCKED", "ONGOING", "GRADING", "SKIPPED":
		return "badge badge--warn"
	case "CLOSED", "CANCELED", "FAILED", "ERROR", "PENDING", "CHECK_FAILED":
		return "badge badge--bad"
	default:
		return "badge"
	}
}

func sourceClass(value string) string {
	switch value {
	case "active":
		return "badge badge--good"
	case "expired":
		return "badge badge--bad"
	default:
		return "badge badge--neutral"
	}
}

func sourceLabel(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "active":
		return "上架中"
	case "expired":
		return "已过期"
	case "created":
		return "创建流水"
	default:
		return firstNonEmpty(value, "-")
	}
}

func statusLabel(value string) string {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "PUBLISHED":
		return "已上架"
	case "OPEN":
		return "开放"
	case "LOCKED":
		return "封盘"
	case "ONGOING":
		return "进行中"
	case "GRADING":
		return "待结算"
	case "SETTLED":
		return "已结算"
	case "CANCELED":
		return "已取消"
	case "DRAFT":
		return "草稿"
	case "PENDING":
		return "脏数据"
	default:
		return firstNonEmpty(value, "-")
	}
}

func eventTypeLabel(value string) string {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "SPORT":
		return "体育赛事"
	case "SPORTS":
		return "体育赛事"
	case "ESPORTS":
		return "电竞"
	case "CRYPTO":
		return "加密"
	default:
		return firstNonEmpty(value, "-")
	}
}

func playTypeLabel(value string) string {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "WIN_LOSE":
		return "胜负盘"
	case "WIN_DRAW_LOSE":
		return "胜平负"
	case "HANDICAP":
		return "让球盘"
	case "OVER_UNDER":
		return "大小盘"
	case "MULTI":
		return "串关"
	default:
		return firstNonEmpty(value, "-")
	}
}

func categoryLabel(value string) string {
	switch strings.TrimSpace(value) {
	case "c0000002-0000-0000-0000-000000000001":
		return "足球"
	case "c0000002-0000-0000-0000-000000000002":
		return "篮球"
	case "c0000002-0000-0000-0000-000000000003":
		return "网球"
	case "c0000002-0000-0000-0000-000000000011":
		return "英雄联盟"
	case "c0000002-0000-0000-0000-000000000012":
		return "王者荣耀"
	case "c0000002-0000-0000-0000-000000000021":
		return "BTC"
	case "c0000002-0000-0000-0000-000000000031":
		return "A股"
	case "c0000002-0000-0000-0000-000000000041":
		return "电影票房"
	default:
		return firstNonEmpty(value, "-")
	}
}

func formatNumber(value int) string {
	raw := strconv.Itoa(value)
	if len(raw) <= 3 {
		return raw
	}
	var parts []string
	for len(raw) > 3 {
		parts = append([]string{raw[len(raw)-3:]}, parts...)
		raw = raw[:len(raw)-3]
	}
	parts = append([]string{raw}, parts...)
	return strings.Join(parts, ",")
}

func formatAmount(value float64) string {
	if value == 0 {
		return "0.00"
	}
	return fmt.Sprintf("%.2f", value)
}

func moneyValue(raw string) string {
	value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return "-"
		}
		return raw
	}
	return fmt.Sprintf("%.2f", value)
}

func tradeStatusLabel(row record) string {
	if strings.TrimSpace(row["error"]) != "" {
		return "交易失败"
	}
	if strings.TrimSpace(row["status"]) == "" {
		return "等待中"
	}
	return "交易成功"
}

func tradeStatusClass(row record) string {
	if strings.TrimSpace(row["error"]) != "" {
		return "badge badge--bad"
	}
	if strings.TrimSpace(row["status"]) == "" {
		return "badge badge--warn"
	}
	return "badge badge--good"
}

func envOrDefault(defaultValue string, keys ...string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			return value
		}
	}
	return defaultValue
}

func envIntOrDefault(defaultValue int, keys ...string) int {
	for _, key := range keys {
		raw := strings.TrimSpace(os.Getenv(key))
		if raw == "" {
			continue
		}
		value, err := strconv.Atoi(raw)
		if err == nil {
			return value
		}
	}
	return defaultValue
}

func displayPath(path string) string {
	if path == "" {
		return "-"
	}
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

const dashboardHTML = `<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <meta http-equiv="refresh" content="60" />
  <title>walletone 运营视图</title>
  <style>
    :root {
      --ink: #17201b;
      --muted: #607067;
      --card: rgba(255,255,248,.84);
      --line: rgba(23,32,27,.13);
      --good: #0f8a5f;
      --good-bg: #dff8eb;
      --warn: #a86b00;
      --warn-bg: #fff0c2;
      --bad: #b53d26;
      --bad-bg: #ffe1d9;
      --neutral-bg: #e7edf1;
      --shadow: 0 24px 80px rgba(35, 46, 38, .18);
    }
    * { box-sizing: border-box; }
    body {
      margin: 0;
      color: var(--ink);
      font-family: "Avenir Next", "Gill Sans", "Trebuchet MS", sans-serif;
      background:
        radial-gradient(circle at 12% 10%, rgba(255, 192, 87, .45), transparent 28rem),
        radial-gradient(circle at 88% 0%, rgba(59, 142, 112, .32), transparent 26rem),
        linear-gradient(135deg, #f8efe0 0%, #eef7eb 52%, #eef4f8 100%);
      min-height: 100vh;
    }
    body::before {
      content: "";
      position: fixed;
      inset: 0;
      pointer-events: none;
      background-image:
        linear-gradient(rgba(23,32,27,.045) 1px, transparent 1px),
        linear-gradient(90deg, rgba(23,32,27,.045) 1px, transparent 1px);
      background-size: 42px 42px;
      mask-image: linear-gradient(to bottom, rgba(0,0,0,.7), transparent);
    }
    .page {
      width: min(1480px, calc(100vw - 32px));
      margin: 0 auto;
      padding: 32px 0 48px;
      position: relative;
    }
    .hero {
      display: grid;
      grid-template-columns: 1.2fr .8fr;
      gap: 18px;
      align-items: stretch;
      margin-bottom: 18px;
      animation: rise .55s ease-out both;
    }
    .hero-card {
      border: 1px solid var(--line);
      border-radius: 30px;
      background: rgba(255,255,247,.7);
      box-shadow: var(--shadow);
      padding: 28px;
      backdrop-filter: blur(18px);
    }
    .eyebrow {
      margin: 0 0 10px;
      color: var(--muted);
      letter-spacing: .18em;
      text-transform: uppercase;
      font-size: 12px;
      font-weight: 800;
    }
    h1 {
      margin: 0;
      font-size: clamp(34px, 5vw, 72px);
      line-height: .92;
      letter-spacing: -0.055em;
    }
    .hero p {
      margin: 18px 0 0;
      max-width: 760px;
      color: var(--muted);
      font-size: 16px;
      line-height: 1.7;
    }
    .meta-list {
      display: grid;
      gap: 12px;
      height: 100%;
    }
    .meta-item {
      display: flex;
      justify-content: space-between;
      gap: 14px;
      padding: 14px 16px;
      border-radius: 18px;
      background: rgba(255,255,255,.45);
      border: 1px solid var(--line);
      color: var(--muted);
      font-size: 13px;
    }
    .meta-item strong { color: var(--ink); font-weight: 800; text-align: right; }
    .meta-item strong small {
      display: block;
      margin-top: 4px;
      color: var(--muted);
      font-size: 11px;
      font-weight: 700;
      letter-spacing: .06em;
      text-transform: uppercase;
    }
    .grid {
      display: grid;
      grid-template-columns: repeat(auto-fit, minmax(220px, 1fr));
      gap: 14px;
      margin-bottom: 18px;
    }
    .stat {
      min-height: 138px;
      padding: 20px;
      border-radius: 26px;
      background: var(--card);
      border: 1px solid var(--line);
      box-shadow: 0 16px 48px rgba(35, 46, 38, .12);
      animation: rise .55s ease-out both;
    }
    .stat:nth-child(2) { animation-delay: .04s; }
    .stat:nth-child(3) { animation-delay: .08s; }
    .stat:nth-child(4) { animation-delay: .12s; }
    .stat:nth-child(5) { animation-delay: .16s; }
    .stat:nth-child(6) { animation-delay: .20s; }
    .stat__label {
      color: var(--muted);
      font-size: 13px;
      font-weight: 800;
    }
    .stat__value {
      margin-top: 14px;
      font-size: clamp(30px, 4vw, 54px);
      line-height: 1;
      font-weight: 900;
      letter-spacing: -0.06em;
    }
    .stat__note {
      margin-top: 12px;
      color: var(--muted);
      font-size: 12px;
      white-space: nowrap;
      overflow: hidden;
      text-overflow: ellipsis;
    }
    .section {
      margin-top: 18px;
      border: 1px solid var(--line);
      border-radius: 28px;
      background: rgba(255,255,248,.82);
      box-shadow: 0 18px 60px rgba(35, 46, 38, .12);
      overflow: hidden;
      animation: rise .55s ease-out both;
    }
    .section__head {
      display: flex;
      justify-content: space-between;
      gap: 16px;
      align-items: center;
      padding: 20px 22px;
      border-bottom: 1px solid var(--line);
    }
    .section__head h2 {
      margin: 0;
      font-size: 20px;
      letter-spacing: -0.03em;
    }
    .section__head span {
      color: var(--muted);
      font-size: 13px;
    }
    .table-wrap { overflow: auto; }
    table {
      width: 100%;
      border-collapse: collapse;
      min-width: 980px;
    }
    th, td {
      padding: 14px 16px;
      border-bottom: 1px solid rgba(23,32,27,.09);
      text-align: left;
      vertical-align: top;
      font-size: 13px;
    }
    th {
      color: var(--muted);
      font-size: 11px;
      letter-spacing: .08em;
      text-transform: uppercase;
      background: rgba(247, 244, 231, .68);
      position: sticky;
      top: 0;
    }
    tr:last-child td { border-bottom: 0; }
    .mono {
      font-family: "SFMono-Regular", "Menlo", "Consolas", monospace;
      letter-spacing: -0.02em;
    }
    .badge {
      display: inline-flex;
      align-items: center;
      min-height: 26px;
      padding: 4px 10px;
      border-radius: 999px;
      background: var(--neutral-bg);
      color: #40504a;
      font-size: 12px;
      font-weight: 800;
      white-space: nowrap;
    }
    .badge--good { color: var(--good); background: var(--good-bg); }
    .badge--warn { color: var(--warn); background: var(--warn-bg); }
    .badge--bad { color: var(--bad); background: var(--bad-bg); }
    .badge--neutral { color: #48606a; background: var(--neutral-bg); }
    .empty-state {
      padding: 34px 22px;
      color: var(--muted);
      text-align: center;
      line-height: 1.7;
    }
    .file-grid {
      display: grid;
      grid-template-columns: repeat(4, 1fr);
      gap: 12px;
      padding: 18px;
    }
    .file-card {
      border: 1px solid var(--line);
      border-radius: 20px;
      padding: 14px;
      background: rgba(255,255,255,.45);
    }
    .file-card strong { display: block; margin-bottom: 8px; }
    .file-card p {
      margin: 4px 0;
      color: var(--muted);
      font-size: 12px;
      word-break: break-all;
    }
    .status-cloud {
      display: flex;
      flex-wrap: wrap;
      gap: 8px;
      padding: 0 22px 20px;
    }
    @keyframes rise {
      from { transform: translateY(14px); opacity: 0; }
      to { transform: translateY(0); opacity: 1; }
    }
    @media (max-width: 1040px) {
      .hero { grid-template-columns: 1fr; }
      .grid { grid-template-columns: repeat(2, 1fr); }
      .file-grid { grid-template-columns: repeat(2, 1fr); }
    }
    @media (max-width: 620px) {
      .page { width: min(100vw - 20px, 1480px); padding-top: 16px; }
      .hero-card { border-radius: 24px; padding: 22px; }
      .grid { grid-template-columns: 1fr; }
      .file-grid { grid-template-columns: 1fr; }
      .section__head { align-items: flex-start; flex-direction: column; }
    }
  </style>
</head>
<body>
  <main class="page">
    <section class="hero">
      <div class="hero-card">
        <p class="eyebrow">walletone ops view</p>
        <h1>用户、事件和交易情况</h1>
        <p>这个看板只读取本项目里的记录文件，不混写数据。用户、事件和交易分别写入独立 CSV 文档，页面每 60 秒静态刷新一次，不会一直跳动。</p>
      </div>
      <div class="hero-card">
        <div class="meta-list">
          <div class="meta-item"><span>生成时间</span><strong>{{ .GeneratedAt }}<small>北京时间</small></strong></div>
          <div class="meta-item"><span>用户文件</span><strong>{{ .UsersFile.Path }}</strong></div>
          <div class="meta-item"><span>事件文档</span><strong>{{ len .EventFiles }} 个</strong></div>
          <div class="meta-item"><span>交易文件</span><strong>{{ .TradeFile.Path }}</strong></div>
          <div class="meta-item"><span>最新展示</span><strong>{{ len .LatestUsers }} 用户 / {{ len .LatestEvents }} 事件 / {{ len .LatestTrades }} 交易</strong></div>
        </div>
      </div>
    </section>

    <section class="grid">
      <article class="stat"><div class="stat__label">用户记录总数</div><div class="stat__value">{{ formatNumber .Users.Total }}</div><div class="stat__note">今日 {{ formatNumber .Users.TodayTotal }} / 往期 {{ formatNumber .Users.HistoricalTotal }}</div></article>
      <article class="stat"><div class="stat__label">注册成功</div><div class="stat__value">{{ formatNumber .Users.Registered }}</div><div class="stat__note">今日 {{ formatNumber .Users.TodayRegistered }} / 往期 {{ formatNumber .Users.HistoricalRegistered }}</div></article>
      <article class="stat"><div class="stat__label">成功主事件</div><div class="stat__value">{{ formatNumber .Events.MainEvents }}</div><div class="stat__note">按 event_id 去重，今日 {{ formatNumber .Events.TodayMainEvents }} / 往期 {{ formatNumber .Events.HistoricalMainEvents }}</div></article>
      <article class="stat"><div class="stat__label">成功子事件</div><div class="stat__value">{{ formatNumber .Events.SubEvents }}</div><div class="stat__note">按 sub_id 去重，今日 {{ formatNumber .Events.TodaySubEvents }} / 往期 {{ formatNumber .Events.HistoricalSubEvents }}</div></article>
      <article class="stat"><div class="stat__label">正在上架事件</div><div class="stat__value">{{ formatNumber .Events.Active }}</div><div class="stat__note">今日新增 {{ formatNumber .Events.TodayActive }} / 往期延续 {{ formatNumber .Events.HistoricalActive }}</div></article>
      <article class="stat"><div class="stat__label">已过期事件</div><div class="stat__value">{{ formatNumber .Events.Expired }}</div><div class="stat__note">今日过期 {{ formatNumber .Events.TodayExpired }} / 往期累计 {{ formatNumber .Events.HistoricalExpired }}</div></article>
      <article class="stat"><div class="stat__label">已下单数</div><div class="stat__value">{{ formatNumber .Trades.Placed }}</div><div class="stat__note">订单已写库，今日 {{ formatNumber .Trades.TodayPlaced }} / 往期 {{ formatNumber .Trades.HistoricalPlaced }}</div></article>
      <article class="stat"><div class="stat__label">待结算单</div><div class="stat__value">{{ formatNumber .Trades.Pending }}</div><div class="stat__note">状态 PENDING，今日 {{ formatNumber .Trades.TodayPending }} / 往期 {{ formatNumber .Trades.HistoricalPending }}</div></article>
      <article class="stat"><div class="stat__label">已结算单</div><div class="stat__value">{{ formatNumber .Trades.Settled }}</div><div class="stat__note">状态 SETTLED，今日 {{ formatNumber .Trades.TodaySettled }} / 往期 {{ formatNumber .Trades.HistoricalSettled }}</div></article>
      <article class="stat"><div class="stat__label">交易失败</div><div class="stat__value">{{ formatNumber .Trades.Failed }}</div><div class="stat__note">今日 {{ formatNumber .Trades.TodayFailed }} / 往期 {{ formatNumber .Trades.HistoricalFailed }}</div></article>
      <article class="stat"><div class="stat__label">已下单总额</div><div class="stat__value">{{ .Trades.TotalAmount }}</div><div class="stat__note">仅统计已写库订单，今日 {{ .Trades.TodayAmount }} / 往期 {{ .Trades.HistoricalAmount }} U</div></article>
    </section>

    <section class="section">
      <div class="section__head">
        <h2>记录文件</h2>
        <span>缺失文件会显示为未生成，不影响看板启动。</span>
      </div>
      <div class="file-grid">
        <div class="file-card">
          <strong>{{ .UsersFile.Label }}</strong>
          <p>{{ .UsersFile.Path }}</p>
          <p>状态：{{ if .UsersFile.Exists }}已读取 {{ len .UsersFile.Rows }} 行{{ else }}未生成{{ end }}</p>
          {{ if .UsersFile.Error }}<p>错误：{{ .UsersFile.Error }}</p>{{ end }}
        </div>
        {{ range .EventFiles }}
        <div class="file-card">
          <strong>{{ .Label }}</strong>
          <p>{{ .Path }}</p>
          <p>状态：{{ if .Exists }}已读取 {{ len .Rows }} 行{{ else }}未生成{{ end }}</p>
          {{ if .Error }}<p>错误：{{ .Error }}</p>{{ end }}
        </div>
        {{ end }}
        <div class="file-card">
          <strong>{{ .TradeFile.Label }}</strong>
          <p>{{ .TradeFile.Path }}</p>
          <p>状态：{{ if .TradeFile.Exists }}已读取 {{ len .TradeFile.Rows }} 行{{ else }}未生成{{ end }}</p>
          {{ if .TradeFile.Error }}<p>错误：{{ .TradeFile.Error }}</p>{{ end }}
        </div>
      </div>
      {{ if .Events.StatusCounts }}
      <div class="status-cloud">
        {{ range .Events.StatusCounts }}<span class="{{ statusClass .Name }}" title="{{ .Name }}">{{ statusLabel .Name }} · {{ .Count }}</span>{{ end }}
      </div>
      {{ end }}
      {{ if .Events.DirtyCounts }}
      <div class="status-cloud">
        {{ range .Events.DirtyCounts }}<span class="{{ statusClass .Name }}" title="{{ .Name }}">脏数据 {{ statusLabel .Name }} · {{ .Count }}</span>{{ end }}
      </div>
      {{ end }}
    </section>

    <section class="section">
      <div class="section__head">
        <h2>最新交易</h2>
        <span>已下单 {{ .Trades.Placed }}，待结算 {{ .Trades.Pending }}，已结算 {{ .Trades.Settled }}，失败 {{ .Trades.Failed }}，最后一条：{{ if .Trades.LastTradeTime }}{{ bjTime .Trades.LastTradeTime }} 北京时间{{ else }}暂无{{ end }}</span>
      </div>
      {{ if .LatestTrades }}
      <div class="table-wrap">
        <table>
          <thead><tr><th>时间</th><th>地址</th><th>用户</th><th>子事件</th><th>方向</th><th>订单</th><th>金额</th><th>状态</th><th>错误</th></tr></thead>
          <tbody>
          {{ range .LatestTrades }}
            <tr>
              <td class="mono">{{ bjTime (value . "time") }}</td>
              <td class="mono" title="{{ value . "address" }}">{{ short (value . "address") 18 }}</td>
              <td class="mono" title="{{ value . "user_guid" }}">{{ short (value . "user_guid") 18 }}</td>
              <td class="mono" title="{{ value . "sub_id" }}">{{ short (value . "sub_id") 18 }}</td>
              <td title="{{ value . "outcome" }}">{{ value . "outcome" }}</td>
              <td class="mono" title="{{ value . "order_guid" }}">{{ short (value . "order_guid") 18 }}</td>
              <td>{{ money (value . "amount") }}</td>
              <td><span class="{{ tradeClass . }}">{{ tradeStatus . }}</span></td>
              <td title="{{ rowErrors . }}">{{ short (rowErrors .) 42 }}</td>
            </tr>
          {{ end }}
          </tbody>
        </table>
      </div>
      {{ else }}
      <div class="empty-state">还没有交易记录。启动交易脚本后，这里会显示 <span class="mono">user_trades.csv</span> 的最新行。</div>
      {{ end }}
    </section>

    <section class="section">
      <div class="section__head">
        <h2>最新用户</h2>
        <span>最后一条记录：{{ if .Users.LastRecordTime }}{{ bjTime .Users.LastRecordTime }} 北京时间{{ else }}暂无{{ end }}</span>
      </div>
      {{ if .LatestUsers }}
      <div class="table-wrap">
        <table>
          <thead><tr><th>时间</th><th>序号</th><th>地址</th><th>上级</th><th>注册码</th><th>错误</th></tr></thead>
          <tbody>
          {{ range .LatestUsers }}
            <tr>
              <td class="mono">{{ bjTime (value . "time") }}</td>
              <td>{{ value . "index" }}</td>
              <td class="mono" title="{{ value . "address" }}">{{ short (value . "address") 18 }}</td>
              <td class="mono" title="{{ value . "parent_address" }}">{{ short (value . "parent_address") 18 }}</td>
              <td><span class="{{ statusClass (value . "register_code") }}">{{ value . "register_code" }}</span></td>
              <td title="{{ value . "error" }}">{{ short (value . "error") 42 }}</td>
            </tr>
          {{ end }}
          </tbody>
        </table>
      </div>
      {{ else }}
      <div class="empty-state">还没有用户记录。启动注册脚本后，这里会显示 <span class="mono">registered_c_users.csv</span> 的最新行。</div>
      {{ end }}
    </section>

    <section class="section">
      <div class="section__head">
        <h2>最新事件</h2>
        <span>创建展开行 {{ .Events.Created }}，成功主事件 {{ .Events.MainEvents }}，成功子事件 {{ .Events.SubEvents }}，已发布 {{ .Events.Published }}，开放 {{ .Events.Open }}，脏状态 {{ .Events.Dirty }}</span>
      </div>
      {{ if .LatestEvents }}
      <div class="table-wrap">
        <table>
          <thead><tr><th>文档</th><th>时间</th><th>主事件</th><th>子事件</th><th>类型</th><th>主状态</th><th>子状态</th><th>玩法</th><th>分类</th><th>错误</th></tr></thead>
          <tbody>
          {{ range .LatestEvents }}
            <tr>
              <td><span class="{{ sourceClass .Source }}" title="{{ .Source }}">{{ sourceLabel .Source }}</span></td>
              <td class="mono">{{ bjTime (value .Record "time" "archived_at" "created_at" "updated_at") }}</td>
              <td class="mono" title="{{ value .Record "event_id" }}">{{ short (value .Record "event_id") 18 }}</td>
              <td class="mono" title="{{ value .Record "sub_id" }}">{{ short (value .Record "sub_id") 18 }}</td>
              <td title="{{ value .Record "event_type" }}">{{ eventType (value .Record "event_type") }}</td>
              <td title="{{ value .Record "main_status" "event_status" "status" }}"><span class="{{ statusClass (value .Record "main_status" "event_status" "status") }}">{{ statusLabel (value .Record "main_status" "event_status" "status") }}</span></td>
              <td title="{{ value .Record "sub_status" "sub_event_status" }}"><span class="{{ statusClass (value .Record "sub_status" "sub_event_status") }}">{{ statusLabel (value .Record "sub_status" "sub_event_status") }}</span></td>
              <td title="{{ value .Record "play_type" }}">{{ playType (value .Record "play_type") }}</td>
              <td class="mono" title="{{ value .Record "category_id" }}">{{ category (value .Record "category_id") }}</td>
              <td title="{{ value .Record "error" }}">{{ short (value .Record "error") 42 }}</td>
            </tr>
          {{ end }}
          </tbody>
        </table>
      </div>
      {{ else }}
      <div class="empty-state">还没有事件记录。事件脚本生成 <span class="mono">active_sports_events.csv</span>、<span class="mono">expired_sports_events.csv</span> 汇总或 <span class="mono">created_sports_events.csv</span> 后会显示在这里。</div>
      {{ end }}
    </section>
  </main>
</body>
</html>`

var _ = displayPath
