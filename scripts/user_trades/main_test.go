package main

import (
	"encoding/csv"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadRegisteredUsersFiltersSuccessfulRows(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "registered_c_users.csv")
	content := strings.Join([]string{
		"time,index,address,parent_address,http_status,register_code,register_message,guid,error",
		"2026-06-01T10:00:00+08:00,1,0xok,0xp,200,2000,Success,user-ok,",
		"2026-06-01T10:01:00+08:00,2,0xfail,0xp,200,2000,Success,user-fail,recharge failed",
		"2026-06-01T10:02:00+08:00,3,0xdup,0xp,200,4002,Duplicate,user-dup,",
	}, "\n")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write users csv: %v", err)
	}

	users, err := loadRegisteredUsers(path)
	if err != nil {
		t.Fatalf("loadRegisteredUsers: %v", err)
	}
	if len(users) != 1 {
		t.Fatalf("users len = %d, want 1", len(users))
	}
	if users[0].Address != "0xok" || users[0].GUID != "user-ok" {
		t.Fatalf("unexpected user: %#v", users[0])
	}
}

func TestLoadTradableEventsFiltersWindowAndStatuses(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "active_sports_events.csv")
	now := time.Date(2026, 6, 1, 10, 0, 0, 0, beijingLocation)
	content := strings.Join([]string{
		"time,index,event_id,sub_id,home_option_id,away_option_id,oracle_id,category_id,event_type,main_status,sub_status,play_type,title,sub_title,start_time,betting_close_time,close_time,home_team_id,away_team_id,error",
		"2026-06-01T10:00:00+08:00,1,ev-ok,sub-ok,opt-home,opt-away,oracle,cat,SPORT,PUBLISHED,OPEN,WIN_LOSE,赛事,胜负盘,2026-06-01T09:00:00+08:00,2026-06-01T10:30:00+08:00,2026-06-01T12:00:00+08:00,h,a,",
		"2026-06-01T10:00:00+08:00,2,ev-draft,sub-draft,opt-home,opt-away,oracle,cat,SPORT,DRAFT,OPEN,WIN_LOSE,赛事,胜负盘,2026-06-01T09:00:00+08:00,2026-06-01T10:30:00+08:00,2026-06-01T12:00:00+08:00,h,a,",
		"2026-06-01T10:00:00+08:00,3,ev-closed,sub-closed,opt-home,opt-away,oracle,cat,SPORT,PUBLISHED,OPEN,WIN_LOSE,赛事,胜负盘,2026-06-01T09:00:00+08:00,2026-06-01T09:30:00+08:00,2026-06-01T12:00:00+08:00,h,a,",
	}, "\n")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write events csv: %v", err)
	}

	events, err := loadTradableEvents(path, now)
	if err != nil {
		t.Fatalf("loadTradableEvents: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("events len = %d, want 1", len(events))
	}
	if events[0].EventID != "ev-ok" || events[0].SubID != "sub-ok" {
		t.Fatalf("unexpected event: %#v", events[0])
	}
}

func TestBuildPlaceOrderSQLContainsCoreGuards(t *testing.T) {
	now := time.Date(2026, 6, 1, 10, 0, 0, 0, beijingLocation)
	sql := buildPlaceOrderSQL(now, placeOrderInput{
		Address:             "0xabc",
		EventID:             "ev1",
		SubID:               "sub1",
		OptionID:            "opt1",
		Amount:              "100",
		FeeRate:             defaultFeeRate,
		MaxOrdersPerUserSub: 5,
		TradeAt:             now.In(beijingLocation).Format(time.RFC3339),
		OrderGUID:           "order-1",
		TxHash:              "0xtx",
		VolumeRowGUIDs:      []string{"v0", "v1"},
	})
	for _, want := range []string{
		`eo.count < i.max_orders`,
		`''::text AS credit_before`,
		`''::text AS credit_after`,
		`INSERT INTO "order"`,
		`INSERT INTO user_daily_volume`,
		`20260601::int AS day_index`,
		`::timestamptz AS trade_at`,
		`s.start_time <= i.trade_at`,
		`s.betting_close_time >= i.trade_at`,
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("sql missing %q: %s", want, sql)
		}
	}
}

func TestBuildPlaceOrderSQLOmitsExplicitTransactionWrapper(t *testing.T) {
	now := time.Date(2026, 6, 1, 10, 0, 0, 0, beijingLocation)
	sql := buildPlaceOrderSQL(now, placeOrderInput{
		Address:             "0xabc",
		EventID:             "ev1",
		SubID:               "sub1",
		OptionID:            "opt1",
		Amount:              "100",
		FeeRate:             defaultFeeRate,
		MaxOrdersPerUserSub: 5,
		TradeAt:             now.In(beijingLocation).Format(time.RFC3339),
		OrderGUID:           "order-1",
		TxHash:              "0xtx",
		VolumeRowGUIDs:      []string{"v0", "v1"},
	})
	if strings.Contains(sql, "BEGIN;") || strings.Contains(sql, "COMMIT;") {
		t.Fatalf("sql should not contain explicit transaction wrapper: %s", sql)
	}
}

