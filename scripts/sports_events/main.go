package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	defaultAdminBaseURL       = "http://127.0.0.1:8081"
	defaultAdminUser          = "admin"
	defaultAdminPassword      = "admin123"
	defaultInterval           = 30 * time.Minute
	defaultRequestTimeout     = 15 * time.Second
	defaultOutputPath         = "created_sports_events.csv"
	defaultActiveOutputPath   = "active_sports_events.csv"
	defaultExpiredOutputPath  = "expired_sports_events.csv"
	defaultCreator            = "walletone_auto"
	defaultEventType          = "SPORTS"
	defaultMainStatus         = "PUBLISHED"
	defaultSubStatus          = "OPEN"
	defaultSettledSubStatus   = "SETTLED"
	defaultClosedMainStatus   = "CLOSED"
	defaultPlayType           = "WIN_LOSE"
	playTypeWinLose           = "WIN_LOSE"
	playTypeWinDrawLose       = "WIN_DRAW_LOSE"
	playTypeHandicap          = "HANDICAP"
	defaultOracleType         = "SPORT"
	defaultOracleSource       = "official_epl_api"
	defaultMainTitlePrefix    = "体育赛事"
	defaultSubTitle           = "全场胜负"
	defaultHomeOptionName     = "主队胜"
	defaultAwayOptionName     = "客队胜"
	defaultHomeOptionType     = "win"
	defaultAwayOptionType     = "win"
	defaultHomeSettleCond     = "home_win"
	defaultAwaySettleCond     = "away_win"
	defaultHomeOdds           = 1.90
	defaultAwayOdds           = 1.90
	defaultStartOffset        = -2 * time.Hour
	defaultCloseOffset        = 4 * time.Hour
	defaultBettingCloseOffset = 5 * time.Minute
	defaultDBPort             = 0
	defaultDBSSLMode          = ""
	defaultAssetGUID          = "as000001-0000-0000-0000-000000000001"
	defaultSportsCategoryID   = "c0000002-0000-0000-0000-000000000001"
	defaultSportsCategoryCode = "sports"
	defaultFootballCategoryID = "c0000002-0000-0000-0000-000000000001"
	footballCategoryCode      = "football"
	matchKindFootballClub     = "football_club"
	matchKindFootballNation   = "football_national"
	matchKindFootballFallback = "football_fallback"
	lockFileName              = ".sports_events.lock"
	successCode               = 2000
)

var beijingLocation = time.FixedZone("CST", 8*60*60)

var teamDisplayAliases = map[string]string{
	"曼彻斯特城":  "曼城",
	"皇家马德里":  "皇马",
	"巴塞罗那":   "巴萨",
	"洛杉矶湖人":  "湖人",
	"金州勇士":   "勇士",
	"T1 战队":  "T1",
	"JDG 战队": "JDG",
}

var activeHeader = []string{
	"time",
	"index",
	"event_id",
	"sub_id",
	"home_option_id",
	"away_option_id",
	"oracle_id",
	"category_id",
	"event_type",
	"main_status",
	"sub_status",
	"play_type",
	"title",
	"sub_title",
	"start_time",
	"betting_close_time",
	"close_time",
	"home_team_id",
	"away_team_id",
	"option_ids",
	"option_names",
	"settle_value",
	"winner_option_id",
	"winner_settle_condition",
	"handicap_line",
	"error",
}

var expiredHeader = []string{
	"date",
	"archive_reason",
	"archived_count",
	"last_archived_at",
}

type config struct {
	adminBaseURL      string
	adminUser         string
	adminPassword     string
	interval          time.Duration
	count             int
	timeout           time.Duration
	output            string
	activeOutput      string
	expiredOutput     string
	creator           string
	eventType         string
	mainStatus        string
	subStatus         string
	playType          string
	oracleSource      string
	assetGUID         string
	homeOdds          float64
	awayOdds          float64
	startOffset       time.Duration
	closeOffset       time.Duration
	bettingCloseAhead time.Duration
	dbURL             string
	dbHost            string
	dbPort            int
	dbName            string
	dbUser            string
	dbPassword        string
	dbSSLMode         string
	dbConfigPath      string
}

type attemptResult struct {
	when             time.Time
	index            int
	eventID          string
	subID            string
	homeOptionID     string
	awayOptionID     string
	oracleID         string
	categoryID       string
	eventType        string
	mainStatus       string
	subStatus        string
	playType         string
	title            string
	subTitle         string
	startTime        time.Time
	bettingCloseTime time.Time
	closeTime        time.Time
	homeTeamID       string
	awayTeamID       string
	optionIDs        []string
	optionNames      []string
	settleValue      string
	winnerOptionID   string
	winnerCondition  string
	handicapLine     string
	err              error
}

type activeRecord struct {
	Time             string
	Index            string
	EventID          string
	SubID            string
	HomeOptionID     string
	AwayOptionID     string
	OracleID         string
	CategoryID       string
	EventType        string
	MainStatus       string
	SubStatus        string
	PlayType         string
	Title            string
	SubTitle         string
	StartTime        string
	BettingCloseTime string
	CloseTime        string
	HomeTeamID       string
	AwayTeamID       string
	OptionIDs        string
	OptionNames      string
	SettleValue      string
	WinnerOptionID   string
	WinnerCondition  string
	HandicapLine     string
	Error            string
}

type expiredArchiveSummary struct {
	Date           string
	ArchiveReason  string
	ArchivedCount  int
	LastArchivedAt string
}

type optionSpec struct {
	Name            string
	Type            string
	Odds            float64
	SettleCondition string
}

type subEventSpec struct {
	Title            string
	PlayType         string
	HandicapLine     *float64
	Options          []optionSpec
	SettleValue      string
	WinnerCondition  string
	WinnerOptionID   string
	StartTime        time.Time
	BettingCloseTime time.Time
	CloseTime        time.Time
}

type apiClient struct {
	baseURL string
	token   string
	client  *http.Client
}

type apiResponse[T any] struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    T      `json:"data"`
}

type loginResponse struct {
	Token string `json:"token"`
}

type createMainResponse struct {
	EventID string `json:"event_id"`
}

type createSubResponse struct {
	SubID string `json:"sub_id"`
}

type createOptionResponse struct {
	OptionID string `json:"option_id"`
}

type createOracleResponse struct {
	OracleID string `json:"oracle_id"`
}

type categoryItem struct {
	CategoryID   string         `json:"category_id"`
	ParentID     string         `json:"parent_id"`
	CategoryName string         `json:"category_name"`
	CategoryCode string         `json:"category_code"`
	Status       int            `json:"status"`
	Children     []categoryItem `json:"children"`
}

type pageResult[T any] struct {
	List     []T `json:"list"`
	Total    int `json:"total"`
	Page     int `json:"page"`
	PageSize int `json:"page_size"`
}

type teamItem struct {
	GUID        string `json:"guid"`
	TeamName    string `json:"team_name"`
	Description string `json:"description"`
	IsEnabled   bool   `json:"is_enabled"`
}

type teamPair struct {
	HomeID          string
	HomeName        string
	HomeDescription string
	AwayID          string
	AwayName        string
	AwayDescription string
	MatchKind       string
}

type subDetail struct {
	Status string `json:"status"`
}

type mainDetail struct {
	Status string `json:"status"`
}

func main() {
	cfg, err := parseConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "config error: %v\n", err)
		os.Exit(2)
	}

	lock, err := acquireProcessLock(lockFilePath(cfg.output))
	if err != nil {
		fmt.Fprintf(os.Stderr, "lock error: %v\n", err)
		os.Exit(1)
	}
	defer lock.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	client := newAPIClient(cfg)
	if err := client.login(ctx, cfg.adminUser, cfg.adminPassword); err != nil {
		fmt.Fprintf(os.Stderr, "admin login failed: %v\n", err)
		os.Exit(1)
	}

	fmt.Fprintf(os.Stderr, "admin endpoint: %s\n", cfg.adminBaseURL)
	fmt.Fprintf(os.Stderr, "interval: %s, count: %s\n", cfg.interval, formatCount(cfg.count))
	fmt.Fprintf(os.Stderr, "event_type: %s, main_status: %s, sub_status: %s\n", cfg.eventType, cfg.mainStatus, cfg.subStatus)
	fmt.Fprintf(os.Stderr, "active events: %s\n", cfg.activeOutput)
	fmt.Fprintf(os.Stderr, "expired events: %s\n", cfg.expiredOutput)
	fmt.Fprintf(os.Stderr, "event log: %s\n", cfg.output)
	if err := normalizeLegacyEventTypes(ctx, cfg); err != nil {
		fmt.Fprintf(os.Stderr, "normalize legacy event types failed: %v\n", err)
	}

	for i := 1; cfg.count == 0 || i <= cfg.count; i++ {
		if err := archiveExpiredEvents(ctx, cfg, client, time.Now()); err != nil {
			fmt.Fprintf(os.Stderr, "archive expired events failed: %v\n", err)
		}

		results := createOnce(ctx, cfg, client, i)
		for _, result := range results {
			if err := appendAttempt(cfg.output, result); err != nil {
				fmt.Fprintf(os.Stderr, "write event log failed: %v\n", err)
				os.Exit(1)
			}
			if result.err == nil {
				if err := appendActiveRecord(cfg.activeOutput, recordFromResult(result)); err != nil {
					fmt.Fprintf(os.Stderr, "write active event failed: %v\n", err)
					os.Exit(1)
				}
			}
			printResult(result)
		}

		if cfg.count > 0 && i >= cfg.count {
			return
		}
		if err := wait(ctx, cfg.interval); err != nil {
			return
		}
	}
}

