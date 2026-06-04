package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"hash/fnv"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ethereum/go-ethereum/accounts"
	"github.com/ethereum/go-ethereum/common/hexutil"
	ethcrypto "github.com/ethereum/go-ethereum/crypto"
)

const (
	defaultBaseURL         = "http://127.0.0.1:8080"
	registerPath           = "/api/v1/user/register"
	successCode            = 2000
	duplicateCode          = 4002
	defaultInterval        = time.Minute
	defaultDailyMinCount   = 50
	defaultDailyMaxCount   = 100
	defaultRequestTimeout  = 15 * time.Second
	defaultOutputPath      = "registered_c_users.csv"
	defaultUserPrefix      = "auto_c_user"
	defaultEmailDomain     = "example.test"
	defaultEffectiveAmount = "300"
	defaultDBPort          = 0
	defaultDBSSLMode       = ""
)

var beijingLocation = time.FixedZone("CST", 8*60*60)

var decimalPattern = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)

type registerRequest struct {
	UserName       string `json:"user_name"`
	Address        string `json:"address"`
	InvitationCode string `json:"invitation_code"`
	ParentAddress  string `json:"parent_address,omitempty"`
	Avatar         string `json:"avatar,omitempty"`
	Email          string `json:"email,omitempty"`
}

type registerResponse struct {
	GUID    string `json:"guid"`
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type config struct {
	baseURL                 string
	parentAddress           string
	interval                time.Duration
	count                   int
	dailyMinCount           int
	dailyMaxCount           int
	timeout                 time.Duration
	output                  string
	userPrefix              string
	emailDomain             string
	effectiveMinTradeAmount string
	dbURL                   string
	dbHost                  string
	dbPort                  int
	dbName                  string
	dbUser                  string
	dbPassword              string
	dbSSLMode               string
	dbConfigPath            string
	autoParent              bool
	registerViaDB           bool
	dryRun                  bool
}

type attemptResult struct {
	when            time.Time
	index           int
	address         string
	parent          string
	httpStatus      int
	registerCode    int
	registerMessage string
	guid            string
	err             error
}

type httpRegisterAttempt struct {
	status   int
	response registerResponse
}

func main() {
	cfg, err := parseConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "config error: %v\n", err)
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	endpoint, err := joinURL(cfg.baseURL, registerPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "invalid base url: %v\n", err)
		os.Exit(2)
	}

	var out io.Writer = os.Stdout
	var closeFile func() error
	if cfg.output != "" {
		file, err := os.OpenFile(cfg.output, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			fmt.Fprintf(os.Stderr, "open output file failed: %v\n", err)
			os.Exit(1)
		}
		out = file
		closeFile = file.Close
	}
	if closeFile != nil {
		defer func() {
			if err := closeFile(); err != nil {
				fmt.Fprintf(os.Stderr, "close output file failed: %v\n", err)
			}
		}()
	}

	writer := csv.NewWriter(out)
	defer writer.Flush()
	if err := writeCSVHeaderIfNeeded(writer, cfg.output); err != nil {
		fmt.Fprintf(os.Stderr, "write csv header failed: %v\n", err)
		os.Exit(1)
	}

	client := &http.Client{Timeout: cfg.timeout}
	fmt.Fprintf(os.Stderr, "register endpoint: %s\n", endpoint)
	if cfg.count == 0 {
		fmt.Fprintf(os.Stderr, "interval: %s, daily quota: %d-%d successful registrations per day\n", cfg.interval, cfg.dailyMinCount, cfg.dailyMaxCount)
	} else {
		fmt.Fprintf(os.Stderr, "interval: %s, count: %s\n", cfg.interval, formatCount(cfg.count))
	}
	if cfg.parentAddress != "" {
		fmt.Fprintf(os.Stderr, "parent_address: %s\n", cfg.parentAddress)
	} else if cfg.autoParent {
		fmt.Fprintf(os.Stderr, "parent_address: random effective user from database >= %s; fallback to active users\n", cfg.effectiveMinTradeAmount)
	} else {
		fmt.Fprintln(os.Stderr, "parent_address: disabled")
	}
	if cfg.registerViaDB {
		fmt.Fprintln(os.Stderr, "register mode: direct database")
	} else {
		fmt.Fprintln(os.Stderr, "register mode: HTTP first, auto-fallback to database on auth/transport failure")
	}

	if err := run(ctx, cfg, client, endpoint, writer); err != nil {
		fmt.Fprintf(os.Stderr, "stopped: %v\n", err)
		os.Exit(1)
	}
}

