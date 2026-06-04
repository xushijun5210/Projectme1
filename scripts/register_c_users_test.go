package main

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/accounts"
	"github.com/ethereum/go-ethereum/common/hexutil"
	ethcrypto "github.com/ethereum/go-ethereum/crypto"
)

func TestReadMasterDBConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "yoloarc-services-config.local.yaml")
	content := `
master_db:
  host: "localhost" # 数据库地址
  port: 5432 # PostgreSQL 端口
  name: "sportdb"
  user: "mac"
  password: "secret"
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg, err := readMasterDBConfig(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}

	if cfg.Host != "localhost" {
		t.Fatalf("host = %q", cfg.Host)
	}
	if cfg.Port != 5432 {
		t.Fatalf("port = %d", cfg.Port)
	}
	if cfg.Name != "sportdb" {
		t.Fatalf("name = %q", cfg.Name)
	}
	if cfg.User != "mac" {
		t.Fatalf("user = %q", cfg.User)
	}
	if cfg.Password != "secret" {
		t.Fatalf("password = %q", cfg.Password)
	}
}

func TestBuildEffectiveParentSQL(t *testing.T) {
	sql := buildEffectiveParentSQL("0xchild", "300")
	for _, want := range []string{
		`FROM (`,
		`SELECT DISTINCT u.address`,
		"JOIN user_extension ue",
		"JOIN user_daily_volume udv",
		"u.is_active = true",
		"u.deleted_at IS NULL",
		"ue.deleted_at IS NULL",
		"udv.trade_amount::numeric >= '300'",
		"u.address <> '0xchild'",
		"ORDER BY random()",
		"LIMIT 1",
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("sql missing %q: %s", want, sql)
		}
	}
}

func TestBuildActiveParentSQL(t *testing.T) {
	sql := buildActiveParentSQL("0xchild")
	for _, want := range []string{
		`FROM "user" u`,
		"JOIN user_extension ue",
		"u.is_active = true",
		"u.deleted_at IS NULL",
		"ue.deleted_at IS NULL",
		"u.address <> '0xchild'",
		"ORDER BY random()",
		"LIMIT 1",
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("sql missing %q: %s", want, sql)
		}
	}
}

func TestGenerateSignedAddress(t *testing.T) {
	now := time.Date(2026, 6, 2, 10, 8, 13, 123456000, time.UTC)
	address, message, signature, err := generateSignedAddress(now)
	if err != nil {
		t.Fatalf("generateSignedAddress: %v", err)
	}
	if !strings.HasPrefix(address, "0x") {
		t.Fatalf("address = %q", address)
	}
	if !strings.Contains(message, address) {
		t.Fatalf("message %q does not contain address %q", message, address)
	}
	recovered, err := recoverAddressFromSignature(message, signature)
	if err != nil {
		t.Fatalf("recoverAddressFromSignature: %v", err)
	}
	if recovered != address {
		t.Fatalf("recovered = %q, want %q", recovered, address)
	}
}

func TestSignPersonalMessage(t *testing.T) {
	privateKey, err := ethcrypto.HexToECDSA("b71c71a67e1177ad4e901695e1b4b9ee17ae16c6668d313eac2f96dbcda3f291")
	if err != nil {
		t.Fatalf("HexToECDSA: %v", err)
	}
	address := strings.ToLower(ethcrypto.PubkeyToAddress(privateKey.PublicKey).Hex())
	message := buildRegisterSignatureMessage(address, time.Date(2026, 6, 2, 0, 0, 0, 0, time.UTC))
	signature, err := signPersonalMessage(message, privateKey)
	if err != nil {
		t.Fatalf("signPersonalMessage: %v", err)
	}
	recovered, err := recoverAddressFromSignature(message, signature)
	if err != nil {
		t.Fatalf("recoverAddressFromSignature: %v", err)
	}
	if recovered != address {
		t.Fatalf("recovered = %q, want %q", recovered, address)
	}
}

func TestShouldFallbackToDB(t *testing.T) {
	if !shouldFallbackToDB(401, nil) {
		t.Fatal("expected 401 to fallback")
	}
	if !shouldFallbackToDB(403, nil) {
		t.Fatal("expected 403 to fallback")
	}
	if !shouldFallbackToDB(0, errors.New("dial tcp")) {
		t.Fatal("expected transport error to fallback")
	}
	if shouldFallbackToDB(400, nil) {
		t.Fatal("did not expect 400 to fallback")
	}
}

func TestFormatDBFallbackReasonSuppressesAuthResponseMessage(t *testing.T) {
	got := formatDBFallbackReason(403, "user not found", nil)
	if got != "HTTP returned 403" {
		t.Fatalf("formatDBFallbackReason = %q, want %q", got, "HTTP returned 403")
	}
}

func TestAnnotateRegisterMessageClarifiesDBFallback(t *testing.T) {
	got := annotateRegisterMessage("Success", "HTTP returned 403")
	want := "Success (registered via DB fallback after HTTP returned 403)"
	if got != want {
		t.Fatalf("annotateRegisterMessage = %q, want %q", got, want)
	}
}

func TestBuildParentGUIDChainSQL(t *testing.T) {
	sql := buildParentGUIDChainSQL("0xparent")
	for _, want := range []string{
		`FROM "user" u`,
		`JOIN user_extension ue ON ue.user_guid = u.guid`,
		`u.address = '0xparent'`,
		`COALESCE(u.guid, '')`,
		`COALESCE(ue.l15_parent_guid, '')`,
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("sql missing %q: %s", want, sql)
		}
	}
}

func TestBuildRegisterUserSQL(t *testing.T) {
	req := registerRequest{
		UserName:       "auto_user",
		Address:        "0xabc",
		InvitationCode: "INV123",
		ParentAddress:  "0xparent",
		Email:          "user@example.test",
	}
	var chain [16]string
	chain[0] = "parent-guid"
	chain[1] = "grand-guid"
	sql := buildRegisterUserSQL(req, "user-guid", "ext-guid", chain)
	for _, want := range []string{
		`INSERT INTO "user"`,
		`INSERT INTO user_extension`,
		`'user-guid'`,
		`'ext-guid'`,
		`'0xabc'`,
		`'INV123'`,
		`'parent-guid'`,
		`'grand-guid'`,
		`THEN 'duplicate'`,
		`THEN 'ok'`,
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("sql missing %q: %s", want, sql)
		}
	}
}

func TestDailyQuotaTarget(t *testing.T) {
	now := time.Date(2026, 6, 1, 10, 0, 0, 0, beijingLocation)
	got1, err := dailyQuotaTarget(50, 100, now)
	if err != nil {
		t.Fatalf("dailyQuotaTarget: %v", err)
	}
	got2, err := dailyQuotaTarget(50, 100, now)
	if err != nil {
		t.Fatalf("dailyQuotaTarget second call: %v", err)
	}
	if got1 != got2 {
		t.Fatalf("daily quota should be stable per day: %d vs %d", got1, got2)
	}
	if got1 < 50 || got1 > 100 {
		t.Fatalf("daily quota out of range: %d", got1)
	}
}

func TestCountSuccessfulRegistrationsForDay(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "registered_c_users.csv")
	content := strings.Join([]string{
		"time,index,address,parent_address,http_status,register_code,register_message,guid,error",
		"2026-05-31T23:59:00+08:00,1,0xold,0xparent,200,2000,ok,g1,",
		"2026-06-01T01:00:00+08:00,2,0xnew1,0xparent,200,2000,ok,g2,",
		"2026-06-01T09:00:00+08:00,3,0xnew2,0xparent,200,2000,ok,g3,",
		"2026-06-01T10:00:00+08:00,4,0xbad,0xparent,500,0,fail,,error",
	}, "\n")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write csv: %v", err)
	}

	got := countSuccessfulRegistrationsForDay(path, time.Date(2026, 6, 1, 12, 0, 0, 0, beijingLocation))
	if got != 2 {
		t.Fatalf("countSuccessfulRegistrationsForDay = %d, want 2", got)
	}
}

func TestBuildPsqlEnvKeepsExplicitLocalhost(t *testing.T) {
	cfg := config{
		dbHost:    "localhost",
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
		case item == "PGHOST=localhost":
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

func recoverAddressFromSignature(message, signature string) (string, error) {
	hash := accounts.TextHash([]byte(message))
	signatureBytes, err := hexutil.Decode(signature)
	if err != nil {
		return "", err
	}
	if len(signatureBytes) != 65 {
		return "", strconv.ErrSyntax
	}
	if signatureBytes[64] >= 27 {
		signatureBytes[64] -= 27
	}
	publicKey, err := ethcrypto.SigToPub(hash, signatureBytes)
	if err != nil {
		return "", err
	}
	return strings.ToLower(ethcrypto.PubkeyToAddress(*publicKey).Hex()), nil
}
