package main

import (
	"bufio"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSubFlowToSettled(t *testing.T) {
	tests := map[string][]string{
		"DRAFT":   {"OPEN", "LOCKED", "ONGOING", "GRADING", "SETTLED"},
		"OPEN":    {"LOCKED", "ONGOING", "GRADING", "SETTLED"},
		"LOCKED":  {"ONGOING", "GRADING", "SETTLED"},
		"ONGOING": {"GRADING", "SETTLED"},
		"GRADING": {"SETTLED"},
		"SETTLED": nil,
		"PENDING": nil,
	}
	for input, want := range tests {
		if got := subFlowToSettled(input); !reflect.DeepEqual(got, want) {
			t.Fatalf("subFlowToSettled(%q) = %#v, want %#v", input, got, want)
		}
	}
}

func TestIsDirtySubStatus(t *testing.T) {
	if !isDirtySubStatus("PENDING") {
		t.Fatal("PENDING should be treated as dirty data")
	}
	if isDirtySubStatus("OPEN") {
		t.Fatal("OPEN should be treated as a normal sub status")
	}
}

func TestShouldRecoverPendingSub(t *testing.T) {
	err := errors.New("PUT /api/events/subs/sub-1 returned code 3000: 子事件状态不允许从 PENDING 变更为 OPEN")
	if !shouldRecoverPendingSub(err, "OPEN") {
		t.Fatal("pending -> open error should trigger recovery")
	}
	if shouldRecoverPendingSub(err, "LOCKED") {
		t.Fatal("recovery should only run for OPEN target status")
	}
	if shouldRecoverPendingSub(errors.New("other error"), "OPEN") {
		t.Fatal("unrelated errors should not trigger recovery")
	}
}

func TestBuildMainEventTitleUsesTeamNames(t *testing.T) {
	now := time.Date(2026, 6, 1, 10, 0, 0, 0, beijingLocation)
	got := buildMainEventTitle(teamPair{
		HomeName:        " 曼城 ",
		HomeDescription: "英超豪门，外号天蓝军团",
		AwayName:        "阿森纳",
		AwayDescription: "英超老牌劲旅，外号枪手",
		MatchKind:       matchKindFootballClub,
	}, 1, now)
	if got != "英超焦点战：曼城 vs 阿森纳" {
		t.Fatalf("title = %q", got)
	}
}

func TestBuildMainEventTitleFallsBackWhenMissingTeam(t *testing.T) {
	now := time.Date(2026, 6, 1, 10, 0, 0, 0, beijingLocation)
	got := buildMainEventTitle(teamPair{
		HomeName:  "",
		AwayName:  "阿森纳",
		MatchKind: matchKindFootballClub,
	}, 1, now)
	if strings.Contains(got, "自动") || !strings.HasPrefix(got, defaultMainTitlePrefix) {
		t.Fatalf("fallback title = %q", got)
	}
}

func TestNormalizeEventType(t *testing.T) {
	if got := normalizeEventType("sport"); got != defaultEventType {
		t.Fatalf("normalizeEventType(sport) = %q, want %q", got, defaultEventType)
	}
	if got := normalizeEventType("SPORT"); got != defaultEventType {
		t.Fatalf("normalizeEventType(SPORT) = %q, want %q", got, defaultEventType)
	}
	if got := normalizeEventType("SPORTS"); got != defaultEventType {
		t.Fatalf("normalizeEventType(SPORTS) = %q, want %q", got, defaultEventType)
	}
}

func TestLockFilePath(t *testing.T) {
	if got := lockFilePath(""); got != lockFileName {
		t.Fatalf("lockFilePath(\"\") = %q, want %q", got, lockFileName)
	}
	path := filepath.Join("logs", "created_sports_events.csv")
	want := filepath.Join("logs", lockFileName)
	if got := lockFilePath(path); got != want {
		t.Fatalf("lockFilePath(%q) = %q, want %q", path, got, want)
	}
}

func TestAcquireProcessLockPreventsSecondInstance(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, lockFileName)

	first, err := acquireProcessLock(path)
	if err != nil {
		t.Fatalf("first acquireProcessLock: %v", err)
	}
	defer first.Close()

	second, err := acquireProcessLock(path)
	if err == nil {
		second.Close()
		t.Fatal("second acquireProcessLock should fail while first lock is held")
	}
	if !strings.Contains(err.Error(), "already running") {
		t.Fatalf("unexpected second lock error: %v", err)
	}
}