func parseConfig() (config, error) {
	var cfg config

	flag.StringVar(&cfg.adminBaseURL, "admin-base-url", envOrDefault(defaultAdminBaseURL, "YOLOARC_ADMIN_BASE_URL"), "yoloarc-services Admin API base URL")
	flag.StringVar(&cfg.adminUser, "admin-user", envOrDefault(defaultAdminUser, "YOLOARC_ADMIN_USER"), "Admin 登录用户名")
	flag.StringVar(&cfg.adminPassword, "admin-password", envOrDefault(defaultAdminPassword, "YOLOARC_ADMIN_PASSWORD"), "Admin 登录密码")
	flag.DurationVar(&cfg.interval, "interval", envDurationOrDefault(defaultInterval, "YOLOARC_EVENT_INTERVAL"), "事件创建间隔，例如 30m")
	flag.IntVar(&cfg.count, "count", envIntOrDefault(0, "YOLOARC_EVENT_COUNT"), "创建数量；0 表示一直运行")
	flag.DurationVar(&cfg.timeout, "timeout", envDurationOrDefault(defaultRequestTimeout, "YOLOARC_EVENT_TIMEOUT"), "单次 HTTP 请求超时时间")
	flag.StringVar(&cfg.output, "output", envOrDefault(defaultOutputPath, "YOLOARC_EVENT_OUTPUT"), "事件创建流水 CSV")
	flag.StringVar(&cfg.activeOutput, "active-output", envOrDefault(defaultActiveOutputPath, "YOLOARC_EVENT_ACTIVE_OUTPUT"), "正在上架事件 CSV")
	flag.StringVar(&cfg.expiredOutput, "expired-output", envOrDefault(defaultExpiredOutputPath, "YOLOARC_EVENT_EXPIRED_OUTPUT"), "已过期事件 CSV")
	flag.StringVar(&cfg.creator, "creator", envOrDefault(defaultCreator, "YOLOARC_EVENT_CREATOR"), "创建人标识")
	flag.StringVar(&cfg.eventType, "event-type", envOrDefault(defaultEventType, "YOLOARC_EVENT_TYPE"), "主事件类型，默认 SPORTS")
	flag.StringVar(&cfg.mainStatus, "main-status", envOrDefault(defaultMainStatus, "YOLOARC_EVENT_MAIN_STATUS"), "主事件上架状态，默认 PUBLISHED")
	flag.StringVar(&cfg.subStatus, "sub-status", envOrDefault(defaultSubStatus, "YOLOARC_EVENT_SUB_STATUS"), "子事件开放状态，默认 OPEN")
	flag.StringVar(&cfg.playType, "play-type", envOrDefault(defaultPlayType, "YOLOARC_EVENT_PLAY_TYPE"), "子事件玩法，默认 WIN_LOSE")
	flag.StringVar(&cfg.oracleSource, "oracle-source", envOrDefault(defaultOracleSource, "YOLOARC_EVENT_ORACLE_SOURCE"), "体育 oracle source")
	flag.StringVar(&cfg.assetGUID, "asset-guid", envOrDefault(defaultAssetGUID, "YOLOARC_EVENT_ASSET_GUID"), "投注代币 asset_guid")
	flag.Float64Var(&cfg.homeOdds, "home-odds", envFloat64OrDefault(defaultHomeOdds, "YOLOARC_EVENT_HOME_ODDS"), "主队赔率")
	flag.Float64Var(&cfg.awayOdds, "away-odds", envFloat64OrDefault(defaultAwayOdds, "YOLOARC_EVENT_AWAY_ODDS"), "客队赔率")
	flag.DurationVar(&cfg.startOffset, "start-offset", envDurationOrDefault(defaultStartOffset, "YOLOARC_EVENT_START_OFFSET"), "新事件开始时间相对当前偏移")
	flag.DurationVar(&cfg.closeOffset, "close-offset", envDurationOrDefault(defaultCloseOffset, "YOLOARC_EVENT_CLOSE_OFFSET"), "新事件结束时间相对当前偏移")
	flag.DurationVar(&cfg.bettingCloseAhead, "betting-close-ahead", envDurationOrDefault(defaultBettingCloseOffset, "YOLOARC_EVENT_BETTING_CLOSE_AHEAD"), "封盘时间距离当前时间多久后")
	flag.StringVar(&cfg.dbURL, "db-url", envOrDefault("", "YOLOARC_DB_URL", "DATABASE_URL"), "PostgreSQL URI")
	flag.StringVar(&cfg.dbHost, "db-host", envOrDefault("", "YOLOARC_DB_HOST", "PGHOST"), "PostgreSQL host")
	flag.IntVar(&cfg.dbPort, "db-port", envIntOrDefault(defaultDBPort, "YOLOARC_DB_PORT", "PGPORT"), "PostgreSQL port")
	flag.StringVar(&cfg.dbName, "db-name", envOrDefault("", "YOLOARC_DB_NAME", "PGDATABASE"), "PostgreSQL database name")
	flag.StringVar(&cfg.dbUser, "db-user", envOrDefault("", "YOLOARC_DB_USER", "PGUSER"), "PostgreSQL user")
	flag.StringVar(&cfg.dbPassword, "db-password", envOrDefault("", "YOLOARC_DB_PASSWORD", "PGPASSWORD"), "PostgreSQL password")
	flag.StringVar(&cfg.dbSSLMode, "db-sslmode", envOrDefault(defaultDBSSLMode, "YOLOARC_DB_SSLMODE", "PGSSLMODE"), "PostgreSQL sslmode")
	flag.StringVar(&cfg.dbConfigPath, "db-config", envOrDefault("", "YOLOARC_DB_CONFIG"), "可选：自动读取 master_db 的 YAML 配置文件")
	flag.Parse()

	cfg.adminBaseURL = strings.TrimRight(strings.TrimSpace(cfg.adminBaseURL), "/")
	cfg.adminUser = strings.TrimSpace(cfg.adminUser)
	cfg.adminPassword = strings.TrimSpace(cfg.adminPassword)
	cfg.output = strings.TrimSpace(cfg.output)
	cfg.activeOutput = strings.TrimSpace(cfg.activeOutput)
	cfg.expiredOutput = strings.TrimSpace(cfg.expiredOutput)
	cfg.creator = strings.TrimSpace(cfg.creator)
	cfg.eventType = normalizeEventType(cfg.eventType)
	cfg.mainStatus = strings.TrimSpace(cfg.mainStatus)
	cfg.subStatus = strings.TrimSpace(cfg.subStatus)
	cfg.playType = strings.TrimSpace(cfg.playType)
	cfg.oracleSource = strings.TrimSpace(cfg.oracleSource)
	cfg.assetGUID = strings.TrimSpace(cfg.assetGUID)
	cfg.dbURL = strings.TrimSpace(cfg.dbURL)
	cfg.dbHost = strings.TrimSpace(cfg.dbHost)
	cfg.dbName = strings.TrimSpace(cfg.dbName)
	cfg.dbUser = strings.TrimSpace(cfg.dbUser)
	cfg.dbPassword = strings.TrimSpace(cfg.dbPassword)
	cfg.dbSSLMode = strings.TrimSpace(cfg.dbSSLMode)
	cfg.dbConfigPath = strings.TrimSpace(cfg.dbConfigPath)

	if cfg.adminBaseURL == "" {
		return cfg, errors.New("admin-base-url is required")
	}
	if cfg.adminUser == "" || cfg.adminPassword == "" {
		return cfg, errors.New("admin-user and admin-password are required")
	}
	if cfg.interval <= 0 {
		return cfg, errors.New("interval must be greater than 0")
	}
	if cfg.count < 0 {
		return cfg, errors.New("count cannot be negative")
	}
	if cfg.timeout <= 0 {
		return cfg, errors.New("timeout must be greater than 0")
	}
	if cfg.creator == "" {
		return cfg, errors.New("creator is required")
	}
	if cfg.eventType == "" {
		return cfg, errors.New("event-type is required")
	}
	if cfg.mainStatus == "" || cfg.subStatus == "" {
		return cfg, errors.New("main-status and sub-status are required")
	}
	if cfg.playType == "" {
		return cfg, errors.New("play-type is required")
	}
	if cfg.assetGUID == "" {
		return cfg, errors.New("asset-guid is required")
	}
	if cfg.homeOdds <= 0 || cfg.awayOdds <= 0 {
		return cfg, errors.New("odds must be greater than 0")
	}
	if cfg.closeOffset <= 0 || cfg.bettingCloseAhead <= 0 || cfg.bettingCloseAhead > cfg.closeOffset || cfg.startOffset >= cfg.bettingCloseAhead {
		return cfg, errors.New("event time offsets are invalid")
	}
	if err := cfg.applyLocalDBConfig(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func newAPIClient(cfg config) *apiClient {
	return &apiClient{
		baseURL: cfg.adminBaseURL,
		client:  &http.Client{Timeout: cfg.timeout},
	}
}

func (c *apiClient) login(ctx context.Context, username, password string) error {
	var out apiResponse[loginResponse]
	if err := c.doJSON(ctx, http.MethodPost, "/api/rbac/login", map[string]string{
		"username": username,
		"password": password,
	}, &out); err != nil {
		return err
	}
	if out.Data.Token == "" {
		return errors.New("login response did not include token")
	}
	c.token = out.Data.Token
	return nil
}

func (c *apiClient) doJSON(ctx context.Context, method, apiPath string, body any, out any) error {
	endpoint, err := joinURL(c.baseURL, apiPath)
	if err != nil {
		return err
	}
	var reader io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(buf)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s returned HTTP %d: %s", method, apiPath, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("decode %s %s: %w: %s", method, apiPath, err, strings.TrimSpace(string(raw)))
	}
	return checkAPIEnvelope(raw, method, apiPath)
}

func checkAPIEnvelope(raw []byte, method, apiPath string) error {
	var envelope struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil
	}
	if envelope.Code != 0 && envelope.Code != successCode {
		if envelope.Message == "" {
			envelope.Message = "request failed"
		}
		return fmt.Errorf("%s %s returned code %d: %s", method, apiPath, envelope.Code, envelope.Message)
	}
	return nil
}