func parseConfig() (config, error) {
	var cfg config

	flag.StringVar(&cfg.baseURL, "base-url", envOrDefault(defaultBaseURL, "YOLOARC_API_BASE_URL", "YOLOARC_BASE_URL"), "yoloarc-services C端 API base URL")
	flag.StringVar(&cfg.parentAddress, "parent-address", envOrDefault("", "YOLOARC_PARENT_ADDRESS"), "可选：已存在的上级用户 address")
	flag.DurationVar(&cfg.interval, "interval", envDurationOrDefault(defaultInterval, "YOLOARC_REGISTER_INTERVAL"), "注册间隔，例如 1m、30s")
	flag.IntVar(&cfg.count, "count", envIntOrDefault(0, "YOLOARC_REGISTER_COUNT"), "注册数量；0 表示按每日配额一直运行")
	flag.IntVar(&cfg.dailyMinCount, "daily-min-count", envIntOrDefault(defaultDailyMinCount, "YOLOARC_REGISTER_DAILY_MIN_COUNT"), "count=0 时每天最少注册成功数量")
	flag.IntVar(&cfg.dailyMaxCount, "daily-max-count", envIntOrDefault(defaultDailyMaxCount, "YOLOARC_REGISTER_DAILY_MAX_COUNT"), "count=0 时每天最多注册成功数量")
	flag.DurationVar(&cfg.timeout, "timeout", envDurationOrDefault(defaultRequestTimeout, "YOLOARC_REGISTER_TIMEOUT"), "单次 HTTP 请求超时时间")
	flag.StringVar(&cfg.output, "output", envOrDefault(defaultOutputPath, "YOLOARC_REGISTER_OUTPUT"), "CSV 结果日志；空字符串表示输出到 stdout")
	flag.StringVar(&cfg.userPrefix, "user-prefix", envOrDefault(defaultUserPrefix, "YOLOARC_USER_PREFIX"), "自动生成 user_name 的前缀")
	flag.StringVar(&cfg.emailDomain, "email-domain", envOrDefault(defaultEmailDomain, "YOLOARC_EMAIL_DOMAIN"), "自动生成 email 的域名；空字符串表示不传 email")
	flag.StringVar(&cfg.effectiveMinTradeAmount, "effective-min-trade-amount", envOrDefault(defaultEffectiveAmount, "YOLOARC_EFFECTIVE_MIN_TRADE_AMOUNT"), "自动选择上级时优先使用的有效用户门槛")
	flag.StringVar(&cfg.dbURL, "db-url", envOrDefault("", "YOLOARC_DB_URL", "DATABASE_URL"), "PostgreSQL URI，例如 postgres://user:pass@host:5432/dbname?sslmode=disable")
	flag.StringVar(&cfg.dbHost, "db-host", envOrDefault("", "YOLOARC_DB_HOST", "PGHOST"), "PostgreSQL host")
	flag.IntVar(&cfg.dbPort, "db-port", envIntOrDefault(defaultDBPort, "YOLOARC_DB_PORT", "PGPORT"), "PostgreSQL port")
	flag.StringVar(&cfg.dbName, "db-name", envOrDefault("", "YOLOARC_DB_NAME", "PGDATABASE"), "PostgreSQL database name")
	flag.StringVar(&cfg.dbUser, "db-user", envOrDefault("", "YOLOARC_DB_USER", "PGUSER"), "PostgreSQL user")
	flag.StringVar(&cfg.dbPassword, "db-password", envOrDefault("", "YOLOARC_DB_PASSWORD", "PGPASSWORD"), "PostgreSQL password")
	flag.StringVar(&cfg.dbSSLMode, "db-sslmode", envOrDefault(defaultDBSSLMode, "YOLOARC_DB_SSLMODE", "PGSSLMODE"), "PostgreSQL sslmode，例如 disable 或 require")
	flag.StringVar(&cfg.dbConfigPath, "db-config", envOrDefault("", "YOLOARC_DB_CONFIG"), "可选：自动读取 master_db 的 YAML 配置文件")
	flag.BoolVar(&cfg.autoParent, "auto-parent", envBoolOrDefault(true, "YOLOARC_AUTO_PARENT"), "parent-address 为空时，自动从数据库随机选择 is_active=true 的有效用户作为上级")
	flag.BoolVar(&cfg.registerViaDB, "register-via-db", envBoolOrDefault(false, "YOLOARC_REGISTER_VIA_DB"), "直接写数据库完成注册；HTTP 注册返回 401/403 或请求失败时也会自动回退")
	flag.BoolVar(&cfg.dryRun, "dry-run", envBoolOrDefault(false, "YOLOARC_REGISTER_DRY_RUN"), "只打印请求和日志，不真正调用接口或写库")
	flag.Parse()

	cfg.baseURL = strings.TrimSpace(cfg.baseURL)
	cfg.parentAddress = strings.TrimSpace(cfg.parentAddress)
	cfg.output = strings.TrimSpace(cfg.output)
	cfg.userPrefix = strings.TrimSpace(cfg.userPrefix)
	cfg.emailDomain = strings.TrimSpace(cfg.emailDomain)
	cfg.effectiveMinTradeAmount = strings.TrimSpace(cfg.effectiveMinTradeAmount)
	cfg.dbURL = strings.TrimSpace(cfg.dbURL)
	cfg.dbHost = strings.TrimSpace(cfg.dbHost)
	cfg.dbName = strings.TrimSpace(cfg.dbName)
	cfg.dbUser = strings.TrimSpace(cfg.dbUser)
	cfg.dbPassword = strings.TrimSpace(cfg.dbPassword)
	cfg.dbSSLMode = strings.TrimSpace(cfg.dbSSLMode)
	cfg.dbConfigPath = strings.TrimSpace(cfg.dbConfigPath)

	if cfg.baseURL == "" {
		return cfg, errors.New("base-url is required")
	}
	if cfg.interval <= 0 {
		return cfg, errors.New("interval must be greater than 0")
	}
	if cfg.count < 0 {
		return cfg, errors.New("count cannot be negative")
	}
	if cfg.dailyMinCount <= 0 {
		return cfg, errors.New("daily-min-count must be greater than 0")
	}
	if cfg.dailyMaxCount < cfg.dailyMinCount {
		return cfg, errors.New("daily-max-count must be greater than or equal to daily-min-count")
	}
	if cfg.timeout <= 0 {
		return cfg, errors.New("timeout must be greater than 0")
	}
	if cfg.userPrefix == "" {
		return cfg, errors.New("user-prefix is required")
	}
	if cfg.effectiveMinTradeAmount == "" {
		return cfg, errors.New("effective-min-trade-amount is required")
	}
	if !decimalPattern.MatchString(cfg.effectiveMinTradeAmount) {
		return cfg, fmt.Errorf("invalid effective-min-trade-amount %q", cfg.effectiveMinTradeAmount)
	}

	if err := cfg.applyLocalDBConfig(); err != nil {
		return cfg, err
	}

	return cfg, nil
}

