package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSummarizeEventsSeparatesDirtyStatuses(t *testing.T) {
	now := time.Date(2026, 6, 1, 20, 0, 0, 0, beijingLocation)
	created := csvFile{
		Rows: []record{
			{
				"time":        "2026-06-01T10:00:00+08:00",
				"event_id":    "main-1",
				"sub_id":      "sub-1",
				"main_status": "PUBLISHED",
				"sub_status":  "OPEN",
			},
			{
				"time":        "2026-06-01T10:01:00+08:00",
				"event_id":    "main-1",
				"sub_id":      "sub-2",
				"main_status": "PUBLISHED",
				"sub_status":  "OPEN",
			},
		},
	}
	active := csvFile{
		Rows: []record{
			{
				"time":        "2026-06-01T11:00:00Z",
				"main_status": "PUBLISHED",
				"sub_status":  "PENDING",
			},
		},
	}
	expired := csvFile{
		Rows: []record{
			{
				"archived_at": "2026-06-01T12:00:00Z",
				"main_status": "CLOSED",
				"sub_status":  "SETTLED",
			},
		},
	}

	summary := summarizeEventsAt(created, active, expired, now)
	if summary.Created != 2 || summary.Active != 1 || summary.Expired != 1 {
		t.Fatalf("unexpected counts: %+v", summary)
	}
	if summary.TodayCreated != 2 || summary.HistoricalCreated != 0 {
		t.Fatalf("created daily counts = %+v", summary)
	}
	if summary.MainEvents != 1 || summary.TodayMainEvents != 1 || summary.SubEvents != 2 || summary.TodaySubEvents != 2 {
		t.Fatalf("unique event counts = %+v", summary)
	}
	if summary.TodayExpired != 1 || summary.HistoricalExpired != 0 {
		t.Fatalf("expired daily counts = %+v", summary)
	}
	if summary.Dirty != 1 {
		t.Fatalf("dirty count = %d, want 1", summary.Dirty)
	}
	if summary.Published != 3 {
		t.Fatalf("published count = %d, want 3", summary.Published)
	}
	if summary.Open != 2 {
		t.Fatalf("open count = %d, want 2", summary.Open)
	}
	if len(summary.DirtyCounts) != 1 || summary.DirtyCounts[0].Name != "PENDING" || summary.DirtyCounts[0].Count != 1 {
		t.Fatalf("dirty counts = %#v", summary.DirtyCounts)
	}
	for _, item := range summary.StatusCounts {
		if item.Name == "PENDING" {
			t.Fatalf("PENDING should not appear in normal status counts: %#v", summary.StatusCounts)
		}
	}
}

func TestSummarizeEventsSupportsExpiredSummaryRows(t *testing.T) {
	now := time.Date(2026, 6, 2, 12, 0, 0, 0, beijingLocation)
	expired := csvFile{
		Rows: []record{
			{
				"date":             "2026-06-02",
				"archive_reason":   "close_time reached",
				"archived_count":   "3",
				"last_archived_at": "2026-06-02T10:41:45+08:00",
			},
			{
				"date":             "2026-06-01",
				"archive_reason":   "close_time reached",
				"archived_count":   "7",
				"last_archived_at": "2026-06-01T18:44:19+08:00",
			},
		},
	}

	summary := summarizeEventsAt(csvFile{}, csvFile{}, expired, now)
	if summary.Expired != 10 || summary.TodayExpired != 3 || summary.HistoricalExpired != 7 {
		t.Fatalf("unexpected expired summary counts: %+v", summary)
	}
}

func TestIsDirtyEventStatus(t *testing.T) {
	if !isDirtyEventStatus("PENDING") {
		t.Fatal("PENDING should be treated as dirty")
	}
	if isDirtyEventStatus("OPEN") {
		t.Fatal("OPEN should not be treated as dirty")
	}
}

func TestFormatBeijingValue(t *testing.T) {
	got := formatBeijingValue("2026-06-01T10:28:38+08:00")
	want := "2026-06-01 10:28:38"
	if got != want {
		t.Fatalf("formatBeijingValue = %q, want %q", got, want)
	}
}