func createOnce(ctx context.Context, cfg config, client *apiClient, index int) []attemptResult {
	now := time.Now()
	startTime := now.Add(cfg.startOffset)
	closeTime := now.Add(cfg.closeOffset)
	bettingCloseTime := now.Add(cfg.bettingCloseAhead)
	title := fmt.Sprintf("%s %s #%d", defaultMainTitlePrefix, now.In(beijingLocation).Format("200601021504"), index)
	base := attemptResult{
		when:             now,
		index:            index,
		eventType:        cfg.eventType,
		mainStatus:       cfg.mainStatus,
		subStatus:        cfg.subStatus,
		playType:         cfg.playType,
		title:            title,
		subTitle:         defaultSubTitle,
		startTime:        startTime,
		bettingCloseTime: bettingCloseTime,
		closeTime:        closeTime,
	}
	committed := false
	defer func() {
		if committed || base.eventID == "" || base.err == nil {
			return
		}
		if err := rollbackCreatedEvent(ctx, client, base.eventID); err != nil {
			fmt.Fprintf(os.Stderr, "rollback failed event_id=%s: %v\n", base.eventID, err)
		}
	}()

	categoryID, err := selectSportsCategoryID(ctx, client)
	if err != nil {
		base.err = err
		return []attemptResult{base}
	}
	base.categoryID = categoryID

	teamPair, err := selectTwoTeams(ctx, client)
	if err != nil {
		base.err = err
		return []attemptResult{base}
	}
	base.homeTeamID = teamPair.HomeID
	base.awayTeamID = teamPair.AwayID
	title = buildMainEventTitle(teamPair, index, now)
	base.title = title

	eventID, err := createMainEvent(ctx, cfg, client, title, teamPair.HomeName, teamPair.AwayName, categoryID, now)
	if err != nil {
		base.err = err
		return []attemptResult{base}
	}
	base.eventID = eventID

	if err := upsertMainToken(ctx, cfg, client, eventID); err != nil {
		base.err = err
		return []attemptResult{base}
	}
	if err := updateMainStatus(ctx, client, eventID, cfg.mainStatus); err != nil {
		base.err = err
		return []attemptResult{base}
	}

	speclist := buildSubEventSpecs(index, startTime, bettingCloseTime, closeTime)
	results := make([]attemptResult, 0, len(speclist))
	for _, spec := range speclist {
		subResult, err := createSubEventBundle(ctx, cfg, client, base, spec, teamPair.HomeID, teamPair.AwayID)
		if err != nil {
			base.err = err
			base.subTitle = spec.Title
			base.playType = spec.PlayType
			return []attemptResult{base}
		}
		results = append(results, subResult)
	}

	committed = true
	if len(results) == 0 {
		return []attemptResult{base}
	}
	return results
}

func buildSubEventSpecs(index int, startTime, bettingCloseTime, closeTime time.Time) []subEventSpec {
	mainOutcome := defaultHomeSettleCond
	handicapLine := -1.5
	handicapTitle := "全场让球胜负"
	handicapWinner := "handicap_home_win"
	handicapOptionA := optionSpec{Name: "主队让球胜", Type: "handicap_home", Odds: 2.02, SettleCondition: handicapWinner}
	handicapOptionB := optionSpec{Name: "客队受让胜", Type: "handicap_away", Odds: 1.82, SettleCondition: "handicap_away_win"}
	if index%2 == 0 {
		mainOutcome = defaultAwaySettleCond
		handicapLine = 1.5
		handicapTitle = "全场让球胜负"
		handicapWinner = "handicap_away_win"
		handicapOptionA = optionSpec{Name: "主队让球胜", Type: "handicap_home", Odds: 1.82, SettleCondition: "handicap_home_win"}
		handicapOptionB = optionSpec{Name: "客队受让胜", Type: "handicap_away", Odds: 2.02, SettleCondition: handicapWinner}
	}

	return []subEventSpec{
		{
			Title:    "全场胜负",
			PlayType: playTypeWinLose,
			Options: []optionSpec{
				{Name: defaultHomeOptionName, Type: defaultHomeOptionType, Odds: 1.90, SettleCondition: defaultHomeSettleCond},
				{Name: defaultAwayOptionName, Type: defaultAwayOptionType, Odds: 1.90, SettleCondition: defaultAwaySettleCond},
			},
			SettleValue:      mainOutcome,
			WinnerCondition:  mainOutcome,
			StartTime:        startTime,
			BettingCloseTime: bettingCloseTime,
			CloseTime:        closeTime,
		},
		{
			Title:    "全场胜负（第二盘）",
			PlayType: playTypeWinLose,
			Options: []optionSpec{
				{Name: "主队胜", Type: defaultHomeOptionType, Odds: 1.96, SettleCondition: defaultHomeSettleCond},
				{Name: "客队胜", Type: defaultAwayOptionType, Odds: 1.86, SettleCondition: defaultAwaySettleCond},
			},
			SettleValue:      mainOutcome,
			WinnerCondition:  mainOutcome,
			StartTime:        startTime,
			BettingCloseTime: bettingCloseTime,
			CloseTime:        closeTime,
		},
		{
			Title:    "全场胜负（补充盘）",
			PlayType: playTypeWinLose,
			Options: []optionSpec{
				{Name: "主队胜", Type: defaultHomeOptionType, Odds: 1.88, SettleCondition: defaultHomeSettleCond},
				{Name: "客队胜", Type: defaultAwayOptionType, Odds: 1.92, SettleCondition: defaultAwaySettleCond},
			},
			SettleValue:      mainOutcome,
			WinnerCondition:  mainOutcome,
			StartTime:        startTime,
			BettingCloseTime: bettingCloseTime,
			CloseTime:        closeTime,
		},
		{
			Title:    "全场胜平负",
			PlayType: playTypeWinDrawLose,
			Options: []optionSpec{
				{Name: "主队胜", Type: defaultHomeOptionType, Odds: 2.18, SettleCondition: defaultHomeSettleCond},
				{Name: "平局", Type: "draw", Odds: 3.30, SettleCondition: "draw"},
				{Name: "客队胜", Type: defaultAwayOptionType, Odds: 2.08, SettleCondition: defaultAwaySettleCond},
			},
			SettleValue:      mainOutcome,
			WinnerCondition:  mainOutcome,
			StartTime:        startTime,
			BettingCloseTime: bettingCloseTime,
			CloseTime:        closeTime,
		},
		{
			Title:            handicapTitle,
			PlayType:         playTypeHandicap,
			HandicapLine:     &handicapLine,
			Options:          []optionSpec{handicapOptionA, handicapOptionB},
			SettleValue:      handicapWinner,
			WinnerCondition:  handicapWinner,
			StartTime:        startTime,
			BettingCloseTime: bettingCloseTime,
			CloseTime:        closeTime,
		},
	}
}

func createSubEventBundle(ctx context.Context, cfg config, client *apiClient, base attemptResult, spec subEventSpec, homeTeamID, awayTeamID string) (attemptResult, error) {
	result := base
	result.subTitle = spec.Title
	result.playType = spec.PlayType
	result.settleValue = spec.SettleValue
	result.winnerCondition = spec.WinnerCondition
	if spec.HandicapLine != nil {
		result.handicapLine = formatHandicapLine(*spec.HandicapLine)
	}

	subID, err := createSubEvent(ctx, cfg, client, base.eventID, spec.Title, spec.PlayType, spec.HandicapLine, spec.StartTime, spec.BettingCloseTime, spec.CloseTime)
	if err != nil {
		return attemptResult{}, err
	}
	result.subID = subID

	oracleID, err := createSportOracle(ctx, cfg, client, subID, homeTeamID, awayTeamID, spec)
	if err != nil {
		return attemptResult{}, err
	}
	result.oracleID = oracleID

	optionIDs, optionNames, homeOptionID, awayOptionID, winnerOptionID, err := createSubOptions(ctx, cfg, client, subID, spec)
	if err != nil {
		return attemptResult{}, err
	}
	result.optionIDs = optionIDs
	result.optionNames = optionNames
	result.homeOptionID = homeOptionID
	result.awayOptionID = awayOptionID
	result.winnerOptionID = winnerOptionID

	if err := updateSubStatus(ctx, client, subID, cfg.subStatus); err != nil {
		if retryErr := recoverPendingSubAndOpen(ctx, cfg, client, subID, cfg.subStatus, err); retryErr != nil {
			return attemptResult{}, retryErr
		}
	}

	return result, nil
}

func recoverPendingSubAndOpen(ctx context.Context, cfg config, client *apiClient, subID, targetStatus string, statusErr error) error {
	if !shouldRecoverPendingSub(statusErr, targetStatus) {
		return statusErr
	}
	if err := forceSubStatusDraft(ctx, cfg, subID); err != nil {
		return fmt.Errorf("%w; repair sub status to DRAFT failed: %v", statusErr, err)
	}
	if err := updateSubStatus(ctx, client, subID, targetStatus); err != nil {
		return fmt.Errorf("%w; retry after repair failed: %v", statusErr, err)
	}
	fmt.Fprintf(os.Stderr, "recovered sub status via db patch: sub_id=%s DRAFT -> %s\n", subID, targetStatus)
	return nil
}

func shouldRecoverPendingSub(err error, targetStatus string) bool {
	if err == nil {
		return false
	}
	message := err.Error()
	return strings.EqualFold(strings.TrimSpace(targetStatus), defaultSubStatus) &&
		strings.Contains(message, "子事件状态不允许从 PENDING 变更为 OPEN")
}

