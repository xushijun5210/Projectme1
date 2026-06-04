package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	defaultUsersPath           = "registered_c_users.csv"
	defaultEventsPath          = "active_sports_events.csv"
	defaultOutputPath          = "user_trades.csv"
	defaultInterval            = time.Minute
	defaultMinAmount           = 5
	defaultMaxAmount           = 1000
	defaultMaxOrdersPerUserSub = 5
	defaultRetryAttempts       = 20
	defaultFeeRate             = "0.001"
	defaultAssetGUID           = "USDT"
	defaultMainStatus          = "PUBLISHED"
	defaultSubStatus           = "OPEN"
	defaultOrderStatus         = "PENDING"
	defaultOrderType           = "market"
	defaultUsersPerEventMin    = 10
	defaultUsersPerEventMax    = 50
	defaultDBPort              = 0
	defaultDBSSLMode           = ""
	csvSuccessRegisterCode     = "2000"
	maxParentLevel             = 16
	beijingTimeLayout          = "2006-01-02 15:04:05"
)

var beijingLocation = time.FixedZone("CST", 8*60*60)

type config struct {
	usersPath           string
	eventsPath          string
	output              string
	interval            time.Duration
	count               int
	minAmount           int
	maxAmount           int
	maxOrdersPerUserSub int
	retryAttempts       int
	feeRate             string
	usersPerEventMin    int
	usersPerEventMax    int
	dbURL               string
	dbHost              string
	dbPort              int
	dbName              string
	dbUser              string
	dbPassword          string
	dbSSLMode           string
	dbConfigPath        string
	dryRun              bool
	dbCaps              dbCapabilities
}

type dbCapabilities struct {
	UserExtensionSteadyRatio bool
	OrderDirectionGUID       bool
	OrderType                bool
	OrderSteadyRatio         bool
	OrderEffectiveSize       bool
}

type registeredUser struct {
	Address string
	GUID    string
}

type activeEvent struct {
	EventID          string
	SubID            string
	HomeOptionID     string
	AwayOptionID     string
	OptionIDs        []string
	MainStatus       string
	SubStatus        string
	Title            string
	SubTitle         string
	StartTime        time.Time
	BettingCloseTime time.Time
	CloseTime        time.Time
}

type tradeAttempt struct {
	When                 time.Time
	Index                int
	Address              string
	UserGUID             string
	EventID              string
	SubID                string
	OptionID             string
	Outcome              string
	OrderGUID            string
	OrderCountForUserSub string
	Amount               string
	Fee                  string
	CreditBefore         string
	CreditAfter          string
	Status               string
	TxHash               string
	Error                string
}

type placeOrderResult struct {
	OrderGUID            string
	UserGUID             string
	Outcome              string
	OrderCountForUserSub string
	Amount               string
	Fee                  string
	CreditBefore         string
	CreditAfter          string
	Status               string
	TxHash               string
}

func main() {
	cfg, err := parseConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "config error: %v\n", err)
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if !cfg.dryRun {
		dbCaps, err := detectDBCapabilities(ctx, cfg)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: database capability check failed, using legacy order schema: %v\n", err)
		}
		cfg.dbCaps = dbCaps
	}

	fmt.Fprintf(os.Stderr, "trade users: %s\n", cfg.usersPath)
	fmt.Fprintf(os.Stderr, "trade events: %s\n", cfg.eventsPath)
	fmt.Fprintf(os.Stderr, "trade output: %s\n", cfg.output)
	fmt.Fprintf(os.Stderr, "interval: %s, count: %s\n", cfg.interval, formatCount(cfg.count))
	fmt.Fprintf(os.Stderr, "per-event trade target: random %d-%d unique users per active event\n", cfg.usersPerEventMin, cfg.usersPerEventMax)
	fmt.Fprintf(os.Stderr, "amount: random %d-%d U\n", cfg.minAmount, cfg.maxAmount)
	fmt.Fprintf(os.Stderr, "limit: each user + sub_event <= %d orders\n", cfg.maxOrdersPerUserSub)
	fmt.Fprintf(os.Stderr, "order schema: direction_guid=%t order_type=%t steady_ratio=%t effective_size=%t user_extension.steady_ratio=%t\n",
		cfg.dbCaps.OrderDirectionGUID,
		cfg.dbCaps.OrderType,
		cfg.dbCaps.OrderSteadyRatio,
		cfg.dbCaps.OrderEffectiveSize,
		cfg.dbCaps.UserExtensionSteadyRatio,
	)

	sequence := 1
	tradeTargets := map[string]int{}
	for round := 1; cfg.count == 0 || round <= cfg.count; round++ {
		attempts := runRound(ctx, cfg, sequence, tradeTargets)
		for _, attempt := range attempts {
			if attempt.Status == "WAITING" {
				printAttempt(attempt)
				continue
			}
			if err := appendTradeAttempt(cfg.output, attempt); err != nil {
				fmt.Fprintf(os.Stderr, "write trade log failed: %v\n", err)
				os.Exit(1)
			}
			printAttempt(attempt)
		}
		if len(attempts) > 0 {
			sequence += len(attempts)
		}

		if cfg.count > 0 && round >= cfg.count {
			return
		}
		if err := wait(ctx, cfg.interval); err != nil {
			return
		}
	}
}