func run(ctx context.Context, cfg config, client *http.Client, endpoint string, writer *csv.Writer) error {
	if cfg.count == 0 {
		return runDailyQuota(ctx, cfg, client, endpoint, writer)
	}
	for i := 1; cfg.count == 0 || i <= cfg.count; i++ {
		result := registerOnce(ctx, cfg, client, endpoint, i)
		if err := writeResult(writer, result); err != nil {
			return err
		}
		printResult(result)

		if cfg.count > 0 && i >= cfg.count {
			return nil
		}
		if err := wait(ctx, cfg.interval); err != nil {
			return nil
		}
	}
	return nil
}

func runDailyQuota(ctx context.Context, cfg config, client *http.Client, endpoint string, writer *csv.Writer) error {
	for {
		target, err := dailyQuotaTarget(cfg.dailyMinCount, cfg.dailyMaxCount, time.Now())
		if err != nil {
			return err
		}

		fmt.Fprintf(os.Stderr, "daily quota target: %d successful registrations\n", target)
		successCount := countSuccessfulRegistrations(cfg.output)
		if successCount >= target {
			next := nextBeijingDayStart(time.Now())
			fmt.Fprintf(os.Stderr, "daily quota already reached: %d/%d, next run at %s Beijing time\n", successCount, target, next.In(beijingLocation).Format(time.RFC3339))
			if err := wait(ctx, time.Until(next)); err != nil {
				return nil
			}
			continue
		}

		attemptIndex := 1
		for successCount < target {
			result := registerOnce(ctx, cfg, client, endpoint, attemptIndex)
			attemptIndex++
			if err := writeResult(writer, result); err != nil {
				return err
			}
			printResult(result)
			if result.err == nil && result.registerCode == successCode && result.address != "" && !cfg.dryRun {
				successCount++
			}

			if ctx.Err() != nil {
				return ctx.Err()
			}
			if successCount >= target {
				break
			}
			if err := wait(ctx, cfg.interval); err != nil {
				return nil
			}
		}

		next := nextBeijingDayStart(time.Now())
		fmt.Fprintf(os.Stderr, "daily quota reached: %d/%d, next run at %s Beijing time\n", successCount, target, next.In(beijingLocation).Format(time.RFC3339))
		if err := wait(ctx, time.Until(next)); err != nil {
			return nil
		}
	}
}