func rollbackCreatedEvent(ctx context.Context, client *apiClient, eventID string) error {
	if eventID == "" {
		return nil
	}
	return client.doJSON(ctx, http.MethodDelete, "/api/events/mains/"+url.PathEscape(eventID), nil, &apiResponse[any]{})
}

func createMainEvent(ctx context.Context, cfg config, client *apiClient, title, homeTeamName, awayTeamName, categoryID string, now time.Time) (string, error) {
	var out apiResponse[createMainResponse]
	err := client.doJSON(ctx, http.MethodPost, "/api/events/mains", map[string]any{
		"title":       title,
		"content":     fmt.Sprintf("自动生成的体育赛事：%s vs %s，创建时间 %s。", normalizeTeamLabel(homeTeamName), normalizeTeamLabel(awayTeamName), now.In(beijingLocation).Format(time.RFC3339)),
		"event_type":  cfg.eventType,
		"category_id": categoryID,
		"creator":     cfg.creator,
	}, &out)
	if err != nil {
		return "", err
	}
	if out.Data.EventID == "" {
		return "", errors.New("create main event returned empty event_id")
	}
	return out.Data.EventID, nil
}

func upsertMainToken(ctx context.Context, cfg config, client *apiClient, eventID string) error {
	return client.doJSON(ctx, http.MethodPut, "/api/events/chain/mains/"+url.PathEscape(eventID)+"/token", map[string]string{
		"asset_guid": cfg.assetGUID,
	}, &apiResponse[any]{})
}

func updateMainStatus(ctx context.Context, client *apiClient, eventID, status string) error {
	return client.doJSON(ctx, http.MethodPut, "/api/events/mains/"+url.PathEscape(eventID), map[string]string{
		"status": status,
	}, &apiResponse[any]{})
}

func createSubEvent(ctx context.Context, cfg config, client *apiClient, eventID, title, playType string, handicapLine *float64, startTime, bettingCloseTime, closeTime time.Time) (string, error) {
	var out apiResponse[createSubResponse]
	body := map[string]any{
		"event_id":           eventID,
		"title":              title,
		"play_type":          playType,
		"start_time":         startTime.In(beijingLocation).Format(time.RFC3339),
		"betting_close_time": bettingCloseTime.In(beijingLocation).Format(time.RFC3339),
		"close_time":         closeTime.In(beijingLocation).Format(time.RFC3339),
		"creator":            cfg.creator,
	}
	if handicapLine != nil {
		body["handicap_line"] = *handicapLine
	}
	err := client.doJSON(ctx, http.MethodPost, "/api/events/subs", body, &out)
	if err != nil {
		return "", err
	}
	if out.Data.SubID == "" {
		return "", errors.New("create sub event returned empty sub_id")
	}
	return out.Data.SubID, nil
}

func createSportOracle(ctx context.Context, cfg config, client *apiClient, subID, homeTeamID, awayTeamID string, spec subEventSpec) (string, error) {
	var out apiResponse[createOracleResponse]
	err := client.doJSON(ctx, http.MethodPost, "/api/events/oracle", map[string]any{
		"sub_id":      subID,
		"oracle_type": defaultOracleType,
		"source":      cfg.oracleSource,
		"ref_time":    spec.StartTime.In(beijingLocation).Format(time.RFC3339),
		"extra": map[string]string{
			"home_team_id": homeTeamID,
			"away_team_id": awayTeamID,
		},
	}, &out)
	if err != nil {
		return "", err
	}
	if out.Data.OracleID == "" {
		return "", errors.New("create oracle returned empty oracle_id")
	}
	return out.Data.OracleID, nil
}

func createSubOption(ctx context.Context, cfg config, client *apiClient, subID, name, optionType string, odds float64, sortOrder int, settleCondition string) (string, error) {
	var out apiResponse[createOptionResponse]
	err := client.doJSON(ctx, http.MethodPost, "/api/events/options", map[string]any{
		"sub_id":           subID,
		"option_name":      name,
		"option_type":      optionType,
		"odds":             odds,
		"sort":             sortOrder,
		"settle_condition": settleCondition,
		"creator":          cfg.creator,
	}, &out)
	if err != nil {
		return "", err
	}
	if out.Data.OptionID == "" {
		return "", errors.New("create option returned empty option_id")
	}
	return out.Data.OptionID, nil
}

func createSubOptions(ctx context.Context, cfg config, client *apiClient, subID string, spec subEventSpec) ([]string, []string, string, string, string, error) {
	optionIDs := make([]string, 0, len(spec.Options))
	optionNames := make([]string, 0, len(spec.Options))
	var homeOptionID, awayOptionID, winnerOptionID string
	for i, option := range spec.Options {
		optionID, err := createSubOption(ctx, cfg, client, subID, option.Name, option.Type, option.Odds, i+1, option.SettleCondition)
		if err != nil {
			return nil, nil, "", "", "", err
		}
		optionIDs = append(optionIDs, optionID)
		optionNames = append(optionNames, option.Name)
		switch {
		case i == 0:
			homeOptionID = optionID
		case i == 1:
			awayOptionID = optionID
		}
		if option.SettleCondition == spec.WinnerCondition {
			winnerOptionID = optionID
		}
	}
	if winnerOptionID == "" && len(optionIDs) > 0 {
		winnerOptionID = optionIDs[0]
	}
	if homeOptionID == "" && len(optionIDs) > 0 {
		homeOptionID = optionIDs[0]
	}
	if awayOptionID == "" && len(optionIDs) > 1 {
		awayOptionID = optionIDs[1]
	}
	return optionIDs, optionNames, homeOptionID, awayOptionID, winnerOptionID, nil
}

func updateSubStatus(ctx context.Context, client *apiClient, subID, status string) error {
	return client.doJSON(ctx, http.MethodPut, "/api/events/subs/"+url.PathEscape(subID), map[string]string{
		"status": status,
	}, &apiResponse[any]{})
}

func forceSubStatusDraft(ctx context.Context, cfg config, subID string) error {
	sql := fmt.Sprintf(`
UPDATE event_sub
SET status = 'DRAFT',
    update_time = NOW()
WHERE sub_id = %s;
`, quoteSQLLiteral(subID))
	cmd, err := buildPsqlCommand(ctx, cfg, sql)
	if err != nil {
		return err
	}
	out, err := cmd.CombinedOutput()
	output := strings.TrimSpace(string(out))
	if err != nil {
		if output == "" {
			return fmt.Errorf("psql sub repair failed: %w", err)
		}
		return fmt.Errorf("psql sub repair failed: %w: %s", err, output)
	}
	return nil
}

func updateOracleResult(ctx context.Context, client *apiClient, oracleID, settleValue string, settleTime time.Time) error {
	if oracleID == "" {
		return nil
	}
	return client.doJSON(ctx, http.MethodPut, "/api/events/oracle/"+url.PathEscape(oracleID), map[string]string{
		"settle_value": settleValue,
		"settle_time":  settleTime.In(beijingLocation).Format(time.RFC3339),
	}, &apiResponse[any]{})
}

func updateOptionWinner(ctx context.Context, client *apiClient, optionID string, isWinner int) error {
	if optionID == "" {
		return nil
	}
	return client.doJSON(ctx, http.MethodPut, "/api/events/options/"+url.PathEscape(optionID), map[string]int{
		"is_winner": isWinner,
	}, &apiResponse[any]{})
}

func getSubStatus(ctx context.Context, client *apiClient, subID string) (string, error) {
	var out apiResponse[subDetail]
	if err := client.doJSON(ctx, http.MethodGet, "/api/events/subs/"+url.PathEscape(subID), nil, &out); err != nil {
		return "", err
	}
	return strings.TrimSpace(out.Data.Status), nil
}

func getMainStatus(ctx context.Context, client *apiClient, eventID string) (string, error) {
	var out apiResponse[mainDetail]
	if err := client.doJSON(ctx, http.MethodGet, "/api/events/mains/"+url.PathEscape(eventID), nil, &out); err != nil {
		return "", err
	}
	return strings.TrimSpace(out.Data.Status), nil
}

func selectSportsCategoryID(ctx context.Context, client *apiClient) (string, error) {
	var out apiResponse[[]categoryItem]
	if err := client.doJSON(ctx, http.MethodGet, "/api/system/categories", nil, &out); err != nil {
		return defaultFootballCategoryID, nil
	}
	var root *categoryItem
	for i := range out.Data {
		if strings.EqualFold(out.Data[i].CategoryCode, defaultSportsCategoryCode) {
			root = &out.Data[i]
			break
		}
	}
	if root == nil {
		return defaultFootballCategoryID, nil
	}
	footballID := findCategoryIDByCode(root.Children, footballCategoryCode)
	if footballID != "" {
		return footballID, nil
	}
	candidates := activeCategoryIDs(root.Children)
	if len(candidates) == 0 && root.Status == 0 {
		candidates = append(candidates, root.CategoryID)
	}
	if len(candidates) == 0 {
		return defaultFootballCategoryID, nil
	}
	return defaultFootballCategoryID, nil
}

func activeCategoryIDs(nodes []categoryItem) []string {
	var out []string
	for _, node := range nodes {
		if node.Status == 0 && node.CategoryID != "" {
			out = append(out, node.CategoryID)
		}
		out = append(out, activeCategoryIDs(node.Children)...)
	}
	return out
}

func findCategoryIDByCode(nodes []categoryItem, code string) string {
	for _, node := range nodes {
		if node.Status == 0 && strings.EqualFold(strings.TrimSpace(node.CategoryCode), code) && node.CategoryID != "" {
			return node.CategoryID
		}
		if childID := findCategoryIDByCode(node.Children, code); childID != "" {
			return childID
		}
	}
	return ""
}