func TestFormatPrettyBeijingTime(t *testing.T) {
	got := formatPrettyBeijingTime(time.Date(2026, 6, 1, 14, 36, 9, 0, beijingLocation))
	want := "2026年06月01日 14:36:09 星期一"
	if got != want {
		t.Fatalf("formatPrettyBeijingTime = %q, want %q", got, want)
	}
}

func TestSummarizeTradesAccumulatesAmount(t *testing.T) {
	now := time.Date(2026, 6, 1, 23, 0, 0, 0, beijingLocation)
	file := csvFile{
		Rows: []record{
			{
				"time":       "2026-06-01T10:00:00+08:00",
				"amount":     "5",
				"order_guid": "order-1",
				"status":     "PENDING",
				"error":      "",
			},
			{
				"time":       "2026-06-01T10:01:00+08:00",
				"amount":     "12.50",
				"order_guid": "order-2",
				"status":     "SETTLED",
				"error":      "",
			},
			{
				"time":   "2026-06-01T10:02:00+08:00",
				"amount": "bad",
				"error":  "failed",
			},
			{
				"time":   "2026-06-01T10:03:00+08:00",
				"amount": "1",
				"error":  "failed",
			},
		},
	}

	summary := summarizeTradesAt(file, now)
	if summary.Total != 4 || summary.Success != 2 || summary.Failed != 2 {
		t.Fatalf("unexpected trade counts: %+v", summary)
	}
	if summary.TodaySuccess != 2 || summary.HistoricalSuccess != 0 {
		t.Fatalf("today/historical success = %+v", summary)
	}
	if summary.Placed != 2 || summary.Pending != 1 || summary.Settled != 1 {
		t.Fatalf("placed/pending/settled = %+v", summary)
	}
	if summary.TotalAmount != "17.50" {
		t.Fatalf("TotalAmount = %q, want 17.50", summary.TotalAmount)
	}
	if summary.TodayAmount != "17.50" || summary.HistoricalAmount != "0.00" {
		t.Fatalf("amount split = %+v", summary)
	}
	if summary.LastTradeTime != "2026-06-01T10:03:00+08:00" {
		t.Fatalf("LastTradeTime = %q", summary.LastTradeTime)
	}
}

func TestSummarizeTradesIgnoresNonOrdersInPlacedMetrics(t *testing.T) {
	now := time.Date(2026, 6, 1, 23, 0, 0, 0, beijingLocation)
	file := csvFile{
		Rows: []record{
			{
				"time":   "2026-06-01T10:00:00+08:00",
				"amount": "99",
				"error":  "",
			},
		},
	}

	summary := summarizeTradesAt(file, now)
	if summary.Success != 1 {
		t.Fatalf("success = %d, want 1", summary.Success)
	}
	if summary.Placed != 0 || summary.Pending != 0 || summary.Settled != 0 {
		t.Fatalf("placed metrics should ignore rows without order_guid: %+v", summary)
	}
	if summary.TotalAmount != "0.00" {
		t.Fatalf("TotalAmount = %q, want 0.00", summary.TotalAmount)
	}
}

func TestSummarizeUsersTracksTodayAndHistorical(t *testing.T) {
	now := time.Date(2026, 6, 2, 10, 0, 0, 0, beijingLocation)
	file := csvFile{
		Rows: []record{
			{
				"time":          "2026-06-02T09:00:00+08:00",
				"register_code": "2000",
			},
			{
				"time":          "2026-06-01T09:00:00+08:00",
				"register_code": "2000",
			},
			{
				"time":          "2026-06-01T10:00:00+08:00",
				"register_code": "4002",
				"error":         "duplicate",
			},
		},
	}

	summary := summarizeUsersAt(file, now)
	if summary.Total != 3 || summary.TodayTotal != 1 || summary.HistoricalTotal != 2 {
		t.Fatalf("total split = %+v", summary)
	}
	if summary.Registered != 2 || summary.TodayRegistered != 1 || summary.HistoricalRegistered != 1 {
		t.Fatalf("registered split = %+v", summary)
	}
}