func dailyQuotaTarget(minCount, maxCount int, now time.Time) (int, error) {
	if minCount <= 0 {
		return 0, errors.New("daily quota minimum must be greater than 0")
	}
	if maxCount < minCount {
		return 0, errors.New("daily quota maximum must be greater than or equal to minimum")
	}
	seed := now.In(beijingLocation).Format("2006-01-02")
	hasher := fnv.New32a()
	_, _ = hasher.Write([]byte(seed))
	span := maxCount - minCount + 1
	return minCount + int(hasher.Sum32()%uint32(span)), nil
}

func nextBeijingDayStart(now time.Time) time.Time {
	local := now.In(beijingLocation)
	y, m, d := local.Date()
	return time.Date(y, m, d+1, 0, 0, 0, 0, beijingLocation)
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
	return time.Time{}, false
}

func countSuccessfulRegistrations(output string) int {
	return countSuccessfulRegistrationsForDay(output, time.Now().In(beijingLocation))
}

func countSuccessfulRegistrationsForDay(output string, day time.Time) int {
	if strings.TrimSpace(output) == "" {
		return 0
	}

	file, err := os.Open(output)
	if err != nil {
		return 0
	}
	defer file.Close()

	reader := csv.NewReader(file)
	reader.FieldsPerRecord = -1
	header, err := reader.Read()
	if err != nil {
		return 0
	}
	columns := map[string]int{}
	for i, name := range header {
		columns[strings.TrimSpace(name)] = i
	}
	addressColumn, ok := columns["address"]
	if !ok {
		return 0
	}
	timeColumn, hasTimeColumn := columns["time"]
	codeColumn, hasCodeColumn := columns["register_code"]
	errorColumn, hasErrorColumn := columns["error"]

	seen := map[string]struct{}{}
	day = day.In(beijingLocation)
	count := 0
	for {
		row, err := reader.Read()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return count
		}
		if addressColumn >= len(row) {
			continue
		}
		address := strings.TrimSpace(row[addressColumn])
		if address == "" {
			continue
		}
		if _, exists := seen[address]; exists {
			continue
		}
		if hasTimeColumn {
			if timeColumn >= len(row) {
				continue
			}
			rowTime, ok := parseTime(row[timeColumn])
			if !ok {
				continue
			}
			rowDay := rowTime.In(beijingLocation)
			if rowDay.Year() != day.Year() || rowDay.YearDay() != day.YearDay() {
				continue
			}
		}
		if hasErrorColumn && errorColumn < len(row) && strings.TrimSpace(row[errorColumn]) != "" {
			continue
		}
		if hasCodeColumn && (codeColumn >= len(row) || strings.TrimSpace(row[codeColumn]) != strconv.Itoa(successCode)) {
			continue
		}
		seen[address] = struct{}{}
		count++
	}
	return count
}