func selectTwoTeams(ctx context.Context, client *apiClient) (teamPair, error) {
	var out apiResponse[pageResult[teamItem]]
	if err := client.doJSON(ctx, http.MethodGet, "/api/teams/groups/translated?lang_code=zh-CN&page=1&page_size=500", nil, &out); err != nil {
		return teamPair{}, err
	}
	var footballClubTeams []teamItem
	var footballNationalTeams []teamItem
	var fallbackFootballTeams []teamItem
	for _, team := range out.Data.List {
		if team.GUID == "" || !team.IsEnabled {
			continue
		}
		kind := classifyTeamKind(team)
		switch kind {
		case matchKindFootballClub:
			footballClubTeams = append(footballClubTeams, team)
			fallbackFootballTeams = append(fallbackFootballTeams, team)
		case matchKindFootballNation:
			footballNationalTeams = append(footballNationalTeams, team)
			fallbackFootballTeams = append(fallbackFootballTeams, team)
		}
	}
	switch {
	case len(footballClubTeams) >= 2:
		return chooseTeamPair(footballClubTeams, matchKindFootballClub)
	case len(footballNationalTeams) >= 2:
		return chooseTeamPair(footballNationalTeams, matchKindFootballNation)
	case len(fallbackFootballTeams) >= 2:
		return chooseTeamPair(fallbackFootballTeams, matchKindFootballFallback)
	default:
		return teamPair{}, fmt.Errorf("need at least 2 football-compatible teams, got clubs=%d national=%d fallback=%d", len(footballClubTeams), len(footballNationalTeams), len(fallbackFootballTeams))
	}
}

func chooseTeamPair(teams []teamItem, matchKind string) (teamPair, error) {
	homeIdx, err := randomInt(len(teams))
	if err != nil {
		return teamPair{}, err
	}
	awayIdx, err := randomInt(len(teams) - 1)
	if err != nil {
		return teamPair{}, err
	}
	if awayIdx >= homeIdx {
		awayIdx++
	}
	home := teams[homeIdx]
	away := teams[awayIdx]
	home.TeamName = displayTeamName(home.TeamName)
	away.TeamName = displayTeamName(away.TeamName)
	return teamPair{
		HomeID:          home.GUID,
		HomeName:        home.TeamName,
		HomeDescription: home.Description,
		AwayID:          away.GUID,
		AwayName:        away.TeamName,
		AwayDescription: away.Description,
		MatchKind:       matchKind,
	}, nil
}

func classifyTeamKind(team teamItem) string {
	text := strings.ToLower(strings.Join([]string{
		normalizeTeamLabel(team.TeamName),
		normalizeTeamLabel(team.Description),
	}, " "))
	switch {
	case strings.Contains(text, "nba"),
		strings.Contains(text, "lck"),
		strings.Contains(text, "lpl"),
		strings.Contains(text, "战队"),
		strings.Contains(text, "gaming"),
		strings.Contains(text, "esports"):
		return ""
	case strings.Contains(text, "世界杯参赛队"),
		strings.Contains(text, "国家队"),
		strings.Contains(text, "东道主"),
		strings.Contains(text, "亚洲区"),
		strings.Contains(text, "欧洲区"),
		strings.Contains(text, "非洲区"),
		strings.Contains(text, "南美区"),
		strings.Contains(text, "中北美及加勒比区"),
		strings.Contains(text, "大洋洲区"):
		return matchKindFootballNation
	case strings.Contains(text, "英超"),
		strings.Contains(text, "西甲"),
		strings.Contains(text, "欧冠"),
		strings.Contains(text, "足球"),
		strings.Contains(text, "枪手"),
		strings.Contains(text, "豪门"),
		strings.Contains(text, "俱乐部"),
		strings.Contains(text, "德比"):
		return matchKindFootballClub
	default:
		return ""
	}
}

func buildMainEventTitle(pair teamPair, index int, now time.Time) string {
	home := normalizeTeamLabel(pair.HomeName)
	away := normalizeTeamLabel(pair.AwayName)
	if home != "" && away != "" {
		return formatMatchTitle(pair, index, home, away)
	}
	return fmt.Sprintf("%s %s", defaultMainTitlePrefix, now.In(beijingLocation).Format("200601021504"))
}

func formatMatchTitle(pair teamPair, index int, homeTeamName, awayTeamName string) string {
	round := index%38 + 1
	group := string(rune('A' + index%8))
	switch pair.MatchKind {
	case matchKindFootballNation:
		templates := []string{
			fmt.Sprintf("世界杯小组赛%s组：%s vs %s", group, homeTeamName, awayTeamName),
			fmt.Sprintf("世界杯预选赛：%s vs %s", homeTeamName, awayTeamName),
			fmt.Sprintf("国家队热身赛：%s vs %s", homeTeamName, awayTeamName),
			fmt.Sprintf("国际友谊赛：%s vs %s", homeTeamName, awayTeamName),
		}
		return templates[index%len(templates)]
	default:
		if sameClubLeague(pair.HomeDescription, pair.AwayDescription, "英超") {
			templates := []string{
				fmt.Sprintf("英超第%d轮：%s vs %s", round, homeTeamName, awayTeamName),
				fmt.Sprintf("英超焦点战：%s vs %s", homeTeamName, awayTeamName),
			}
			return templates[index%len(templates)]
		}
		if sameClubLeague(pair.HomeDescription, pair.AwayDescription, "西甲") {
			templates := []string{
				fmt.Sprintf("西甲第%d轮：%s vs %s", round, homeTeamName, awayTeamName),
				fmt.Sprintf("西甲焦点战：%s vs %s", homeTeamName, awayTeamName),
			}
			return templates[index%len(templates)]
		}
		templates := []string{
			fmt.Sprintf("欧冠小组赛%s组：%s vs %s", group, homeTeamName, awayTeamName),
			fmt.Sprintf("欧冠1/8决赛：%s vs %s", homeTeamName, awayTeamName),
			fmt.Sprintf("欧联杯1/4决赛：%s vs %s", homeTeamName, awayTeamName),
			fmt.Sprintf("俱乐部友谊赛：%s vs %s", homeTeamName, awayTeamName),
			fmt.Sprintf("国际冠军杯：%s vs %s", homeTeamName, awayTeamName),
		}
		return templates[index%len(templates)]
	}
}

func displayTeamName(name string) string {
	label := normalizeTeamLabel(name)
	if alias, ok := teamDisplayAliases[label]; ok {
		return alias
	}
	return label
}

func normalizeTeamLabel(name string) string {
	label := strings.TrimSpace(name)
	if label == "" {
		return ""
	}
	label = strings.Join(strings.Fields(label), " ")
	return label
}

func normalizeEventType(value string) string {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "", "SPORT", "SPORTS":
		return defaultEventType
	default:
		return strings.ToUpper(strings.TrimSpace(value))
	}
}

func normalizeLegacyEventTypes(ctx context.Context, cfg config) error {
	if err := normalizeCSVEventTypes(cfg.output); err != nil {
		return err
	}
	if err := normalizeCSVEventTypes(cfg.activeOutput); err != nil {
		return err
	}
	if err := normalizeCSVEventTypes(cfg.expiredOutput); err != nil {
		return err
	}
	return normalizeDBEventTypes(ctx, cfg)
}

type processLock struct {
	file *os.File
	path string
}

func acquireProcessLock(path string) (*processLock, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("another sports_events instance is already running (lock: %s)", path)
		}
		return nil, err
	}
	if err := file.Truncate(0); err != nil {
		syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
		file.Close()
		return nil, err
	}
	if _, err := file.Seek(0, 0); err != nil {
		syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
		file.Close()
		return nil, err
	}
	if _, err := fmt.Fprintf(file, "%d\n", os.Getpid()); err != nil {
		syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
		file.Close()
		return nil, err
	}
	return &processLock{file: file, path: path}, nil
}

func (l *processLock) Close() error {
	if l == nil || l.file == nil {
		return nil
	}
	err := syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	closeErr := l.file.Close()
	if removeErr := os.Remove(l.path); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) && err == nil && closeErr == nil {
		return removeErr
	}
	if err != nil {
		return err
	}
	return closeErr
}

func lockFilePath(output string) string {
	base := strings.TrimSpace(output)
	if base == "" {
		return lockFileName
	}
	dir := filepath.Dir(base)
	if dir == "." || dir == "" {
		return lockFileName
	}
	return filepath.Join(dir, lockFileName)
}