func TestBuildMainEventTitleForNationalTeams(t *testing.T) {
	now := time.Date(2026, 6, 1, 10, 0, 0, 0, beijingLocation)
	got := buildMainEventTitle(teamPair{
		HomeName:        "法国",
		HomeDescription: "2026年世界杯参赛队（欧洲区）",
		AwayName:        "德国",
		AwayDescription: "2026年世界杯参赛队（欧洲区）",
		MatchKind:       matchKindFootballNation,
	}, 0, now)
	if got != "世界杯小组赛A组：法国 vs 德国" {
		t.Fatalf("national title = %q", got)
	}
}

func TestDisplayTeamName(t *testing.T) {
	if got := displayTeamName("曼彻斯特城"); got != "曼城" {
		t.Fatalf("displayTeamName = %q", got)
	}
	if got := displayTeamName("阿森纳"); got != "阿森纳" {
		t.Fatalf("displayTeamName should keep normal name, got %q", got)
	}
}

func TestClassifyTeamKind(t *testing.T) {
	tests := []struct {
		name string
		team teamItem
		want string
	}{
		{
			name: "football club",
			team: teamItem{TeamName: "曼彻斯特城", Description: "英超豪门，外号天蓝军团"},
			want: matchKindFootballClub,
		},
		{
			name: "football nation",
			team: teamItem{TeamName: "法国", Description: "2026年世界杯参赛队（欧洲区）"},
			want: matchKindFootballNation,
		},
		{
			name: "unsupported basketball",
			team: teamItem{TeamName: "洛杉矶湖人", Description: "NBA 西部豪强，詹姆斯所在球队"},
			want: "",
		},
	}
	for _, tt := range tests {
		if got := classifyTeamKind(tt.team); got != tt.want {
			t.Fatalf("%s: classifyTeamKind() = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestRecordFromResult(t *testing.T) {
	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	result := attemptResult{
		when:             now,
		index:            7,
		eventID:          "ev1",
		subID:            "sub1",
		homeOptionID:     "op-home",
		awayOptionID:     "op-away",
		oracleID:         "oracle1",
		categoryID:       "cat1",
		eventType:        "SPORTS",
		mainStatus:       "PUBLISHED",
		subStatus:        "OPEN",
		playType:         "WIN_LOSE",
		title:            "主事件",
		subTitle:         "胜负盘",
		startTime:        now.Add(time.Hour),
		bettingCloseTime: now.Add(55 * time.Minute),
		closeTime:        now.Add(2 * time.Hour),
		homeTeamID:       "home",
		awayTeamID:       "away",
	}
	record := recordFromResult(result)
	if record.EventID != result.eventID || record.SubID != result.subID {
		t.Fatalf("record ids = %s/%s", record.EventID, record.SubID)
	}
	if record.MainStatus != "PUBLISHED" || record.SubStatus != "OPEN" {
		t.Fatalf("record statuses = %s/%s", record.MainStatus, record.SubStatus)
	}
	if record.CloseTime != "2026-06-01T20:00:00+08:00" {
		t.Fatalf("close time = %q", record.CloseTime)
	}
}

func TestAppendAndLoadActiveRecords(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "active_sports_events.csv")
	record := activeRecord{
		Time:             "2026-06-01T10:00:00Z",
		Index:            "1",
		EventID:          "ev1",
		SubID:            "sub1",
		HomeOptionID:     "op-home",
		AwayOptionID:     "op-away",
		OracleID:         "oracle1",
		CategoryID:       "cat1",
		EventType:        "SPORTS",
		MainStatus:       "PUBLISHED",
		SubStatus:        "OPEN",
		PlayType:         "WIN_LOSE",
		Title:            "自动体育赛事",
		SubTitle:         "胜负盘",
		StartTime:        "2026-06-01T11:00:00Z",
		BettingCloseTime: "2026-06-01T10:55:00Z",
		CloseTime:        "2026-06-01T12:00:00Z",
		HomeTeamID:       "home",
		AwayTeamID:       "away",
	}
	if err := appendActiveRecord(path, record); err != nil {
		t.Fatalf("appendActiveRecord: %v", err)
	}
	records, err := loadActiveRecords(path)
	if err != nil {
		t.Fatalf("loadActiveRecords: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("records len = %d", len(records))
	}
	if records[0].EventID != record.EventID || records[0].CloseTime != record.CloseTime {
		t.Fatalf("loaded record = %#v", records[0])
	}
}

func TestRewriteActiveRecordsKeepsHeader(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "active_sports_events.csv")
	if err := rewriteActiveRecords(path, nil); err != nil {
		t.Fatalf("rewriteActiveRecords: %v", err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open rewritten file: %v", err)
	}
	defer file.Close()
	reader := bufio.NewReader(file)
	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read header line: %v", err)
	}
	header := strings.Split(strings.TrimSpace(line), ",")
	if !reflect.DeepEqual(header, activeHeader) {
		t.Fatalf("header = %#v", header)
	}
}

func TestAppendExpiredRecordStoresDailySummary(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "expired_sports_events.csv")
	record := activeRecord{
		EventID: "ev1",
		SubID:   "sub1",
	}
	when := time.Date(2026, 6, 2, 10, 41, 45, 0, beijingLocation)
	if err := appendExpiredRecord(path, record, when, "close_time reached"); err != nil {
		t.Fatalf("appendExpiredRecord first: %v", err)
	}
	if err := appendExpiredRecord(path, record, when.Add(2*time.Minute), "close_time reached"); err != nil {
		t.Fatalf("appendExpiredRecord second: %v", err)
	}

	summaries, err := loadExpiredArchiveSummaries(path)
	if err != nil {
		t.Fatalf("loadExpiredArchiveSummaries: %v", err)
	}
	if len(summaries) != 1 {
		t.Fatalf("summaries len = %d", len(summaries))
	}
	if summaries[0].Date != "2026-06-02" || summaries[0].ArchivedCount != 2 {
		t.Fatalf("unexpected summary: %#v", summaries[0])
	}
	if summaries[0].LastArchivedAt != "2026-06-02T10:43:45+08:00" {
		t.Fatalf("last archived at = %q", summaries[0].LastArchivedAt)
	}
}

func TestLoadExpiredArchiveSummariesMigratesLegacyDetailRows(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "expired_sports_events.csv")
	content := strings.Join([]string{
		"archived_at,archive_reason,time,index,event_id,sub_id,home_option_id,away_option_id,oracle_id,category_id,event_type,main_status,sub_status,play_type,title,sub_title,start_time,betting_close_time,close_time,home_team_id,away_team_id,option_ids,option_names,settle_value,winner_option_id,winner_settle_condition,handicap_line,error",
		"2026-06-01T18:42:30+08:00,close_time reached,2026-06-01T14:39:38+08:00,1,ev1,sub1,,,,,SPORTS,CLOSED,SETTLED,WIN_LOSE,title,sub,2026-06-01T12:39:38+08:00,2026-06-01T14:44:38+08:00,2026-06-01T18:39:38+08:00,,,,,,,,,",
		"2026-06-01T18:44:19+08:00,close_time reached,2026-06-01T14:44:18+08:00,7,ev2,sub2,,,,,SPORTS,CLOSED,SETTLED,WIN_LOSE,title,sub,2026-06-01T16:44:18+08:00,2026-06-01T16:39:18+08:00,2026-06-01T18:44:18+08:00,,,,,,,,,",
	}, "\n")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write legacy expired file: %v", err)
	}

	summaries, err := loadExpiredArchiveSummaries(path)
	if err != nil {
		t.Fatalf("loadExpiredArchiveSummaries: %v", err)
	}
	if len(summaries) != 1 {
		t.Fatalf("summaries len = %d", len(summaries))
	}
	if summaries[0].ArchivedCount != 2 || summaries[0].Date != "2026-06-01" {
		t.Fatalf("unexpected migrated summary: %#v", summaries[0])
	}
}

func TestJoinURLWithQuery(t *testing.T) {
	got, err := joinURL("http://127.0.0.1:8081/base", "/api/teams/groups/translated?page=1&page_size=500")
	if err != nil {
		t.Fatalf("joinURL: %v", err)
	}
	if got != "http://127.0.0.1:8081/base/api/teams/groups/translated?page=1&page_size=500" {
		t.Fatalf("got %q", got)
	}
}

func TestBuildPsqlEnvKeepsExplicitLocalhost(t *testing.T) {
	cfg := config{
		dbHost:    "127.0.0.1",
		dbPort:    5432,
		dbName:    "sportdb",
		dbUser:    "mac",
		dbSSLMode: "disable",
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
		case item == "PGDATABASE=sportdb":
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