func registerOnce(ctx context.Context, cfg config, client *http.Client, endpoint string, index int) attemptResult {
	now := time.Now()
	address, signatureMessage, signature, err := generateSignedAddress(now)
	if err != nil {
		return attemptResult{when: now, index: index, err: err}
	}

	parentAddress, err := resolveParentAddress(ctx, cfg, address)
	if err != nil {
		return attemptResult{when: now, index: index, address: address, err: err}
	}

	result := attemptResult{
		when:    now,
		index:   index,
		address: address,
		parent:  parentAddress,
	}

	reqBody := registerRequest{
		UserName:       fmt.Sprintf("%s_%s_%04d", cfg.userPrefix, now.In(beijingLocation).Format("20060102150405"), index),
		Address:        address,
		InvitationCode: fmt.Sprintf("AUTO%s%04d", now.In(beijingLocation).Format("060102150405"), index),
		ParentAddress:  parentAddress,
	}
	if cfg.emailDomain != "" {
		reqBody.Email = fmt.Sprintf("%s_%s_%04d@%s", cfg.userPrefix, now.In(beijingLocation).Format("20060102150405"), index, cfg.emailDomain)
	}

	payload, err := json.Marshal(reqBody)
	if err != nil {
		result.err = err
		return result
	}

	if cfg.dryRun {
		result.registerCode = successCode
		result.registerMessage = "dry run"
		return result
	}

	registered := false
	var fallbackReason string
	if cfg.registerViaDB {
		fallbackReason = "forced by configuration"
	} else {
		httpAttempt, httpErr := registerViaHTTP(ctx, client, endpoint, payload, signatureMessage, signature)
		result.httpStatus = httpAttempt.status
		result.registerCode = httpAttempt.response.Code
		result.registerMessage = httpAttempt.response.Message
		result.guid = httpAttempt.response.GUID

		if httpErr == nil && httpAttempt.status >= 200 && httpAttempt.status < 300 && httpAttempt.response.Code == successCode {
			registered = true
		}
		if !registered {
			if shouldFallbackToDB(httpAttempt.status, httpErr) {
				fallbackReason = formatDBFallbackReason(httpAttempt.status, httpAttempt.response.Message, httpErr)
				fmt.Fprintf(os.Stderr, "register fallback: %s\n", fallbackReason)
			} else {
				if httpErr != nil {
					result.err = httpErr
				} else if httpAttempt.status < 200 || httpAttempt.status >= 300 {
					result.err = fmt.Errorf("register http status %d", httpAttempt.status)
				} else {
					result.err = fmt.Errorf("register api code %d: %s", httpAttempt.response.Code, httpAttempt.response.Message)
				}
				return result
			}
		}
	}

	if !registered {
		dbResp, dbErr := registerViaDatabase(ctx, cfg, reqBody)
		result.httpStatus = http.StatusOK
		result.registerCode = dbResp.Code
		result.registerMessage = annotateRegisterMessage(dbResp.Message, fallbackReason)
		result.guid = dbResp.GUID
		if dbErr != nil {
			result.err = dbErr
			return result
		}
		if dbResp.Code != successCode {
			result.err = fmt.Errorf("register api code %d: %s", dbResp.Code, dbResp.Message)
			return result
		}
	}
	return result
}