func TestLoadCSVFileSkipsHeaderEchoRows(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "users.csv")
	content := strings.Join([]string{
		"time,index,address,register_code,error",
		"time,index,address,register_code,error",
		"2026-06-02T09:00:00+08:00,1,0x123,2000,",
		"",
	}, "\n")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write csv: %v", err)
	}

	file := loadCSVFile("用户记录", path)
	if file.Error != "" {
		t.Fatalf("loadCSVFile error = %q", file.Error)
	}
	if len(file.Rows) != 1 {
		t.Fatalf("rows len = %d, want 1", len(file.Rows))
	}
	if got := file.Rows[0]["address"]; got != "0x123" {
		t.Fatalf("address = %q, want 0x123", got)
	}
}

func TestRowErrorsUsesPrimaryErrorOnly(t *testing.T) {
	if got := rowErrors(record{"error": "boom", "topup_error": "old"}); got != "boom" {
		t.Fatalf("rowErrors = %q, want boom", got)
	}
	if got := rowErrors(record{"topup_error": "legacy"}); got != "" {
		t.Fatalf("rowErrors = %q, want empty", got)
	}
}

func TestMoneyValue(t *testing.T) {
	if moneyValue("10000") != "10000.00" {
		t.Fatal("moneyValue should keep two decimals")
	}
	if moneyValue("12.345") != "12.35" {
		t.Fatal("moneyValue should round to two decimals")
	}
	if moneyValue("") != "-" {
		t.Fatal("moneyValue(empty) mismatch")
	}
}

func TestTradeStatusLabelAndClass(t *testing.T) {
	success := record{"status": "PENDING"}
	if tradeStatusLabel(success) != "交易成功" {
		t.Fatal("tradeStatusLabel(success) mismatch")
	}
	if tradeStatusClass(success) != "badge badge--good" {
		t.Fatal("tradeStatusClass(success) mismatch")
	}

	failed := record{"error": "boom"}
	if tradeStatusLabel(failed) != "交易失败" {
		t.Fatal("tradeStatusLabel(failed) mismatch")
	}
	if tradeStatusClass(failed) != "badge badge--bad" {
		t.Fatal("tradeStatusClass(failed) mismatch")
	}

	waiting := record{}
	if tradeStatusLabel(waiting) != "等待中" {
		t.Fatal("tradeStatusLabel(waiting) mismatch")
	}
	if tradeStatusClass(waiting) != "badge badge--warn" {
		t.Fatal("tradeStatusClass(waiting) mismatch")
	}
}

func TestChineseLabels(t *testing.T) {
	if sourceLabel("created") != "创建流水" {
		t.Fatal("sourceLabel(created) mismatch")
	}
	if statusLabel("PUBLISHED") != "已上架" {
		t.Fatal("statusLabel(PUBLISHED) mismatch")
	}
	if eventTypeLabel("SPORT") != "体育赛事" {
		t.Fatal("eventTypeLabel(SPORT) mismatch")
	}
	if playTypeLabel("WIN_LOSE") != "胜负盘" {
		t.Fatal("playTypeLabel(WIN_LOSE) mismatch")
	}
	if categoryLabel("c0000002-0000-0000-0000-000000000001") != "足球" {
		t.Fatal("categoryLabel(football) mismatch")
	}
}

func TestDashboardUsesStaticSixtySecondRefresh(t *testing.T) {
	if !strings.Contains(dashboardHTML, `<meta http-equiv="refresh" content="60" />`) {
		t.Fatal("dashboard should use a 60 second static refresh")
	}
	if !strings.Contains(dashboardHTML, "页面每 60 秒静态刷新一次") {
		t.Fatal("dashboard copy should explain the 60 second static refresh")
	}
}

func TestLatestEventRowsSkipsExpiredRows(t *testing.T) {
	rows := latestEventRows([]eventRow{
		{Source: "active"},
		{Source: "expired"},
		{Source: "created"},
	}, []record{{"time": "2026-06-02T10:00:00+08:00", "event_id": "active-1"}}, []record{{"archived_at": "2026-06-02T11:00:00+08:00", "event_id": "expired-1"}}, []record{{"time": "2026-06-02T12:00:00+08:00", "event_id": "created-1"}}, 10)
	if len(rows) != 2 {
		t.Fatalf("rows len = %d, want 2", len(rows))
	}
	for _, row := range rows {
		if row.Source == "expired" {
			t.Fatalf("expired rows should be skipped: %#v", rows)
		}
	}
}