func parseConfig() (config, error) {
	var cfg config
	flag.StringVar(&cfg.usersPath, "users", envOrDefault(defaultUsersPath, "WALLETONE_TRADE_USERS"), "已注册 C 端用户 CSV")
	flag.StringVar(&cfg.eventsPath, "events", envOrDefault(defaultEventsPath, "WALLETONE_TRADE_EVENTS"), "正在上架事件 CSV")
	flag.StringVar(&cfg.output, "output", envOrDefault(defaultOutputPath, "WALLETONE_TRADE_OUTPUT"), "交易流水 CSV")
	flag.DurationVar(&cfg.interval, "interval", envDurationOrDefault(defaultInterval, "WALLETONE_TRADE_INTERVAL"), "交易间隔，例如 1m、30s")
	flag.IntVar(&cfg.count, "count", envIntOrDefault(0, "WALLETONE_TRADE_COUNT"), "交易次数；0 表示一直运行")
	flag.IntVar(&cfg.minAmount, "min-amount", envIntOrDefault(defaultMinAmount, "WALLETONE_TRADE_MIN_AMOUNT"), "随机交易金额下限")
	flag.IntVar(&cfg.maxAmount, "max-amount", envIntOrDefault(defaultMaxAmount, "WALLETONE_TRADE_MAX_AMOUNT"), "随机交易金额上限")
	flag.IntVar(&cfg.maxOrdersPerUserSub, "max-orders-per-user-sub", envIntOrDefault(defaultMaxOrdersPerUserSub, "WALLETONE_TRADE_MAX_ORDERS_PER_USER_SUB"), "同一用户同一子事件最大订单数")
	flag.IntVar(&cfg.retryAttempts, "retry-attempts", envIntOrDefault(defaultRetryAttempts, "WALLETONE_TRADE_RETRY_ATTEMPTS"), "单轮随机重试次数")
	flag.StringVar(&cfg.feeRate, "fee-rate", envOrDefault(defaultFeeRate, "WALLETONE_TRADE_FEE_RATE"), "手续费率，例如 0.001")
	flag.IntVar(&cfg.usersPerEventMin, "users-per-event-min", envIntOrDefault(defaultUsersPerEventMin, "WALLETONE_TRADE_USERS_PER_EVENT_MIN"), "每个事件最少交易用户数")
	flag.IntVar(&cfg.usersPerEventMax, "users-per-event-max", envIntOrDefault(defaultUsersPerEventMax, "WALLETONE_TRADE_USERS_PER_EVENT_MAX"), "每个事件最多交易用户数")
	flag.StringVar(&cfg.dbURL, "db-url", envOrDefault("", "YOLOARC_DB_URL", "DATABASE_URL"), "PostgreSQL URI")
	flag.StringVar(&cfg.dbHost, "db-host", envOrDefault("", "YOLOARC_DB_HOST", "PGHOST"), "PostgreSQL host")
	flag.IntVar(&cfg.dbPort, "db-port", envIntOrDefault(defaultDBPort, "YOLOARC_DB_PORT", "PGPORT"), "PostgreSQL port")
	flag.StringVar(&cfg.dbName, "db-name", envOrDefault("", "YOLOARC_DB_NAME", "PGDATABASE"), "PostgreSQL database name")
	flag.StringVar(&cfg.dbUser, "db-user", envOrDefault("", "YOLOARC_DB_USER", "PGUSER"), "PostgreSQL user")
	flag.StringVar(&cfg.dbPassword, "db-password", envOrDefault("", "YOLOARC_DB_PASSWORD", "PGPASSWORD"), "PostgreSQL password")
	flag.StringVar(&cfg.dbSSLMode, "db-sslmode", envOrDefault(defaultDBSSLMode, "YOLOARC_DB_SSLMODE", "PGSSLMODE"), "PostgreSQL sslmode")
	flag.StringVar(&cfg.dbConfigPath, "db-config", envOrDefault("", "YOLOARC_DB_CONFIG"), "可选：自动读取 master_db 的 YAML 配置文件")
	flag.BoolVar(&cfg.dryRun, "dry-run", envBoolOrDefault(false, "WALLETONE_TRADE_DRY_RUN"), "只写模拟交易记录，不真正写库")
	flag.Parse()

	cfg.usersPath = strings.TrimSpace(cfg.usersPath)
	cfg.eventsPath = strings.TrimSpace(cfg.eventsPath)
	cfg.output = strings.TrimSpace(cfg.output)
	cfg.feeRate = strings.TrimSpace(cfg.feeRate)
	cfg.dbURL = strings.TrimSpace(cfg.dbURL)
	cfg.dbHost = strings.TrimSpace(cfg.dbHost)
	cfg.dbName = strings.TrimSpace(cfg.dbName)
	cfg.dbUser = strings.TrimSpace(cfg.dbUser)
	cfg.dbPassword = strings.TrimSpace(cfg.dbPassword)
	cfg.dbSSLMode = strings.TrimSpace(cfg.dbSSLMode)
	cfg.dbConfigPath = strings.TrimSpace(cfg.dbConfigPath)

	if cfg.usersPath == "" {
		return cfg, errors.New("users is required")
	}
	if cfg.eventsPath == "" {
		return cfg, errors.New("events is required")
	}
	if cfg.interval <= 0 {
		return cfg, errors.New("interval must be greater than 0")
	}
	if cfg.count < 0 {
		return cfg, errors.New("count cannot be negative")
	}
	if cfg.minAmount <= 0 {
		return cfg, errors.New("min-amount must be greater than 0")
	}
	if cfg.maxAmount < cfg.minAmount {
		return cfg, errors.New("max-amount must be greater than or equal to min-amount")
	}
	if cfg.maxOrdersPerUserSub <= 0 {
		return cfg, errors.New("max-orders-per-user-sub must be greater than 0")
	}
	if cfg.retryAttempts <= 0 {
		return cfg, errors.New("retry-attempts must be greater than 0")
	}
	if cfg.feeRate == "" {
		return cfg, errors.New("fee-rate is required")
	}
	if _, err := strconv.ParseFloat(cfg.feeRate, 64); err != nil {
		return cfg, fmt.Errorf("invalid fee-rate %q", cfg.feeRate)
	}
	if cfg.usersPerEventMin <= 0 {
		return cfg, errors.New("users-per-event-min must be greater than 0")
	}
	if cfg.usersPerEventMax < cfg.usersPerEventMin {
		return cfg, errors.New("users-per-event-max must be greater than or equal to users-per-event-min")
	}
	if err := cfg.applyLocalDBConfig(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func runOne(ctx context.Context, cfg config, index int) tradeAttempt {
	now := time.Now()
	attempt := tradeAttempt{When: now, Index: index}

	users, err := loadRegisteredUsers(cfg.usersPath)
	if err != nil {
		attempt.Error = fmt.Sprintf("load users: %v", err)
		return attempt
	}
	if len(users) == 0 {
		attempt.Status = "WAITING"
		attempt.Error = "no successful registered users found"
		return attempt
	}

	events, err := loadTradableEvents(cfg.eventsPath, now)
	if err != nil {
		attempt.Error = fmt.Sprintf("load events: %v", err)
		return attempt
	}
	if len(events) == 0 {
		attempt.Status = "WAITING"
		attempt.Error = "no tradable active events found"
		return attempt
	}

	var lastErr string
	for i := 0; i < cfg.retryAttempts; i++ {
		event, err := randomEvent(events)
		if err != nil {
			attempt.Error = err.Error()
			return attempt
		}
		optionID, err := randomOptionID(event)
		if err != nil {
			lastErr = err.Error()
			continue
		}
		amount, err := randomAmount(cfg.minAmount, cfg.maxAmount)
		if err != nil {
			attempt.Error = err.Error()
			return attempt
		}

		user, err := pickEligibleTradeUser(ctx, cfg, users, event, amount)
		if err != nil {
			lastErr = err.Error()
			continue
		}

		attempt.Address = user.Address
		attempt.UserGUID = user.GUID
		attempt.EventID = event.EventID
		attempt.SubID = event.SubID
		attempt.OptionID = optionID
		attempt.Amount = amount

		if cfg.dryRun {
			attempt.OrderGUID, _ = randomUUID()
			attempt.Outcome = "dry-run"
			attempt.Fee = formatDecimalMul(amount, cfg.feeRate)
			attempt.Status = defaultOrderStatus
			attempt.TxHash, _ = randomTxHash()
			attempt.OrderCountForUserSub = "1"
			return attempt
		}

		result, err := placeOrder(ctx, cfg, now, user.Address, event.EventID, event.SubID, optionID, amount)
		if err == nil {
			attempt.UserGUID = result.UserGUID
			attempt.OrderGUID = result.OrderGUID
			attempt.Outcome = result.Outcome
			attempt.OrderCountForUserSub = result.OrderCountForUserSub
			attempt.Fee = result.Fee
			attempt.CreditBefore = result.CreditBefore
			attempt.CreditAfter = result.CreditAfter
			attempt.Status = result.Status
			attempt.TxHash = result.TxHash
			return attempt
		}
		lastErr = err.Error()
	}

	attempt.Error = fmt.Sprintf("failed after %d random attempts: %s", cfg.retryAttempts, lastErr)
	return attempt
}

func runRound(ctx context.Context, cfg config, startIndex int, tradeTargets map[string]int) []tradeAttempt {
	now := time.Now()

	users, err := loadRegisteredUsers(cfg.usersPath)
	if err != nil {
		return []tradeAttempt{{When: now, Index: startIndex, Error: fmt.Sprintf("load users: %v", err)}}
	}
	if len(users) == 0 {
		return []tradeAttempt{{When: now, Index: startIndex, Status: "WAITING", Error: "no successful registered users found"}}
	}

	events, err := loadTradableEvents(cfg.eventsPath, now)
	if err != nil {
		return []tradeAttempt{{When: now, Index: startIndex, Error: fmt.Sprintf("load events: %v", err)}}
	}
	if len(events) == 0 {
		return []tradeAttempt{{When: now, Index: startIndex, Status: "WAITING", Error: "no tradable active events found"}}
	}

	used := map[string]map[string]struct{}{}
	attempts := make([]tradeAttempt, 0)
	index := startIndex

	for _, event := range events {
		target := tradeTargetForEvent(event.SubID, cfg.usersPerEventMin, cfg.usersPerEventMax, tradeTargets)
		existingCount, err := existingOrderCountForSub(ctx, cfg, event.SubID)
		if err != nil {
			attempts = append(attempts, tradeAttempt{When: now, Index: index, EventID: event.EventID, SubID: event.SubID, Error: err.Error()})
			index++
			continue
		}
		if existingCount >= target {
			continue
		}

		existingUsers, err := existingTradeUserGUIDsForSub(ctx, cfg, event.SubID)
		if err != nil {
			attempts = append(attempts, tradeAttempt{When: now, Index: index, EventID: event.EventID, SubID: event.SubID, Error: err.Error()})
			index++
			continue
		}
		currentUsed := used[event.SubID]
		availableCount := countAvailableTradeUsers(users, existingUsers, currentUsed)
		need := target - existingCount
		if need > availableCount {
			need = availableCount
		}
		for placed := 0; placed < need; placed++ {
			attempt, ok := runSingleTradeForEvent(ctx, cfg, users, event, used, existingUsers, index, now)
			attempts = append(attempts, attempt)
			index++
			if !ok && attempt.Error == "" && attempt.Status == "" {
				continue
			}
		}
	}

	if len(attempts) == 0 {
		attempts = append(attempts, tradeAttempt{When: now, Index: startIndex, Status: "WAITING", Error: "no eligible trade opportunities"})
	}
	return attempts
}

func runSingleTradeForEvent(ctx context.Context, cfg config, users []registeredUser, event activeEvent, used map[string]map[string]struct{}, existingUsers map[string]struct{}, index int, now time.Time) (tradeAttempt, bool) {
	attempt := tradeAttempt{When: now, Index: index}
	if len(users) == 0 {
		attempt.Status = "WAITING"
		attempt.Error = "no users available"
		return attempt, false
	}

	optionID, err := randomOptionID(event)
	if err != nil {
		attempt.Error = err.Error()
		return attempt, false
	}
	amount, err := randomAmount(cfg.minAmount, cfg.maxAmount)
	if err != nil {
		attempt.Error = err.Error()
		return attempt, false
	}
	user, err := pickEligibleTradeUserForEvent(ctx, cfg, users, event, amount, used, existingUsers)
	if err != nil {
		attempt.Error = err.Error()
		return attempt, false
	}

	attempt.Address = user.Address
	attempt.UserGUID = user.GUID
	attempt.EventID = event.EventID
	attempt.SubID = event.SubID
	attempt.OptionID = optionID
	attempt.Amount = amount

	if cfg.dryRun {
		attempt.OrderGUID, _ = randomUUID()
		attempt.Outcome = "dry-run"
		attempt.Fee = formatDecimalMul(amount, cfg.feeRate)
		attempt.Status = defaultOrderStatus
		attempt.TxHash, _ = randomTxHash()
		attempt.OrderCountForUserSub = "1"
		return attempt, true
	}

	result, err := placeOrder(ctx, cfg, now, user.Address, event.EventID, event.SubID, optionID, amount)
	if err != nil {
		attempt.Error = err.Error()
		return attempt, false
	}
	attempt.UserGUID = result.UserGUID
	attempt.OrderGUID = result.OrderGUID
	attempt.Outcome = result.Outcome
	attempt.OrderCountForUserSub = result.OrderCountForUserSub
	attempt.Fee = result.Fee
	attempt.CreditBefore = result.CreditBefore
	attempt.CreditAfter = result.CreditAfter
	attempt.Status = result.Status
	attempt.TxHash = result.TxHash
	if attempt.OrderGUID != "" {
		markTradeUsed(used, event.SubID, user.GUID)
	}
	return attempt, true
}

func pickEligibleTradeUserForEvent(ctx context.Context, cfg config, users []registeredUser, event activeEvent, amount string, used map[string]map[string]struct{}, existingUsers map[string]struct{}) (registeredUser, error) {
	if len(users) == 0 {
		return registeredUser{}, errors.New("no users available")
	}

	var filtered []registeredUser
	seen := used[event.SubID]
	for _, user := range users {
		guid := strings.TrimSpace(user.GUID)
		if guid == "" {
			continue
		}
		if seen != nil {
			if _, ok := seen[guid]; ok {
				continue
			}
		}
		if existingUsers != nil {
			if _, ok := existingUsers[guid]; ok {
				continue
			}
		}
		filtered = append(filtered, user)
	}
	if len(filtered) == 0 {
		return registeredUser{}, errors.New("no unused users available for event")
	}
	user, err := pickEligibleTradeUser(ctx, cfg, filtered, event, amount)
	if err != nil {
		return registeredUser{}, err
	}
	return user, nil
}

func markTradeUsed(used map[string]map[string]struct{}, subID, guid string) {
	if strings.TrimSpace(subID) == "" || strings.TrimSpace(guid) == "" {
		return
	}
	if used[subID] == nil {
		used[subID] = map[string]struct{}{}
	}
	used[subID][guid] = struct{}{}
}

func existingOrderCountForSub(ctx context.Context, cfg config, subID string) (int, error) {
	sql := fmt.Sprintf(`
SELECT COUNT(DISTINCT user_guid)::text
FROM "order"
WHERE sub_event_guid = %s
  AND deleted_at IS NULL;
`, quoteSQLLiteral(subID))
	value, err := selectSingleScalar(ctx, cfg, sql, "order count")
	if err != nil {
		if errors.Is(err, errNoRowFound) {
			return 0, nil
		}
		return 0, err
	}
	count, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return 0, fmt.Errorf("parse order count %q: %w", value, err)
	}
	return count, nil
}

var errNoRowFound = errors.New("no row found")

func selectSingleScalar(ctx context.Context, cfg config, sql, contextName string) (string, error) {
	cmd, err := buildPsqlCommand(ctx, cfg, sql)
	if err != nil {
		return "", err
	}

	out, err := cmd.CombinedOutput()
	output := strings.TrimSpace(string(out))
	if err != nil {
		if output == "" {
			return "", fmt.Errorf("psql %s failed: %w", contextName, err)
		}
		return "", fmt.Errorf("psql %s failed: %w: %s", contextName, err, output)
	}
	if output == "" {
		return "", errNoRowFound
	}
	return output, nil
}

func tradeTargetForEvent(subID string, minCount, maxCount int, cache map[string]int) int {
	if maxCount < minCount {
		maxCount = minCount
	}
	key := strings.TrimSpace(subID)
	if cache != nil && key != "" {
		if target, ok := cache[key]; ok {
			return target
		}
	}
	target := minCount
	span := maxCount - minCount + 1
	if span > 1 {
		n, err := randomInt(span)
		if err == nil {
			target = minCount + n
		}
	}
	if cache != nil && key != "" {
		cache[key] = target
	}
	return target
}

func capTradeNeed(target, existingCount, availableUsers int) int {
	if target <= existingCount || availableUsers <= 0 {
		return 0
	}
	need := target - existingCount
	if need > availableUsers {
		return availableUsers
	}
	return need
}

func knownUsedUserCount(used map[string]map[string]struct{}, subID string) int {
	if used == nil {
		return 0
	}
	return len(used[subID])
}

func availableNewUserCount(totalUsers, existingCount, currentRoundUsed int) int {
	available := totalUsers - existingCount - currentRoundUsed
	if available < 0 {
		return 0
	}
	return available
}

func countAvailableTradeUsers(users []registeredUser, existingUsers, currentRoundUsed map[string]struct{}) int {
	seen := map[string]struct{}{}
	for _, user := range users {
		guid := strings.TrimSpace(user.GUID)
		if guid == "" {
			continue
		}
		if existingUsers != nil {
			if _, ok := existingUsers[guid]; ok {
				continue
			}
		}
		if currentRoundUsed != nil {
			if _, ok := currentRoundUsed[guid]; ok {
				continue
			}
		}
		if _, ok := seen[guid]; ok {
			continue
		}
		seen[guid] = struct{}{}
	}
	return len(seen)
}

func existingTradeUserGUIDsForSub(ctx context.Context, cfg config, subID string) (map[string]struct{}, error) {
	sql := fmt.Sprintf(`
SELECT DISTINCT user_guid
FROM "order"
WHERE sub_event_guid = %s
  AND deleted_at IS NULL
  AND user_guid IS NOT NULL
  AND user_guid <> '';
`, quoteSQLLiteral(subID))
	cmd, err := buildPsqlCommand(ctx, cfg, sql)
	if err != nil {
		return nil, err
	}
	out, err := cmd.CombinedOutput()
	output := strings.TrimSpace(string(out))
	if err != nil {
		if output == "" {
			return nil, fmt.Errorf("psql existing trade users lookup failed: %w", err)
		}
		return nil, fmt.Errorf("psql existing trade users lookup failed: %w: %s", err, output)
	}
	if output == "" {
		return map[string]struct{}{}, nil
	}
	seen := map[string]struct{}{}
	for _, line := range strings.Split(output, "\n") {
		guid := strings.TrimSpace(line)
		if guid == "" {
			continue
		}
		seen[guid] = struct{}{}
	}
	return seen, nil
}

func pickEligibleTradeUser(ctx context.Context, cfg config, users []registeredUser, event activeEvent, amount string) (registeredUser, error) {
	if len(users) == 0 {
		return registeredUser{}, errors.New("no users available")
	}

	var b strings.Builder
	b.WriteString("WITH candidate(address, guid) AS (VALUES\n")
	wroteAny := false
	for _, user := range users {
		address := strings.TrimSpace(user.Address)
		guid := strings.TrimSpace(user.GUID)
		if address == "" || guid == "" {
			continue
		}
		if wroteAny {
			b.WriteString(",\n")
		}
		wroteAny = true
		b.WriteString(fmt.Sprintf("(%s, %s)", quoteSQLLiteral(address), quoteSQLLiteral(guid)))
	}
	if !wroteAny {
		return registeredUser{}, errors.New("no candidate users with address and guid")
	}

	b.WriteString(`), order_count AS (
    SELECT o.user_guid, COUNT(*)::int AS cnt
    FROM "order" o
    JOIN candidate c ON c.guid = o.user_guid
    WHERE o.sub_event_guid = `)
	b.WriteString(quoteSQLLiteral(event.SubID))
	b.WriteString(`
      AND o.deleted_at IS NULL
    GROUP BY o.user_guid
), eligible AS (
    SELECT u.guid, u.address
    FROM candidate c
    JOIN "user" u ON u.address = c.address
    LEFT JOIN order_count oc ON oc.user_guid = u.guid
    WHERE u.deleted_at IS NULL
      AND u.is_active = true
      AND COALESCE(oc.cnt, 0) < `)
	b.WriteString(strconv.Itoa(cfg.maxOrdersPerUserSub))
	b.WriteString(`
)
SELECT guid, address
FROM eligible
ORDER BY random()
LIMIT 1;
`)

	cmd, err := buildPsqlCommand(ctx, cfg, b.String())
	if err != nil {
		return registeredUser{}, err
	}
	out, err := cmd.CombinedOutput()
	output := strings.TrimSpace(string(out))
	if err != nil {
		if output == "" {
			return registeredUser{}, fmt.Errorf("psql eligible user lookup failed: %w", err)
		}
		return registeredUser{}, fmt.Errorf("psql eligible user lookup failed: %w: %s", err, output)
	}
	if output == "" {
		return registeredUser{}, errors.New("no eligible trade user returned")
	}
	parts := strings.Split(output, "|")
	if len(parts) < 2 {
		return registeredUser{}, fmt.Errorf("unexpected eligible user result %q", output)
	}
	return registeredUser{
		GUID:    strings.TrimSpace(parts[0]),
		Address: strings.TrimSpace(parts[1]),
	}, nil
}

func loadRegisteredUsers(path string) ([]registeredUser, error) {
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer file.Close()

	reader := csv.NewReader(file)
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true
	reader.TrimLeadingSpace = true

	header, err := reader.Read()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, nil
		}
		return nil, err
	}
	columns := headerIndex(header)
	addressCol, ok := columns["address"]
	if !ok {
		return nil, errors.New("registered users csv missing address column")
	}
	guidCol := columnsOrDefault(columns, "guid", -1)
	codeCol := columnsOrDefault(columns, "register_code", -1)
	errorCol := columnsOrDefault(columns, "error", -1)

	seen := map[string]struct{}{}
	var users []registeredUser
	for {
		row, err := reader.Read()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, err
		}
		address := cell(row, addressCol)
		if address == "" {
			continue
		}
		if errorCol >= 0 && cell(row, errorCol) != "" {
			continue
		}
		if codeCol >= 0 && cell(row, codeCol) != csvSuccessRegisterCode {
			continue
		}
		if _, ok := seen[address]; ok {
			continue
		}
		seen[address] = struct{}{}
		users = append(users, registeredUser{Address: address, GUID: cell(row, guidCol)})
	}
	return users, nil
}