func registerViaHTTP(ctx context.Context, client *http.Client, endpoint string, payload []byte, signatureMessage, signature string) (httpRegisterAttempt, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return httpRegisterAttempt{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("X-Signature-Message", signatureMessage)
	httpReq.Header.Set("X-Signature", signature)

	httpResp, err := client.Do(httpReq)
	if err != nil {
		return httpRegisterAttempt{}, err
	}
	defer httpResp.Body.Close()

	attempt := httpRegisterAttempt{status: httpResp.StatusCode}
	respBody, err := io.ReadAll(httpResp.Body)
	if err != nil {
		return attempt, err
	}
	if err := json.Unmarshal(respBody, &attempt.response); err != nil {
		return attempt, fmt.Errorf("decode register response: %w; body=%s", err, strings.TrimSpace(string(respBody)))
	}
	return attempt, nil
}

func shouldFallbackToDB(httpStatus int, err error) bool {
	if err != nil {
		return true
	}
	return httpStatus == http.StatusUnauthorized || httpStatus == http.StatusForbidden
}

func formatDBFallbackReason(httpStatus int, message string, err error) string {
	if err != nil {
		return fmt.Sprintf("HTTP request failed: %v", err)
	}
	if httpStatus == http.StatusUnauthorized || httpStatus == http.StatusForbidden {
		return fmt.Sprintf("HTTP returned %d", httpStatus)
	}
	message = strings.TrimSpace(message)
	if message == "" {
		return fmt.Sprintf("HTTP returned %d", httpStatus)
	}
	return fmt.Sprintf("HTTP returned %d: %s", httpStatus, message)
}

func annotateRegisterMessage(message, reason string) string {
	message = strings.TrimSpace(message)
	if message == "" {
		message = "Success"
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return message
	}
	return fmt.Sprintf("%s (registered via DB fallback after %s)", message, reason)
}

func registerViaDatabase(ctx context.Context, cfg config, req registerRequest) (registerResponse, error) {
	parentChain, err := loadParentGUIDChain(ctx, cfg, req.ParentAddress)
	if err != nil {
		if errors.Is(err, errNoRowFound) {
			return registerResponse{
				Code:    3000,
				Message: "parent_address not found",
			}, nil
		}
		return registerResponse{
			Code:    5000,
			Message: "Internal server error",
		}, err
	}

	userGUID, err := randomUUID()
	if err != nil {
		return registerResponse{Code: 5000, Message: "Internal server error"}, err
	}
	extensionGUID, err := randomUUID()
	if err != nil {
		return registerResponse{Code: 5000, Message: "Internal server error"}, err
	}

	sql := buildRegisterUserSQL(req, userGUID, extensionGUID, parentChain)
	cmd, err := buildPsqlCommand(ctx, cfg, sql)
	if err != nil {
		return registerResponse{Code: 5000, Message: "Internal server error"}, err
	}

	out, err := cmd.CombinedOutput()
	output := strings.TrimSpace(string(out))
	if err != nil {
		if output == "" {
			return registerResponse{Code: 5000, Message: "Internal server error"}, fmt.Errorf("psql register failed: %w", err)
		}
		return registerResponse{Code: 5000, Message: "Internal server error"}, fmt.Errorf("psql register failed: %w: %s", err, output)
	}
	if output == "" {
		return registerResponse{Code: 5000, Message: "Internal server error"}, errors.New("psql register returned empty result")
	}

	parts := strings.Split(output, "|")
	if len(parts) < 2 {
		return registerResponse{Code: 5000, Message: "Internal server error"}, fmt.Errorf("unexpected register result %q", output)
	}

	status := strings.TrimSpace(parts[0])
	guid := strings.TrimSpace(parts[1])
	switch status {
	case "ok":
		return registerResponse{
			Code:    successCode,
			Message: "Success",
			GUID:    guid,
		}, nil
	case "duplicate":
		return registerResponse{
			Code:    duplicateCode,
			Message: "address already registered",
		}, nil
	default:
		return registerResponse{Code: 5000, Message: "Internal server error"}, fmt.Errorf("unexpected register status %q", status)
	}
}

func loadParentGUIDChain(ctx context.Context, cfg config, parentAddress string) ([16]string, error) {
	var chain [16]string
	parentAddress = strings.TrimSpace(parentAddress)
	if parentAddress == "" {
		return chain, nil
	}

	sql := buildParentGUIDChainSQL(parentAddress)
	value, err := selectSingleScalar(ctx, cfg, sql, "register parent chain lookup")
	if err != nil {
		return chain, err
	}

	parts := strings.Split(value, "|")
	if len(parts) < len(chain) {
		return chain, fmt.Errorf("unexpected parent chain result %q", value)
	}
	for i := 0; i < len(chain); i++ {
		chain[i] = strings.TrimSpace(parts[i])
	}
	return chain, nil
}

func buildParentGUIDChainSQL(parentAddress string) string {
	parentLit := quoteSQLLiteral(parentAddress)
	return fmt.Sprintf(`
SELECT
    COALESCE(u.guid, ''),
    COALESCE(ue.l1_parent_guid, ''),
    COALESCE(ue.l2_parent_guid, ''),
    COALESCE(ue.l3_parent_guid, ''),
    COALESCE(ue.l4_parent_guid, ''),
    COALESCE(ue.l5_parent_guid, ''),
    COALESCE(ue.l6_parent_guid, ''),
    COALESCE(ue.l7_parent_guid, ''),
    COALESCE(ue.l8_parent_guid, ''),
    COALESCE(ue.l9_parent_guid, ''),
    COALESCE(ue.l10_parent_guid, ''),
    COALESCE(ue.l11_parent_guid, ''),
    COALESCE(ue.l12_parent_guid, ''),
    COALESCE(ue.l13_parent_guid, ''),
    COALESCE(ue.l14_parent_guid, ''),
    COALESCE(ue.l15_parent_guid, '')
FROM "user" u
JOIN user_extension ue ON ue.user_guid = u.guid
WHERE u.address = %s
  AND u.deleted_at IS NULL
  AND ue.deleted_at IS NULL
LIMIT 1;
`, parentLit)
}

func buildRegisterUserSQL(req registerRequest, userGUID, extensionGUID string, parentChain [16]string) string {
	parentValues := make([]string, len(parentChain))
	for i, value := range parentChain {
		parentValues[i] = quoteSQLLiteral(value)
	}

	return fmt.Sprintf(`
WITH existing_user AS (
    SELECT guid
    FROM "user"
    WHERE address = %s
      AND deleted_at IS NULL
    LIMIT 1
),
existing_extension AS (
    SELECT user_guid
    FROM user_extension
    WHERE address = %s
      AND deleted_at IS NULL
    LIMIT 1
),
user_insert AS (
    INSERT INTO "user" (guid, user_name, address, invitation_code, avatar, email)
    SELECT %s, %s, %s, %s, %s, %s
    WHERE NOT EXISTS (SELECT 1 FROM existing_user)
      AND NOT EXISTS (SELECT 1 FROM existing_extension)
    RETURNING guid
),
extension_insert AS (
    INSERT INTO user_extension (
        guid,
        user_guid,
        address,
        l1_parent_guid,
        l2_parent_guid,
        l3_parent_guid,
        l4_parent_guid,
        l5_parent_guid,
        l6_parent_guid,
        l7_parent_guid,
        l8_parent_guid,
        l9_parent_guid,
        l10_parent_guid,
        l11_parent_guid,
        l12_parent_guid,
        l13_parent_guid,
        l14_parent_guid,
        l15_parent_guid,
        l16_parent_guid
    )
    SELECT
        %s,
        guid,
        %s,
        %s,
        %s,
        %s,
        %s,
        %s,
        %s,
        %s,
        %s,
        %s,
        %s,
        %s,
        %s,
        %s,
        %s,
        %s,
        %s
    FROM user_insert
    RETURNING user_guid
)
SELECT
    CASE
        WHEN EXISTS (SELECT 1 FROM existing_user) OR EXISTS (SELECT 1 FROM existing_extension) THEN 'duplicate'
        WHEN EXISTS (SELECT 1 FROM extension_insert) THEN 'ok'
        ELSE 'error'
    END,
    COALESCE((SELECT guid FROM user_insert LIMIT 1), '');
`,
		quoteSQLLiteral(req.Address),
		quoteSQLLiteral(req.Address),
		quoteSQLLiteral(userGUID),
		quoteSQLLiteral(req.UserName),
		quoteSQLLiteral(req.Address),
		quoteSQLLiteral(req.InvitationCode),
		quoteSQLLiteral(req.Avatar),
		quoteSQLLiteral(req.Email),
		quoteSQLLiteral(extensionGUID),
		quoteSQLLiteral(req.Address),
		parentValues[0],
		parentValues[1],
		parentValues[2],
		parentValues[3],
		parentValues[4],
		parentValues[5],
		parentValues[6],
		parentValues[7],
		parentValues[8],
		parentValues[9],
		parentValues[10],
		parentValues[11],
		parentValues[12],
		parentValues[13],
		parentValues[14],
		parentValues[15],
	)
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

func resolveParentAddress(ctx context.Context, cfg config, excludeAddress string) (string, error) {
	if cfg.parentAddress != "" {
		if excludeAddress != "" && cfg.parentAddress == excludeAddress {
			return "", errors.New("parent-address cannot be the same as generated address")
		}
		return cfg.parentAddress, nil
	}
	if !cfg.autoParent {
		return "", nil
	}
	parent, err := selectEffectiveParentAddress(ctx, cfg, excludeAddress)
	if err == nil {
		return parent, nil
	}
	if !errors.Is(err, errNoEffectiveParent) {
		return "", err
	}
	return selectActiveParentAddress(ctx, cfg, excludeAddress)
}

var (
	errNoEffectiveParent = errors.New("no effective parent user found in database")
	errNoActiveParent    = errors.New("no active parent user found in database")
)

func selectEffectiveParentAddress(ctx context.Context, cfg config, excludeAddress string) (string, error) {
	sql := buildEffectiveParentSQL(excludeAddress, cfg.effectiveMinTradeAmount)
	parent, err := selectSingleAddress(ctx, cfg, sql)
	if err != nil {
		if errors.Is(err, errNoRowFound) {
			return "", errNoEffectiveParent
		}
		return "", err
	}
	return parent, nil
}

func selectActiveParentAddress(ctx context.Context, cfg config, excludeAddress string) (string, error) {
	sql := buildActiveParentSQL(excludeAddress)
	parent, err := selectSingleAddress(ctx, cfg, sql)
	if err != nil {
		if errors.Is(err, errNoRowFound) {
			return "", errNoActiveParent
		}
		return "", err
	}
	return parent, nil
}

var errNoRowFound = errors.New("no row found")

func selectSingleAddress(ctx context.Context, cfg config, sql string) (string, error) {
	return selectSingleScalar(ctx, cfg, sql, "parent lookup")
}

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

func buildEffectiveParentSQL(excludeAddress, threshold string) string {
	var sb strings.Builder
	sb.WriteString(`
SELECT candidate.address
FROM (
    SELECT DISTINCT u.address
    FROM "user" u
    JOIN user_extension ue ON ue.user_guid = u.guid
    JOIN user_daily_volume udv ON udv.user_guid = u.guid
    WHERE u.is_active = true
      AND u.deleted_at IS NULL
      AND ue.deleted_at IS NULL
      AND udv.trade_amount::numeric >= `)
	sb.WriteString(quoteSQLLiteral(threshold))
	sb.WriteString(`
      AND u.address <> ''`)
	if excludeAddress != "" {
		sb.WriteString("\n      AND u.address <> ")
		sb.WriteString(quoteSQLLiteral(excludeAddress))
	}
	sb.WriteString(`
    ) candidate
ORDER BY random()
LIMIT 1;
`)
	return sb.String()
}

func buildActiveParentSQL(excludeAddress string) string {
	var sb strings.Builder
	sb.WriteString(`
SELECT u.address
FROM "user" u
JOIN user_extension ue ON ue.user_guid = u.guid
WHERE u.is_active = true
  AND u.deleted_at IS NULL
  AND ue.deleted_at IS NULL
  AND u.address <> ''`)
	if excludeAddress != "" {
		sb.WriteString("\n  AND u.address <> ")
		sb.WriteString(quoteSQLLiteral(excludeAddress))
	}
	sb.WriteString(`
ORDER BY random()
LIMIT 1;
`)
	return sb.String()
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

func hasAnyPsqlEnv() bool {
	for _, key := range []string{"PGHOST", "PGPORT", "PGDATABASE", "PGUSER", "PGPASSWORD", "PGSSLMODE"} {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			return true
		}
	}
	return false
}

func generateSignedAddress(now time.Time) (string, string, string, error) {
	privateKey, err := ethcrypto.GenerateKey()
	if err != nil {
		return "", "", "", err
	}

	address := strings.ToLower(ethcrypto.PubkeyToAddress(privateKey.PublicKey).Hex())
	message := buildRegisterSignatureMessage(address, now)
	signature, err := signPersonalMessage(message, privateKey)
	if err != nil {
		return "", "", "", err
	}

	return address, message, signature, nil
}

func randomUUID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	buf[6] = (buf[6] & 0x0f) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x",
		buf[0:4],
		buf[4:6],
		buf[6:8],
		buf[8:10],
		buf[10:16],
	), nil
}