func normalizeCSVEventTypes(path string) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.Size() == 0 {
		return nil
	}

	file, err := os.Open(path)
	if err != nil {
		return err
	}
	reader := csv.NewReader(file)
	reader.FieldsPerRecord = -1
	rows, err := reader.ReadAll()
	if closeErr := file.Close(); closeErr != nil && err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}

	columns := headerIndex(rows[0])
	eventTypeIdx, ok := columns["event_type"]
	if !ok {
		return nil
	}

	changed := false
	for i := 1; i < len(rows); i++ {
		if eventTypeIdx >= len(rows[i]) {
			continue
		}
		next := normalizeEventType(rows[i][eventTypeIdx])
		if strings.TrimSpace(rows[i][eventTypeIdx]) != next {
			rows[i][eventTypeIdx] = next
			changed = true
		}
	}
	if !changed {
		return nil
	}

	tmp := path + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	writer := csv.NewWriter(out)
	if err := writer.WriteAll(rows); err != nil {
		out.Close()
		return err
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func normalizeDBEventTypes(ctx context.Context, cfg config) error {
	sql := fmt.Sprintf(`
WITH updated AS (
    UPDATE event_main
    SET event_type = %s,
        update_time = NOW()
    WHERE upper(btrim(COALESCE(event_type, ''))) = 'SPORT'
      AND event_type IS DISTINCT FROM %s
    RETURNING 1
)
SELECT count(*) FROM updated;
`, quoteSQLLiteral(defaultEventType), quoteSQLLiteral(defaultEventType))
	cmd, err := buildPsqlCommand(ctx, cfg, sql)
	if err != nil {
		return err
	}
	out, err := cmd.CombinedOutput()
	output := strings.TrimSpace(string(out))
	if err != nil {
		if output == "" {
			return fmt.Errorf("psql event_type normalize failed: %w", err)
		}
		return fmt.Errorf("psql event_type normalize failed: %w: %s", err, output)
	}
	if output != "" && output != "0" {
		fmt.Fprintf(os.Stderr, "normalized legacy event_type rows: %s\n", output)
	}
	return nil
}

func sameClubLeague(homeDesc, awayDesc, keyword string) bool {
	home := normalizeTeamLabel(homeDesc)
	away := normalizeTeamLabel(awayDesc)
	return strings.Contains(home, keyword) && strings.Contains(away, keyword)
}

func archiveExpiredEvents(ctx context.Context, cfg config, client *apiClient, now time.Time) error {
	records, err := loadActiveRecords(cfg.activeOutput)
	if err != nil {
		return err
	}
	if len(records) == 0 {
		return nil
	}

	remaining := make([]activeRecord, 0, len(records))
	for _, record := range records {
		if isDirtySubStatus(record.SubStatus) {
			record.Error = "dirty sub status: PENDING"
			remaining = append(remaining, record)
			fmt.Fprintf(os.Stderr, "skip dirty event_id=%s sub_id=%s status=%s\n", record.EventID, record.SubID, record.SubStatus)
			continue
		}
		closeTime, err := time.Parse(time.RFC3339, record.CloseTime)
		if err != nil || now.Before(closeTime) {
			remaining = append(remaining, record)
			continue
		}
		if err := settleAndCloseEvent(ctx, client, record, now); err != nil {
			record.Error = err.Error()
			remaining = append(remaining, record)
			fmt.Fprintf(os.Stderr, "archive failed event_id=%s sub_id=%s: %v\n", record.EventID, record.SubID, err)
			continue
		}
		record.Error = ""
		record.MainStatus = defaultClosedMainStatus
		record.SubStatus = defaultSettledSubStatus
		if err := appendExpiredRecord(cfg.expiredOutput, record, now, "close_time reached"); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "archived expired event_id=%s sub_id=%s\n", record.EventID, record.SubID)
	}
	return rewriteActiveRecords(cfg.activeOutput, remaining)
}

func settleAndCloseEvent(ctx context.Context, client *apiClient, record activeRecord, now time.Time) error {
	settleValue := strings.TrimSpace(record.SettleValue)
	if settleValue == "" {
		settleValue = defaultHomeSettleCond
	}
	if err := updateOracleResult(ctx, client, record.OracleID, settleValue, now); err != nil {
		return fmt.Errorf("update oracle result: %w", err)
	}
	for _, optionID := range splitCSVList(record.OptionIDs) {
		if err := updateOptionWinner(ctx, client, optionID, boolToWinner(optionID == record.WinnerOptionID)); err != nil {
			return fmt.Errorf("set option winner %s: %w", optionID, err)
		}
	}

	subStatus, err := getSubStatus(ctx, client, record.SubID)
	if err != nil {
		return fmt.Errorf("get sub status: %w", err)
	}
	for _, next := range subFlowToSettled(subStatus) {
		if err := updateSubStatus(ctx, client, record.SubID, next); err != nil {
			return fmt.Errorf("sub status to %s: %w", next, err)
		}
	}

	mainStatus, err := getMainStatus(ctx, client, record.EventID)
	if err != nil {
		return fmt.Errorf("get main status: %w", err)
	}
	if mainStatus == defaultMainStatus {
		if err := updateMainStatus(ctx, client, record.EventID, defaultClosedMainStatus); err != nil {
			return fmt.Errorf("main status to %s: %w", defaultClosedMainStatus, err)
		}
	}
	return nil
}

func subFlowToSettled(current string) []string {
	switch strings.ToUpper(strings.TrimSpace(current)) {
	case "DRAFT":
		return []string{"OPEN", "LOCKED", "ONGOING", "GRADING", "SETTLED"}
	case "OPEN":
		return []string{"LOCKED", "ONGOING", "GRADING", "SETTLED"}
	case "LOCKED":
		return []string{"ONGOING", "GRADING", "SETTLED"}
	case "ONGOING":
		return []string{"GRADING", "SETTLED"}
	case "GRADING":
		return []string{"SETTLED"}
	default:
		return nil
	}
}

func isDirtySubStatus(status string) bool {
	return strings.EqualFold(strings.TrimSpace(status), "PENDING")
}

func recordFromResult(result attemptResult) activeRecord {
	errText := ""
	if result.err != nil {
		errText = result.err.Error()
	}
	return activeRecord{
		Time:             result.when.In(beijingLocation).Format(time.RFC3339),
		Index:            strconv.Itoa(result.index),
		EventID:          result.eventID,
		SubID:            result.subID,
		HomeOptionID:     result.homeOptionID,
		AwayOptionID:     result.awayOptionID,
		OracleID:         result.oracleID,
		CategoryID:       result.categoryID,
		EventType:        result.eventType,
		MainStatus:       result.mainStatus,
		SubStatus:        result.subStatus,
		PlayType:         result.playType,
		Title:            result.title,
		SubTitle:         result.subTitle,
		StartTime:        result.startTime.In(beijingLocation).Format(time.RFC3339),
		BettingCloseTime: result.bettingCloseTime.In(beijingLocation).Format(time.RFC3339),
		CloseTime:        result.closeTime.In(beijingLocation).Format(time.RFC3339),
		HomeTeamID:       result.homeTeamID,
		AwayTeamID:       result.awayTeamID,
		OptionIDs:        strings.Join(result.optionIDs, "|"),
		OptionNames:      strings.Join(result.optionNames, "|"),
		SettleValue:      result.settleValue,
		WinnerOptionID:   result.winnerOptionID,
		WinnerCondition:  result.winnerCondition,
		HandicapLine:     result.handicapLine,
		Error:            errText,
	}
}

func appendAttempt(output string, result attemptResult) error {
	return appendActiveLikeRecord(output, activeHeader, recordFromResult(result))
}

func appendActiveRecord(output string, record activeRecord) error {
	return appendActiveLikeRecord(output, activeHeader, record)
}

func appendActiveLikeRecord(output string, header []string, record activeRecord) error {
	file, writer, closeFn, err := openCSVAppender(output, header)
	if err != nil {
		return err
	}
	if output != "" {
		defer file.Close()
	}
	defer closeFn()
	if err := writer.Write(activeRecordFields(record)); err != nil {
		return err
	}
	writer.Flush()
	return writer.Error()
}

func appendExpiredRecord(output string, record activeRecord, archivedAt time.Time, reason string) error {
	if output == "" {
		writer := csv.NewWriter(os.Stdout)
		if err := writer.Write(expiredHeader); err != nil {
			return err
		}
		if err := writer.Write([]string{
			archivedAt.In(beijingLocation).Format("2006-01-02"),
			reason,
			"1",
			archivedAt.In(beijingLocation).Format(time.RFC3339),
		}); err != nil {
			return err
		}
		writer.Flush()
		return writer.Error()
	}

	summaries, err := loadExpiredArchiveSummaries(output)
	if err != nil {
		return err
	}

	date := archivedAt.In(beijingLocation).Format("2006-01-02")
	lastArchivedAt := archivedAt.In(beijingLocation).Format(time.RFC3339)
	updated := false
	for i := range summaries {
		if summaries[i].Date == date && summaries[i].ArchiveReason == reason {
			summaries[i].ArchivedCount++
			if laterRFC3339(lastArchivedAt, summaries[i].LastArchivedAt) {
				summaries[i].LastArchivedAt = lastArchivedAt
			}
			updated = true
			break
		}
	}
	if !updated {
		summaries = append(summaries, expiredArchiveSummary{
			Date:           date,
			ArchiveReason:  reason,
			ArchivedCount:  1,
			LastArchivedAt: lastArchivedAt,
		})
	}
	return rewriteExpiredArchiveSummaries(output, summaries)
}

func openCSVAppender(output string, header []string) (*os.File, *csv.Writer, func() error, error) {
	if output == "" {
		return os.Stdout, csv.NewWriter(os.Stdout), func() error { return nil }, nil
	}
	if err := ensureCSVHeader(output, header); err != nil {
		return nil, nil, nil, err
	}
	needHeader := true
	if info, err := os.Stat(output); err == nil && info.Size() > 0 {
		needHeader = false
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil, err
	}
	file, err := os.OpenFile(output, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, nil, nil, err
	}
	writer := csv.NewWriter(file)
	if needHeader {
		if err := writer.Write(header); err != nil {
			file.Close()
			return nil, nil, nil, err
		}
		writer.Flush()
		if err := writer.Error(); err != nil {
			file.Close()
			return nil, nil, nil, err
		}
	}
	return file, writer, func() error {
		writer.Flush()
		return writer.Error()
	}, nil
}

func ensureCSVHeader(output string, desiredHeader []string) error {
	info, err := os.Stat(output)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.Size() == 0 {
		return nil
	}

	file, err := os.Open(output)
	if err != nil {
		return err
	}
	reader := csv.NewReader(file)
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true
	reader.TrimLeadingSpace = true
	currentHeader, err := reader.Read()
	if closeErr := file.Close(); closeErr != nil && err == nil {
		err = closeErr
	}
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}
	if headerMatchesDesired(currentHeader, desiredHeader) {
		return nil
	}
	return rewriteCSVWithHeader(output, currentHeader, desiredHeader)
}