func loadTradableEvents(path string, now time.Time) ([]activeEvent, error) {
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer file.Close()

	reader := csv.NewReader(file)
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true
	reader.TrimLeadingSpace = true

	header, err := reader.Read()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, nil
		}
		return nil, err
	}
	columns := headerIndex(header)
	required := []string{"event_id", "sub_id", "main_status", "sub_status", "start_time", "betting_close_time"}
	for _, name := range required {
		if _, ok := columns[name]; !ok {
			return nil, fmt.Errorf("active events csv missing %s column", name)
		}
	}

	var events []activeEvent
	for {
		row, err := reader.Read()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, err
		}
		mainStatus := cell(row, columns["main_status"])
		subStatus := cell(row, columns["sub_status"])
		if !strings.EqualFold(mainStatus, defaultMainStatus) || !strings.EqualFold(subStatus, defaultSubStatus) {
			continue
		}
		if errorCol, ok := columns["error"]; ok && cell(row, errorCol) != "" {
			continue
		}
		startTime, ok := parseTime(cell(row, columns["start_time"]))
		if !ok {
			continue
		}
		bettingCloseTime, ok := parseTime(cell(row, columns["betting_close_time"]))
		if !ok {
			continue
		}
		closeTime, _ := parseTime(cell(row, columnsOrDefault(columns, "close_time", -1)))
		if now.Before(startTime) || now.After(bettingCloseTime) {
			continue
		}
		event := activeEvent{
			EventID:          cell(row, columns["event_id"]),
			SubID:            cell(row, columns["sub_id"]),
			HomeOptionID:     cell(row, columnsOrDefault(columns, "home_option_id", -1)),
			AwayOptionID:     cell(row, columnsOrDefault(columns, "away_option_id", -1)),
			MainStatus:       mainStatus,
			SubStatus:        subStatus,
			Title:            cell(row, columnsOrDefault(columns, "title", -1)),
			SubTitle:         cell(row, columnsOrDefault(columns, "sub_title", -1)),
			StartTime:        startTime,
			BettingCloseTime: bettingCloseTime,
			CloseTime:        closeTime,
		}
		event.OptionIDs = collectEventOptionIDs(cell(row, columnsOrDefault(columns, "option_ids", -1)), event.HomeOptionID, event.AwayOptionID)
		if event.EventID == "" || event.SubID == "" || len(event.OptionIDs) == 0 {
			continue
		}
		events = append(events, event)
	}
	sort.SliceStable(events, func(i, j int) bool {
		return events[i].BettingCloseTime.After(events[j].BettingCloseTime)
	})
	return events, nil
}