func TestBuildPlaceOrderSQLLegacySchemaOmitsOptionalColumns(t *testing.T) {
	now := time.Date(2026, 6, 1, 10, 0, 0, 0, beijingLocation)
	sql := buildPlaceOrderSQL(now, placeOrderInput{
		Address:             "0xabc",
		EventID:             "ev1",
		SubID:               "sub1",
		OptionID:            "opt1",
		Amount:              "100",
		FeeRate:             defaultFeeRate,
		MaxOrdersPerUserSub: 5,
		DBCaps:              dbCapabilities{},
		TradeAt:             now.In(beijingLocation).Format(time.RFC3339),
		OrderGUID:           "order-1",
		TxHash:              "0xtx",
		VolumeRowGUIDs:      []string{"v0", "v1"},
	})
	insertPos := strings.Index(sql, `INSERT INTO "order" (`)
	if insertPos < 0 {
		t.Fatalf("sql missing insert clause: %s", sql)
	}
	insertEnd := strings.Index(sql[insertPos:], "FROM computed c")
	if insertEnd < 0 {
		t.Fatalf("sql missing insert FROM computed clause: %s", sql)
	}
	insertSQL := sql[insertPos : insertPos+insertEnd]
	for _, want := range []string{
		`asset_guid`,
		`status`,
		`tx_hash`,
	} {
		if !strings.Contains(insertSQL, want) {
			t.Fatalf("insert sql missing %q: %s", want, insertSQL)
		}
	}
	for _, want := range []string{
		`direction_guid`,
		`order_type`,
		`steady_ratio`,
		`effective_size`,
	} {
		if strings.Contains(insertSQL, want) {
			t.Fatalf("legacy insert sql should not contain %q: %s", want, insertSQL)
		}
	}
}

func TestEnsureCSVHeaderUpgradesOldTradeFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "user_trades.csv")
	oldHeader := []string{"time", "index", "address", "amount", "error"}
	oldRow := []string{"2026-06-01T10:00:00+08:00", "1", "0xabc", "100", ""}
	file, err := os.Create(path)
	if err != nil {
		t.Fatalf("create csv: %v", err)
	}
	writer := csv.NewWriter(file)
	if err := writer.Write(oldHeader); err != nil {
		t.Fatalf("write old header: %v", err)
	}
	if err := writer.Write(oldRow); err != nil {
		t.Fatalf("write old row: %v", err)
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		t.Fatalf("flush old csv: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close old csv: %v", err)
	}

	desiredHeader := []string{"time", "index", "address", "amount", "error"}
	if err := ensureCSVHeader(path, desiredHeader); err != nil {
		t.Fatalf("ensureCSVHeader: %v", err)
	}

	upgraded, err := os.Open(path)
	if err != nil {
		t.Fatalf("open upgraded csv: %v", err)
	}
	defer upgraded.Close()
	reader := csv.NewReader(upgraded)
	reader.FieldsPerRecord = -1
	header, err := reader.Read()
	if err != nil {
		t.Fatalf("read header: %v", err)
	}
	row, err := reader.Read()
	if err != nil {
		t.Fatalf("read row: %v", err)
	}
	if strings.Join(header, ",") != strings.Join(desiredHeader, ",") {
		t.Fatalf("header = %v, want %v", header, desiredHeader)
	}
	if row[0] != oldRow[0] || row[2] != oldRow[2] || row[3] != oldRow[3] || row[4] != oldRow[4] {
		t.Fatalf("unexpected upgraded row: %v", row)
	}
}

func TestHeaderMatchesDesiredRequiresSameOrder(t *testing.T) {
	desired := []string{"time", "index", "address", "amount", "error"}
	if !headerMatchesDesired(desired, desired) {
		t.Fatal("identical header should match")
	}
	if headerMatchesDesired([]string{"time", "address", "index", "amount", "error"}, desired) {
		t.Fatal("same columns in different order should not match")
	}
	if headerMatchesDesired([]string{"time", "index", "address", "error"}, desired) {
		t.Fatal("identical header should match")
	}
}

func TestParseConfigDryRunFlag(t *testing.T) {
	oldArgs := os.Args
	oldEnviron := os.Environ()
	defer func() {
		os.Args = oldArgs
		os.Clearenv()
		for _, kv := range oldEnviron {
			key, value, ok := strings.Cut(kv, "=")
			if ok {
				_ = os.Setenv(key, value)
			}
		}
	}()

	os.Args = []string{"user_trades", "-users", "u.csv", "-events", "e.csv", "-dry-run"}
	cfg, err := parseConfig()
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	if !cfg.dryRun {
		t.Fatal("dry-run flag should be enabled")
	}
}

func TestBuildPsqlEnvKeepsExplicitLocalhost(t *testing.T) {
	cfg := config{
		dbHost:     "127.0.0.1",
		dbPort:     5432,
		dbName:     "walletone",
		dbUser:     "mac",
		dbSSLMode:  "disable",
		dbPassword: "",
	}
	env, err := buildPsqlEnv(cfg)
	if err != nil {
		t.Fatalf("buildPsqlEnv: %v", err)
	}
	var hasHost, hasPort, hasDB, hasUser, hasSSL bool
	for _, item := range env {
		switch {
		case item == "PGHOST=127.0.0.1":
			hasHost = true
		case item == "PGPORT=5432":
			hasPort = true
		case item == "PGDATABASE=walletone":
			hasDB = true
		case item == "PGUSER=mac":
			hasUser = true
		case item == "PGSSLMODE=disable":
			hasSSL = true
		}
	}
	if !hasHost || !hasPort || !hasDB || !hasUser || !hasSSL {
		t.Fatalf("buildPsqlEnv missing values: host=%t port=%t db=%t user=%t ssl=%t env=%v", hasHost, hasPort, hasDB, hasUser, hasSSL, env)
	}
}

func TestTradeTargetForEventIsStable(t *testing.T) {
	cache := map[string]int{}
	got1 := tradeTargetForEvent("sub-a", 10, 50, cache)
	got2 := tradeTargetForEvent("sub-a", 10, 50, cache)
	if got1 != got2 {
		t.Fatalf("tradeTargetForEvent should be stable for same sub_id in cache: %d vs %d", got1, got2)
	}
	if got1 < 10 || got1 > 50 {
		t.Fatalf("tradeTargetForEvent out of range: %d", got1)
	}
}