func headerMatchesDesired(currentHeader, desiredHeader []string) bool {
	if len(currentHeader) != len(desiredHeader) {
		return false
	}
	for i, name := range desiredHeader {
		if strings.TrimSpace(currentHeader[i]) != strings.TrimSpace(name) {
			return false
		}
	}
	return true
}

func rewriteCSVWithHeader(output string, currentHeader, desiredHeader []string) error {
	input, err := os.Open(output)
	if err != nil {
		return err
	}
	defer input.Close()

	reader := csv.NewReader(input)
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true
	reader.TrimLeadingSpace = true
	if _, err := reader.Read(); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}

	tmp := output + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	writer := csv.NewWriter(out)
	if err := writer.Write(desiredHeader); err != nil {
		out.Close()
		return err
	}

	currentColumns := headerIndex(currentHeader)
	for {
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			out.Close()
			return err
		}
		next := make([]string, len(desiredHeader))
		for i, name := range desiredHeader {
			next[i] = cell(row, columnsOrDefault(currentColumns, name, -1))
		}
		if err := writer.Write(next); err != nil {
			out.Close()
			return err
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, output)
}

func loadActiveRecords(output string) ([]activeRecord, error) {
	if output == "" {
		return nil, nil
	}
	file, err := os.Open(output)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer file.Close()

	reader := csv.NewReader(file)
	reader.FieldsPerRecord = -1
	header, err := reader.Read()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, nil
		}
		return nil, err
	}
	var records []activeRecord
	for {
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		records = append(records, activeRecordFromMap(rowToMap(header, row)))
	}
	return records, nil
}

func loadExpiredArchiveSummaries(output string) ([]expiredArchiveSummary, error) {
	file, err := os.Open(output)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer file.Close()

	reader := csv.NewReader(file)
	reader.FieldsPerRecord = -1
	header, err := reader.Read()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, nil
		}
		return nil, err
	}
	var summaries []expiredArchiveSummary
	for {
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if isBlankCSVRow(row) {
			continue
		}
		record := rowToMap(header, row)
		if isExpiredSummaryRecord(record) {
			count, err := strconv.Atoi(strings.TrimSpace(record["archived_count"]))
			if err != nil || count <= 0 {
				count = 1
			}
			summaries = mergeExpiredArchiveSummary(summaries, expiredArchiveSummary{
				Date:           strings.TrimSpace(record["date"]),
				ArchiveReason:  strings.TrimSpace(record["archive_reason"]),
				ArchivedCount:  count,
				LastArchivedAt: strings.TrimSpace(record["last_archived_at"]),
			})
			continue
		}
		archivedAt := strings.TrimSpace(record["archived_at"])
		if archivedAt == "" {
			continue
		}
		parsed, err := time.Parse(time.RFC3339, archivedAt)
		if err != nil {
			continue
		}
		summaries = mergeExpiredArchiveSummary(summaries, expiredArchiveSummary{
			Date:           parsed.In(beijingLocation).Format("2006-01-02"),
			ArchiveReason:  strings.TrimSpace(record["archive_reason"]),
			ArchivedCount:  1,
			LastArchivedAt: archivedAt,
		})
	}
	return summaries, nil
}

func mergeExpiredArchiveSummary(summaries []expiredArchiveSummary, next expiredArchiveSummary) []expiredArchiveSummary {
	if strings.TrimSpace(next.Date) == "" {
		return summaries
	}
	for i := range summaries {
		if summaries[i].Date == next.Date && summaries[i].ArchiveReason == next.ArchiveReason {
			summaries[i].ArchivedCount += next.ArchivedCount
			if laterRFC3339(next.LastArchivedAt, summaries[i].LastArchivedAt) {
				summaries[i].LastArchivedAt = next.LastArchivedAt
			}
			return summaries
		}
	}
	return append(summaries, next)
}

func rewriteExpiredArchiveSummaries(output string, summaries []expiredArchiveSummary) error {
	file, err := os.OpenFile(output, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	defer file.Close()

	sort.SliceStable(summaries, func(i, j int) bool {
		if summaries[i].Date == summaries[j].Date {
			if summaries[i].ArchiveReason == summaries[j].ArchiveReason {
				return summaries[i].LastArchivedAt < summaries[j].LastArchivedAt
			}
			return summaries[i].ArchiveReason < summaries[j].ArchiveReason
		}
		return summaries[i].Date < summaries[j].Date
	})

	writer := csv.NewWriter(file)
	if err := writer.Write(expiredHeader); err != nil {
		return err
	}
	for _, summary := range summaries {
		if err := writer.Write([]string{
			summary.Date,
			summary.ArchiveReason,
			strconv.Itoa(summary.ArchivedCount),
			summary.LastArchivedAt,
		}); err != nil {
			return err
		}
	}
	writer.Flush()
	return writer.Error()
}

func isExpiredSummaryRecord(row map[string]string) bool {
	return strings.TrimSpace(row["archived_count"]) != "" || (strings.TrimSpace(row["date"]) != "" && strings.TrimSpace(row["archived_at"]) == "")
}

func isBlankCSVRow(row []string) bool {
	for _, value := range row {
		if strings.TrimSpace(value) != "" {
			return false
		}
	}
	return true
}

func laterRFC3339(left, right string) bool {
	if strings.TrimSpace(left) == "" {
		return false
	}
	if strings.TrimSpace(right) == "" {
		return true
	}
	leftTime, err := time.Parse(time.RFC3339, strings.TrimSpace(left))
	if err != nil {
		return false
	}
	rightTime, err := time.Parse(time.RFC3339, strings.TrimSpace(right))
	if err != nil {
		return true
	}
	return leftTime.After(rightTime)
}

func rewriteActiveRecords(output string, records []activeRecord) error {
	if output == "" {
		return nil
	}
	file, err := os.OpenFile(output, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	defer file.Close()
	writer := csv.NewWriter(file)
	if err := writer.Write(activeHeader); err != nil {
		return err
	}
	for _, record := range records {
		if err := writer.Write(activeRecordFields(record)); err != nil {
			return err
		}
	}
	writer.Flush()
	return writer.Error()
}

func rowToMap(header, row []string) map[string]string {
	out := map[string]string{}
	for i, key := range header {
		if i < len(row) {
			out[strings.TrimSpace(key)] = strings.TrimSpace(row[i])
		} else {
			out[strings.TrimSpace(key)] = ""
		}
	}
	return out
}

func activeRecordFromMap(row map[string]string) activeRecord {
	return activeRecord{
		Time:             row["time"],
		Index:            row["index"],
		EventID:          row["event_id"],
		SubID:            row["sub_id"],
		HomeOptionID:     row["home_option_id"],
		AwayOptionID:     row["away_option_id"],
		OracleID:         row["oracle_id"],
		CategoryID:       row["category_id"],
		EventType:        row["event_type"],
		MainStatus:       row["main_status"],
		SubStatus:        row["sub_status"],
		PlayType:         row["play_type"],
		Title:            row["title"],
		SubTitle:         row["sub_title"],
		StartTime:        row["start_time"],
		BettingCloseTime: row["betting_close_time"],
		CloseTime:        row["close_time"],
		HomeTeamID:       row["home_team_id"],
		AwayTeamID:       row["away_team_id"],
		OptionIDs:        row["option_ids"],
		OptionNames:      row["option_names"],
		SettleValue:      row["settle_value"],
		WinnerOptionID:   row["winner_option_id"],
		WinnerCondition:  row["winner_settle_condition"],
		HandicapLine:     row["handicap_line"],
		Error:            row["error"],
	}
}

func activeRecordFields(record activeRecord) []string {
	return []string{
		record.Time,
		record.Index,
		record.EventID,
		record.SubID,
		record.HomeOptionID,
		record.AwayOptionID,
		record.OracleID,
		record.CategoryID,
		record.EventType,
		record.MainStatus,
		record.SubStatus,
		record.PlayType,
		record.Title,
		record.SubTitle,
		record.StartTime,
		record.BettingCloseTime,
		record.CloseTime,
		record.HomeTeamID,
		record.AwayTeamID,
		record.OptionIDs,
		record.OptionNames,
		record.SettleValue,
		record.WinnerOptionID,
		record.WinnerCondition,
		record.HandicapLine,
		record.Error,
	}
}

func headerIndex(header []string) map[string]int {
	out := map[string]int{}
	for i, name := range header {
		key := strings.TrimSpace(name)
		if key == "" {
			continue
		}
		out[key] = i
	}
	return out
}

func columnsOrDefault(columns map[string]int, name string, fallback int) int {
	if idx, ok := columns[name]; ok {
		return idx
	}
	return fallback
}

func cell(row []string, index int) string {
	if index < 0 || index >= len(row) {
		return ""
	}
	return strings.TrimSpace(row[index])
}

func splitCSVList(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == '|' || r == ',' || r == ';'
	})
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if value := strings.TrimSpace(part); value != "" {
			out = append(out, value)
		}
	}
	return out
}

func boolToWinner(ok bool) int {
	if ok {
		return 1
	}
	return 0
}

func formatHandicapLine(v float64) string {
	return strconv.FormatFloat(v, 'f', 1, 64)
}

func randomInt(max int) (int, error) {
	if max <= 0 {
		return 0, errors.New("max must be greater than 0")
	}
	n, err := rand.Int(rand.Reader, big.NewInt(int64(max)))
	if err != nil {
		return 0, err
	}
	return int(n.Int64()), nil
}

func randomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func wait(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func joinURL(baseURL, relPath string) (string, error) {
	parsed, err := url.Parse(baseURL)
	if err != nil {
		return "", err
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("invalid base url %q", baseURL)
	}
	if strings.Contains(relPath, "?") {
		pathPart, queryPart, _ := strings.Cut(relPath, "?")
		parsed.Path = path.Join(parsed.Path, pathPart)
		parsed.RawQuery = queryPart
		return parsed.String(), nil
	}
	parsed.Path = path.Join(parsed.Path, relPath)
	return parsed.String(), nil
}

func printResult(result attemptResult) {
	status := "success"
	if result.err != nil {
		status = "failed"
	}
	fmt.Fprintf(
		os.Stderr,
		"[%s] #%d %s event_id=%s sub_id=%s oracle_id=%s main=%s sub=%s play_type=%s\n",
		result.when.In(beijingLocation).Format(time.RFC3339),
		result.index,
		status,
		result.eventID,
		result.subID,
		result.oracleID,
		result.mainStatus,
		result.subStatus,
		result.playType,
	)
	if result.err != nil {
		fmt.Fprintf(os.Stderr, "  error: %v\n", result.err)
	}
}

func formatCount(count int) string {
	if count == 0 {
		return "infinite"
	}
	return strconv.Itoa(count)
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

func envFloat64OrDefault(defaultValue float64, keys ...string) float64 {
	for _, key := range keys {
		raw := strings.TrimSpace(os.Getenv(key))
		if raw == "" {
			continue
		}
		value, err := strconv.ParseFloat(raw, 64)
		if err == nil {
			return value
		}
	}
	return defaultValue
}

func envDurationOrDefault(defaultValue time.Duration, keys ...string) time.Duration {
	for _, key := range keys {
		raw := strings.TrimSpace(os.Getenv(key))
		if raw == "" {
			continue
		}
		value, err := time.ParseDuration(raw)
		if err == nil {
			return value
		}
	}
	return defaultValue
}

type localDBConfig struct {
	Host     string
	Port     int
	Name     string
	User     string
	Password string
}

func buildPsqlCommand(ctx context.Context, cfg config, sql string) (*exec.Cmd, error) {
	env, err := buildPsqlEnv(cfg)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "psql", "-X", "-v", "ON_ERROR_STOP=1", "-qAt", "-F", "|", "-c", sql)
	cmd.Env = env
	return cmd, nil
}

func buildPsqlEnv(cfg config) ([]string, error) {
	env := os.Environ()
	overrides := map[string]string{}
	removals := map[string]struct{}{}

	if cfg.dbURL != "" {
		parsed, err := url.Parse(cfg.dbURL)
		if err != nil {
			return nil, fmt.Errorf("parse db-url: %w", err)
		}
		if parsed.Scheme != "postgres" && parsed.Scheme != "postgresql" {
			return nil, fmt.Errorf("db-url must use postgres:// or postgresql://, got %q", parsed.Scheme)
		}
		if host := parsed.Hostname(); host != "" {
			if shouldUsePsqlHost(host) {
				overrides["PGHOST"] = host
			} else {
				removals["PGHOST"] = struct{}{}
			}
		}
		if port := parsed.Port(); port != "" {
			overrides["PGPORT"] = port
		}
		if parsed.User != nil {
			if user := parsed.User.Username(); user != "" {
				overrides["PGUSER"] = user
			}
			if pass, ok := parsed.User.Password(); ok {
				overrides["PGPASSWORD"] = pass
			}
		}
		if dbName := strings.TrimPrefix(parsed.Path, "/"); dbName != "" {
			overrides["PGDATABASE"] = dbName
		}
		if sslmode := parsed.Query().Get("sslmode"); sslmode != "" {
			overrides["PGSSLMODE"] = sslmode
		}
	}

	if cfg.dbHost != "" {
		if shouldUsePsqlHost(cfg.dbHost) {
			overrides["PGHOST"] = cfg.dbHost
		} else {
			removals["PGHOST"] = struct{}{}
		}
	}
	if cfg.dbPort > 0 {
		overrides["PGPORT"] = strconv.Itoa(cfg.dbPort)
	}
	if cfg.dbName != "" {
		overrides["PGDATABASE"] = cfg.dbName
	}
	if cfg.dbUser != "" {
		overrides["PGUSER"] = cfg.dbUser
	}
	if cfg.dbPassword != "" {
		overrides["PGPASSWORD"] = cfg.dbPassword
	}
	if cfg.dbSSLMode != "" {
		overrides["PGSSLMODE"] = cfg.dbSSLMode
	}
	if len(overrides) == 0 {
		if !hasAnyPsqlEnv() {
			return nil, errors.New("database connection is not configured; set YOLOARC_DB_URL or PGHOST/PGDATABASE/PGUSER")
		}
		return env, nil
	}

	filtered := make([]string, 0, len(env)+len(overrides))
	for _, pair := range env {
		key, _, ok := strings.Cut(pair, "=")
		if !ok {
			filtered = append(filtered, pair)
			continue
		}
		if _, exists := removals[key]; exists {
			continue
		}
		if _, exists := overrides[key]; exists {
			continue
		}
		filtered = append(filtered, pair)
	}
	for key, value := range overrides {
		filtered = append(filtered, key+"="+value)
	}
	return filtered, nil
}

func shouldUsePsqlHost(host string) bool {
	// Keep explicit hosts, including localhost, so psql uses TCP instead of a Unix socket.
	return strings.TrimSpace(host) != ""
}

func hasAnyPsqlEnv() bool {
	for _, key := range []string{"PGHOST", "PGPORT", "PGDATABASE", "PGUSER", "PGPASSWORD", "PGSSLMODE"} {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			return true
		}
	}
	return false
}

func (cfg *config) applyLocalDBConfig() error {
	if cfg.dbURL != "" {
		return nil
	}
	path, found, err := discoverDBConfigPath(cfg.dbConfigPath)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}
	dbCfg, err := readMasterDBConfig(path)
	if err != nil {
		return err
	}
	if cfg.dbHost == "" {
		cfg.dbHost = dbCfg.Host
	}
	if cfg.dbPort == 0 {
		cfg.dbPort = dbCfg.Port
	}
	if cfg.dbName == "" {
		cfg.dbName = dbCfg.Name
	}
	if cfg.dbUser == "" {
		cfg.dbUser = dbCfg.User
	}
	if cfg.dbPassword == "" {
		cfg.dbPassword = dbCfg.Password
	}
	fmt.Fprintf(os.Stderr, "db config: %s\n", path)
	if strings.TrimSpace(cfg.dbPassword) == "" {
		fmt.Fprintln(os.Stderr, "warning: DB password is empty; set -db-password or PGPASSWORD if PostgreSQL requires authentication")
	}
	return nil
}

func discoverDBConfigPath(explicitPath string) (string, bool, error) {
	if explicitPath != "" {
		abs, err := filepath.Abs(explicitPath)
		if err != nil {
			return "", false, fmt.Errorf("resolve db-config: %w", err)
		}
		info, err := os.Stat(abs)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return "", false, fmt.Errorf("db-config %q not found", explicitPath)
			}
			return "", false, err
		}
		if info.IsDir() {
			return "", false, fmt.Errorf("db-config %q is a directory", explicitPath)
		}
		return abs, true, nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", false, err
	}
	candidates := []string{
		filepath.Join(cwd, "yoloarc-services-config.local.yaml"),
		filepath.Join(cwd, "..", "yoloarc-services", "yoloarc-services-config.local.yaml"),
		filepath.Join(cwd, "..", "..", "yoloarc-services", "yoloarc-services-config.local.yaml"),
		filepath.Join(cwd, "..", "..", "..", "yoloarc-services", "yoloarc-services-config.local.yaml"),
	}
	for _, candidate := range candidates {
		info, err := os.Stat(candidate)
		if err != nil || info.IsDir() {
			continue
		}
		return candidate, true, nil
	}
	return "", false, nil
}

func readMasterDBConfig(path string) (localDBConfig, error) {
	file, err := os.Open(path)
	if err != nil {
		return localDBConfig{}, fmt.Errorf("open db-config: %w", err)
	}
	defer file.Close()

	var cfg localDBConfig
	scanner := bufio.NewScanner(file)
	inMasterDB := false
	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		if indent == 0 {
			inMasterDB = strings.HasPrefix(trimmed, "master_db:")
			continue
		}
		if !inMasterDB {
			continue
		}
		key, rawValue, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		value := cleanYAMLScalar(rawValue)
		switch strings.TrimSpace(key) {
		case "host":
			cfg.Host = value
		case "port":
			if value == "" {
				continue
			}
			port, err := strconv.Atoi(value)
			if err != nil {
				return localDBConfig{}, fmt.Errorf("parse master_db.port in %s: %w", path, err)
			}
			cfg.Port = port
		case "name":
			cfg.Name = value
		case "user":
			cfg.User = value
		case "password":
			cfg.Password = value
		}
	}
	if err := scanner.Err(); err != nil {
		return localDBConfig{}, err
	}
	return cfg, nil
}

func cleanYAMLScalar(raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return ""
	}
	value = stripYAMLComment(value)
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if len(value) >= 2 {
		if (value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'') {
			if unquoted, err := strconv.Unquote(value); err == nil {
				return unquoted
			}
			return value[1 : len(value)-1]
		}
	}
	return value
}

func stripYAMLComment(value string) string {
	inSingle := false
	inDouble := false
	for i := 0; i < len(value); i++ {
		switch value[i] {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '#':
			if !inSingle && !inDouble {
				if i == 0 || value[i-1] == ' ' || value[i-1] == '\t' {
					return strings.TrimSpace(value[:i])
				}
			}
		}
	}
	return value
}

func quoteSQLLiteral(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

var _ = randomHex