func buildRegisterSignatureMessage(address string, now time.Time) string {
	return fmt.Sprintf(
		"walletone register address=%s at=%s",
		strings.ToLower(strings.TrimSpace(address)),
		now.UTC().Format(time.RFC3339Nano),
	)
}

func signPersonalMessage(message string, privateKey *ecdsa.PrivateKey) (string, error) {
	hash := accounts.TextHash([]byte(message))
	signature, err := ethcrypto.Sign(hash, privateKey)
	if err != nil {
		return "", err
	}

	// Match the service middleware, which accepts recovery IDs in [27, 28].
	signature[64] += 27
	return hexutil.Encode(signature), nil
}

func randomTxHash() (string, error) {
	return randomHexAddress(32)
}

func randomHexAddress(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "0x" + hex.EncodeToString(buf), nil
}

func joinURL(baseURL, urlPath string) (string, error) {
	parsed, err := url.Parse(baseURL)
	if err != nil {
		return "", err
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("base-url must include scheme and host, got %q", baseURL)
	}
	parsed.Path = path.Join(parsed.Path, urlPath)
	return parsed.String(), nil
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

func writeCSVHeaderIfNeeded(writer *csv.Writer, output string) error {
	if output != "" {
		info, err := os.Stat(output)
		if err == nil && info.Size() > 0 {
			return nil
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return writer.Write([]string{
		"time",
		"index",
		"address",
		"parent_address",
		"http_status",
		"register_code",
		"register_message",
		"guid",
		"error",
	})
}

func writeResult(writer *csv.Writer, result attemptResult) error {
	errText := ""
	if result.err != nil {
		errText = result.err.Error()
	}
	if err := writer.Write([]string{
		result.when.In(beijingLocation).Format(time.RFC3339),
		fmt.Sprintf("%d", result.index),
		result.address,
		result.parent,
		fmt.Sprintf("%d", result.httpStatus),
		fmt.Sprintf("%d", result.registerCode),
		result.registerMessage,
		result.guid,
		errText,
	}); err != nil {
		return err
	}
	writer.Flush()
	return writer.Error()
}

func printResult(result attemptResult) {
	status := "success"
	if result.err != nil {
		status = "failed"
	}
	if result.registerCode == duplicateCode {
		status = "duplicate"
	}
	fmt.Fprintf(
		os.Stderr,
		"[%s] #%d %s address=%s parent=%s register_code=%d guid=%s\n",
		result.when.In(beijingLocation).Format(time.RFC3339),
		result.index,
		status,
		result.address,
		result.parent,
		result.registerCode,
		result.guid,
	)
	if result.err != nil {
		fmt.Fprintf(os.Stderr, "  error: %v\n", result.err)
	}
}

func quoteSQLLiteral(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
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
	return fmt.Sprintf("%d", count)
}