func randomUser(users []registeredUser) (registeredUser, error) {
	if len(users) == 0 {
		return registeredUser{}, errors.New("no users available")
	}
	idx, err := randomInt(len(users))
	if err != nil {
		return registeredUser{}, err
	}
	return users[idx], nil
}

func randomEvent(events []activeEvent) (activeEvent, error) {
	if len(events) == 0 {
		return activeEvent{}, errors.New("no events available")
	}
	idx, err := randomInt(len(events))
	if err != nil {
		return activeEvent{}, err
	}
	return events[idx], nil
}

func randomOptionID(event activeEvent) (string, error) {
	options := collectEventOptionIDs("", event.OptionIDs...)
	if len(options) == 0 {
		return "", errors.New("event has no option id")
	}
	idx, err := randomInt(len(options))
	if err != nil {
		return "", err
	}
	return options[idx], nil
}

func collectEventOptionIDs(optionIDs string, fallbackIDs ...string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(fallbackIDs)+3)
	add := func(value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		if _, ok := seen[value]; ok {
			return
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	for _, value := range strings.FieldsFunc(optionIDs, func(r rune) bool {
		return r == '|' || r == ',' || r == ';'
	}) {
		add(value)
	}
	for _, value := range fallbackIDs {
		add(value)
	}
	return out
}

func randomAmount(minAmount, maxAmount int) (string, error) {
	if minAmount <= 0 || maxAmount < minAmount {
		return "", errors.New("invalid random amount range")
	}
	span := maxAmount - minAmount + 1
	n, err := rand.Int(rand.Reader, big.NewInt(int64(span)))
	if err != nil {
		return "", err
	}
	return strconv.Itoa(minAmount + int(n.Int64())), nil
}

func placeOrder(ctx context.Context, cfg config, now time.Time, address, eventID, subID, optionID, amount string) (placeOrderResult, error) {
	orderGUID, err := randomUUID()
	if err != nil {
		return placeOrderResult{}, err
	}
	txHash, err := randomTxHash()
	if err != nil {
		return placeOrderResult{}, err
	}
	rowGUIDs := make([]string, maxParentLevel+1)
	for i := range rowGUIDs {
		rowGUIDs[i], err = randomUUID()
		if err != nil {
			return placeOrderResult{}, err
		}
	}

	sql := buildPlaceOrderSQL(now, placeOrderInput{
		Address:             address,
		EventID:             eventID,
		SubID:               subID,
		OptionID:            optionID,
		Amount:              amount,
		FeeRate:             cfg.feeRate,
		MaxOrdersPerUserSub: cfg.maxOrdersPerUserSub,
		DBCaps:              cfg.dbCaps,
		TradeAt:             now.In(beijingLocation).Format(time.RFC3339),
		OrderGUID:           orderGUID,
		TxHash:              txHash,
		VolumeRowGUIDs:      rowGUIDs,
	})
	cmd, err := buildPsqlCommand(ctx, cfg, sql)
	if err != nil {
		return placeOrderResult{}, err
	}
	out, err := cmd.CombinedOutput()
	output := strings.TrimSpace(string(out))
	if err != nil {
		if output == "" {
			return placeOrderResult{}, fmt.Errorf("psql trade failed: %w", err)
		}
		return placeOrderResult{}, fmt.Errorf("psql trade failed: %w: %s", err, output)
	}
	if output == "" {
		return placeOrderResult{}, errors.New("no eligible trade row returned")
	}
	parts := strings.Split(output, "|")
	if len(parts) < 10 {
		return placeOrderResult{}, fmt.Errorf("unexpected trade result %q", output)
	}
	return placeOrderResult{
		OrderGUID:            strings.TrimSpace(parts[0]),
		UserGUID:             strings.TrimSpace(parts[1]),
		Outcome:              strings.TrimSpace(parts[2]),
		OrderCountForUserSub: strings.TrimSpace(parts[3]),
		Amount:               strings.TrimSpace(parts[4]),
		Fee:                  strings.TrimSpace(parts[5]),
		CreditBefore:         strings.TrimSpace(parts[6]),
		CreditAfter:          strings.TrimSpace(parts[7]),
		Status:               strings.TrimSpace(parts[8]),
		TxHash:               strings.TrimSpace(parts[9]),
	}, nil
}

type placeOrderInput struct {
	Address             string
	EventID             string
	SubID               string
	OptionID            string
	Amount              string
	FeeRate             string
	MaxOrdersPerUserSub int
	DBCaps              dbCapabilities
	TradeAt             string
	OrderGUID           string
	TxHash              string
	VolumeRowGUIDs      []string
}

func buildPlaceOrderSQL(now time.Time, input placeOrderInput) string {
	addressLit := quoteSQLLiteral(input.Address)
	eventLit := quoteSQLLiteral(input.EventID)
	subLit := quoteSQLLiteral(input.SubID)
	optionLit := quoteSQLLiteral(input.OptionID)
	amountLit := quoteSQLLiteral(input.Amount)
	feeRateLit := quoteSQLLiteral(input.FeeRate)
	tradeAtLit := quoteSQLLiteral(input.TradeAt)
	orderGUIDLit := quoteSQLLiteral(input.OrderGUID)
	txHashLit := quoteSQLLiteral(input.TxHash)
	dayIndex := utc8DayIndex(now)

	var b strings.Builder
	b.WriteString("WITH input AS (\n")
	b.WriteString(fmt.Sprintf("    SELECT %s::text AS address, %s::text AS event_id, %s::text AS sub_id, %s::text AS option_id,\n", addressLit, eventLit, subLit, optionLit))
	b.WriteString(fmt.Sprintf("           %s::numeric AS amount, %s::numeric AS fee_rate, %d::int AS max_orders,\n", amountLit, feeRateLit, input.MaxOrdersPerUserSub))
	b.WriteString(fmt.Sprintf("           %s::text AS order_guid, %s::text AS tx_hash, %d::int AS day_index, %s::timestamptz AS trade_at\n", orderGUIDLit, txHashLit, dayIndex, tradeAtLit))
	b.WriteString("), selected_user AS (\n")
	b.WriteString(`    SELECT u.guid, u.address
    FROM "user" u
    JOIN input i ON i.address = u.address
    WHERE u.deleted_at IS NULL
      AND u.is_active = true
    LIMIT 1
), selected_event AS (
    SELECT e.event_id
    FROM event_main e
    JOIN input i ON i.event_id = e.event_id
    WHERE e.status = 'PUBLISHED'
    LIMIT 1
), selected_sub AS (
    SELECT s.sub_id, s.event_id, s.start_time, s.betting_close_time
    FROM event_sub s
    JOIN input i ON i.sub_id = s.sub_id AND i.event_id = s.event_id
    WHERE s.status = 'OPEN'
      AND s.start_time <= i.trade_at
      AND s.betting_close_time >= i.trade_at
    LIMIT 1
), selected_option AS (
    SELECT o.option_id, o.option_name, o.odds::numeric AS odds
    FROM sub_option o
    JOIN input i ON i.option_id = o.option_id AND i.sub_id = o.sub_id
    LIMIT 1
), existing_orders AS (
    SELECT COUNT(1)::int AS count
    FROM "order" o
    JOIN selected_user u ON u.guid = o.user_guid
    JOIN input i ON i.sub_id = o.sub_event_guid
    WHERE o.deleted_at IS NULL
), selected_extension AS (
    SELECT ue.*`)
	if input.DBCaps.UserExtensionSteadyRatio {
		b.WriteString(" , COALESCE(ue.steady_ratio, 0)::int AS selected_steady_ratio")
	}
	b.WriteString(`
    FROM user_extension ue
    JOIN selected_user u ON u.guid = ue.user_guid
    WHERE ue.deleted_at IS NULL
    LIMIT 1
), computed AS (
    SELECT
        i.*,
        u.guid AS user_guid,
        opt.option_name AS outcome,
        ROUND(opt.odds, 4)::text AS price,
        (i.amount * i.fee_rate) AS fee,
`)
	if input.DBCaps.UserExtensionSteadyRatio {
		b.WriteString(`        COALESCE(ext.selected_steady_ratio, 0)::int AS steady_ratio,
        CASE
            WHEN COALESCE(ext.selected_steady_ratio, 0) > 0
                THEN i.amount * (100 - COALESCE(ext.selected_steady_ratio, 0)) / 100
            ELSE i.amount
        END AS effective_size,
`)
	} else {
		b.WriteString(`        0::int AS steady_ratio,
        i.amount AS effective_size,
`)
	}
	b.WriteString(`        ''::text AS credit_before,
        ''::text AS credit_after,
        eo.count AS old_order_count
    FROM input i
    JOIN selected_user u ON true
    JOIN selected_event e ON true
    JOIN selected_sub s ON true
    JOIN selected_option opt ON true
    JOIN existing_orders eo ON true
    LEFT JOIN selected_extension ext ON true
    WHERE eo.count < i.max_orders
), inserted_order AS (
`)
	orderColumns := []string{
		"guid",
		"user_guid",
		"event_guid",
		"sub_event_guid",
	}
	orderValues := []string{
		"c.order_guid",
		"c.user_guid",
		"c.event_id",
		"c.sub_id",
	}
	if input.DBCaps.OrderDirectionGUID {
		orderColumns = append(orderColumns, "direction_guid")
		orderValues = append(orderValues, "c.option_id")
	}
	orderColumns = append(orderColumns,
		"asset_guid",
		"day_index",
		"outcome",
		"price",
		"size",
		"cost",
		"fee",
		"profit",
		"status",
		"is_settled",
		"tx_hash",
	)
	orderValues = append(orderValues,
		quoteSQLLiteral(defaultAssetGUID),
		"c.day_index",
		"c.outcome",
		"c.price::numeric",
		"c.amount",
		"c.amount",
		"c.fee",
		"0",
		quoteSQLLiteral(defaultOrderStatus),
		"false",
		"c.tx_hash",
	)
	if input.DBCaps.OrderType {
		orderColumns = append(orderColumns, "order_type")
		orderValues = append(orderValues, quoteSQLLiteral(defaultOrderType))
	}
	if input.DBCaps.OrderSteadyRatio {
		orderColumns = append(orderColumns, "steady_ratio")
		orderValues = append(orderValues, "c.steady_ratio")
	}
	if input.DBCaps.OrderEffectiveSize {
		orderColumns = append(orderColumns, "effective_size")
		orderValues = append(orderValues, "c.effective_size")
	}
	orderColumns = append(orderColumns, "created_at", "updated_at")
	orderValues = append(orderValues, "NOW()", "NOW()")
	b.WriteString("    INSERT INTO \"order\" (\n")
	b.WriteString("        " + strings.Join(orderColumns, ", ") + "\n")
	b.WriteString("    )\n")
	b.WriteString("    SELECT\n")
	b.WriteString("        " + strings.Join(orderValues, ", ") + "\n")
	b.WriteString(`
    FROM computed c
    RETURNING guid, user_guid, outcome, size::text AS amount, fee::text, status, tx_hash
), self_volume AS (
    INSERT INTO user_daily_volume (guid, user_guid, day_index, trade_count, trade_amount, created_at, updated_at)
    SELECT `)
	b.WriteString(quoteSQLLiteral(volumeGUID(input.VolumeRowGUIDs, 0)))
	b.WriteString(`, io.user_guid, c.day_index, 1, c.amount, NOW(), NOW()
    FROM inserted_order io
    JOIN computed c ON c.order_guid = io.guid
    ON CONFLICT (user_guid, day_index) DO UPDATE
    SET trade_count = user_daily_volume.trade_count + 1,
        trade_amount = user_daily_volume.trade_amount + EXCLUDED.trade_amount,
        updated_at = NOW()
    RETURNING user_guid
)`)

	for level := 1; level <= maxParentLevel; level++ {
		parentCol := fmt.Sprintf("l%d_parent_guid", level)
		countCol := fmt.Sprintf("l%d_child_trade_count", level)
		amountCol := fmt.Sprintf("l%d_child_trade_amount", level)
		b.WriteString(fmt.Sprintf(`, child_volume_%d AS (
    INSERT INTO user_daily_volume (guid, user_guid, day_index, %s, %s, created_at, updated_at)
    SELECT %s, ext.%s, c.day_index, 1, c.effective_size, NOW(), NOW()
    FROM inserted_order io
    JOIN computed c ON c.order_guid = io.guid
    JOIN selected_extension ext ON true
    WHERE COALESCE(ext.%s, '') <> ''
    ON CONFLICT (user_guid, day_index) DO UPDATE
    SET %s = user_daily_volume.%s + 1,
        %s = user_daily_volume.%s + EXCLUDED.%s,
        updated_at = NOW()
    RETURNING user_guid
)`, level, countCol, amountCol, quoteSQLLiteral(volumeGUID(input.VolumeRowGUIDs, level)), parentCol, parentCol, countCol, countCol, amountCol, amountCol, amountCol))
	}

	b.WriteString(`
SELECT
    io.guid,
    io.user_guid,
    io.outcome,
    (c.old_order_count + 1)::text AS order_count_for_user_sub,
    io.amount,
    io.fee,
    c.credit_before,
    c.credit_after,
    io.status,
    io.tx_hash
FROM inserted_order io
JOIN computed c ON c.order_guid = io.guid;
`)
	return b.String()
}

func detectDBCapabilities(ctx context.Context, cfg config) (dbCapabilities, error) {
	sql := `
SELECT table_name || '.' || column_name
FROM information_schema.columns
WHERE table_schema = current_schema()
  AND (
    (table_name = 'user_extension' AND column_name IN ('steady_ratio'))
    OR (table_name = 'order' AND column_name IN ('direction_guid', 'order_type', 'steady_ratio', 'effective_size'))
  )
ORDER BY table_name, column_name;
`
	cmd, err := buildPsqlCommand(ctx, cfg, sql)
	if err != nil {
		return dbCapabilities{}, err
	}
	out, err := cmd.CombinedOutput()
	output := strings.TrimSpace(string(out))
	if err != nil {
		if output == "" {
			return dbCapabilities{}, fmt.Errorf("psql capability check failed: %w", err)
		}
		return dbCapabilities{}, fmt.Errorf("psql capability check failed: %w: %s", err, output)
	}

	var caps dbCapabilities
	for _, line := range strings.Split(output, "\n") {
		switch strings.TrimSpace(line) {
		case "user_extension.steady_ratio":
			caps.UserExtensionSteadyRatio = true
		case "order.direction_guid":
			caps.OrderDirectionGUID = true
		case "order.order_type":
			caps.OrderType = true
		case "order.steady_ratio":
			caps.OrderSteadyRatio = true
		case "order.effective_size":
			caps.OrderEffectiveSize = true
		}
	}
	return caps, nil
}

func volumeGUID(guids []string, index int) string {
	if index >= 0 && index < len(guids) && strings.TrimSpace(guids[index]) != "" {
		return guids[index]
	}
	fallback, _ := randomUUID()
	return fallback
}

func appendTradeAttempt(output string, attempt tradeAttempt) error {
	file, writer, closeFn, err := openCSVAppender(output, []string{
		"time",
		"index",
		"address",
		"user_guid",
		"event_id",
		"sub_id",
		"option_id",
		"outcome",
		"order_guid",
		"order_count_for_user_sub",
		"amount",
		"fee",
		"credit_before",
		"credit_after",
		"status",
		"tx_hash",
		"error",
	})
	if err != nil {
		return err
	}
	if output != "" {
		defer file.Close()
	}
	defer closeFn()
	err = writer.Write([]string{
		attempt.When.In(beijingLocation).Format(time.RFC3339),
		strconv.Itoa(attempt.Index),
		attempt.Address,
		attempt.UserGUID,
		attempt.EventID,
		attempt.SubID,
		attempt.OptionID,
		attempt.Outcome,
		attempt.OrderGUID,
		attempt.OrderCountForUserSub,
		attempt.Amount,
		attempt.Fee,
		attempt.CreditBefore,
		attempt.CreditAfter,
		attempt.Status,
		attempt.TxHash,
		attempt.Error,
	})
	if err != nil {
		return err
	}
	writer.Flush()
	return writer.Error()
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

func printAttempt(attempt tradeAttempt) {
	status := "success"
	if attempt.Status == "WAITING" {
		status = "waiting"
	} else if attempt.Error != "" {
		status = "failed"
	}
	fmt.Fprintf(
		os.Stderr,
		"[%s] #%d %s address=%s sub=%s option=%s amount=%s status=%s order=%s count=%s\n",
		attempt.When.In(beijingLocation).Format(time.RFC3339),
		attempt.Index,
		status,
		attempt.Address,
		attempt.SubID,
		attempt.OptionID,
		attempt.Amount,
		attempt.Status,
		attempt.OrderGUID,
		attempt.OrderCountForUserSub,
	)
	if attempt.Error != "" {
		fmt.Fprintf(os.Stderr, "  error: %s\n", attempt.Error)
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

func parseTime(raw string) (time.Time, bool) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return time.Time{}, false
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
	if parsed, err := time.ParseInLocation(beijingTimeLayout, value, beijingLocation); err == nil {
		return parsed, true
	}
	return time.Time{}, false
}

func utc8DayIndex(t time.Time) int {
	local := t.In(beijingLocation)
	return local.Year()*10000 + int(local.Month())*100 + local.Day()
}

func formatDecimalMul(left, right string) string {
	l, lErr := strconv.ParseFloat(left, 64)
	r, rErr := strconv.ParseFloat(right, 64)
	if lErr != nil || rErr != nil {
		return ""
	}
	return strconv.FormatFloat(l*r, 'f', -1, 64)
}

func addDecimalStrings(left, right string) string {
	l, lErr := strconv.ParseFloat(strings.TrimSpace(left), 64)
	r, rErr := strconv.ParseFloat(strings.TrimSpace(right), 64)
	if lErr != nil || rErr != nil {
		return ""
	}
	return formatDecimal(l + r)
}

func formatDecimal(value float64) string {
	text := strconv.FormatFloat(value, 'f', 8, 64)
	text = strings.TrimRight(text, "0")
	text = strings.TrimRight(text, ".")
	if text == "" {
		return "0"
	}
	return text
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

func randomUUID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	buf[6] = (buf[6] & 0x0f) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	hexed := hex.EncodeToString(buf)
	return fmt.Sprintf("%s-%s-%s-%s-%s", hexed[0:8], hexed[8:12], hexed[12:16], hexed[16:20], hexed[20:32]), nil
}

func randomTxHash() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "0x" + hex.EncodeToString(buf), nil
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
	// Keep explicit hosts, including localhost, so psql uses TCP instead of falling back to a socket.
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

type localDBConfig struct {
	Host     string
	Port     int
	Name     string
	User     string
	Password string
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
		value := strings.TrimSpace(os.Getenv(key))
		if value == "" {
			continue
		}
		parsed, err := strconv.Atoi(value)
		if err == nil {
			return parsed
		}
	}
	return defaultValue
}

func envDurationOrDefault(defaultValue time.Duration, keys ...string) time.Duration {
	for _, key := range keys {
		value := strings.TrimSpace(os.Getenv(key))
		if value == "" {
			continue
		}
		parsed, err := time.ParseDuration(value)
		if err == nil {
			return parsed
		}
	}
	return defaultValue
}

func envBoolOrDefault(defaultValue bool, keys ...string) bool {
	for _, key := range keys {
		switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
		case "1", "true", "yes", "y", "on":
			return true
		case "0", "false", "no", "n", "off":
			return false
		}
	}
	return defaultValue
}

func formatCount(count int) string {
	if count == 0 {
		return "infinite"
	}
	return strconv.Itoa(count)
}

var _ = defaultAssetGUID
