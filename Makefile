GO ?= go
REGISTER_SCRIPT := ./scripts/register_c_users.go
SPORTS_EVENTS_SCRIPT := ./scripts/sports_events
TRADES_SCRIPT := ./scripts/user_trades
VIEW_SCRIPT := ./scripts/view
EVENT_TYPE ?= SPORTS
BASE_URL ?= http://127.0.0.1:7080
ADMIN_BASE_URL ?= http://127.0.0.1:7081
VIEW_ADDR ?= 127.0.0.1:7777

ARGS :=
ifdef COUNT
ARGS += -count $(COUNT)
endif
ifdef PARENT
ARGS += -parent-address $(PARENT)
endif
ifdef AUTO_PARENT
ARGS += -auto-parent $(AUTO_PARENT)
endif
ifdef BASE_URL
ARGS += -base-url $(BASE_URL)
endif
ifdef INTERVAL
ARGS += -interval $(INTERVAL)
endif
ifdef OUTPUT
ARGS += -output $(OUTPUT)
endif
ifdef DB_PASSWORD
ARGS += -db-password $(DB_PASSWORD)
endif
ifdef DRY_RUN
ARGS += -dry-run
endif

EVENT_ARGS :=
EVENT_ARGS += -event-type $(EVENT_TYPE)
ifdef ADMIN_BASE_URL
EVENT_ARGS += -admin-base-url $(ADMIN_BASE_URL)
endif
ifdef EVENT_COUNT
EVENT_ARGS += -count $(EVENT_COUNT)
endif
ifdef EVENT_INTERVAL
EVENT_ARGS += -interval $(EVENT_INTERVAL)
endif
ifdef EVENT_OUTPUT
EVENT_ARGS += -output $(EVENT_OUTPUT)
endif
ifdef EVENT_MAIN_STATUS
EVENT_ARGS += -main-status $(EVENT_MAIN_STATUS)
endif
ifdef EVENT_SUB_STATUS
EVENT_ARGS += -sub-status $(EVENT_SUB_STATUS)
endif
ifdef EVENT_DB_PASSWORD
EVENT_ARGS += -db-password $(EVENT_DB_PASSWORD)
endif

TRADE_ARGS :=
ifdef TRADE_COUNT
TRADE_ARGS += -count $(TRADE_COUNT)
endif
ifdef TRADE_INTERVAL
TRADE_ARGS += -interval $(TRADE_INTERVAL)
endif
ifdef TRADE_OUTPUT
TRADE_ARGS += -output $(TRADE_OUTPUT)
endif
ifdef TRADE_MIN_AMOUNT
TRADE_ARGS += -min-amount $(TRADE_MIN_AMOUNT)
endif
ifdef TRADE_MAX_AMOUNT
TRADE_ARGS += -max-amount $(TRADE_MAX_AMOUNT)
endif
ifdef TRADE_MAX_ORDERS_PER_USER_SUB
TRADE_ARGS += -max-orders-per-user-sub $(TRADE_MAX_ORDERS_PER_USER_SUB)
endif
ifdef TRADE_DRY_RUN
TRADE_ARGS += -dry-run
endif
ifdef TRADE_USERS_PER_EVENT_MIN
TRADE_ARGS += -users-per-event-min $(TRADE_USERS_PER_EVENT_MIN)
endif
ifdef TRADE_USERS_PER_EVENT_MAX
TRADE_ARGS += -users-per-event-max $(TRADE_USERS_PER_EVENT_MAX)
endif
ifdef TRADE_DB_PASSWORD
TRADE_ARGS += -db-password $(TRADE_DB_PASSWORD)
endif

DB_CONFIG ?= ../yoloarc-services/yoloarc-services-config.local.yaml
ifneq ($(wildcard $(DB_CONFIG)),)
DB_CONFIG_ARGS := -db-config $(DB_CONFIG)
ARGS += $(DB_CONFIG_ARGS)
EVENT_ARGS += $(DB_CONFIG_ARGS)
TRADE_ARGS += $(DB_CONFIG_ARGS)
endif

VIEW_ARGS :=
ifdef VIEW_ADDR
VIEW_ARGS += -addr $(VIEW_ADDR)
endif
ifdef VIEW_LATEST
VIEW_ARGS += -latest $(VIEW_LATEST)
endif

PID_DIR := .walletone
BIN_DIR := .walletone-bin
USERS_PID := $(PID_DIR)/users.pid
EVENTS_PID := $(PID_DIR)/events.pid
TRADES_PID := $(PID_DIR)/trades.pid
VIEW_PID := $(PID_DIR)/view.pid
REGISTER_BIN := $(BIN_DIR)/register_c_users
EVENTS_BIN := $(BIN_DIR)/sports_events
TRADES_BIN := $(BIN_DIR)/user_trades
VIEW_BIN := $(BIN_DIR)/view

.PHONY: start start-all start-users start-events start-trades view stop restart test

start: start-all

start-all:
	@$(MAKE) stop >/dev/null 2>&1 || true
	@mkdir -p $(PID_DIR) $(BIN_DIR)
	@$(GO) build -o $(REGISTER_BIN) $(REGISTER_SCRIPT)
	@$(GO) build -o $(EVENTS_BIN) $(SPORTS_EVENTS_SCRIPT)
	@$(GO) build -o $(TRADES_BIN) $(TRADES_SCRIPT)
	@$(GO) build -o $(VIEW_BIN) $(VIEW_SCRIPT)
	@set -e; \
	echo "starting register users, sports events, trades, and view..."; \
	echo "c-end api: $(BASE_URL)"; \
	echo "admin api: $(ADMIN_BASE_URL)"; \
	echo "register users default daily quota: 50-100 successful registrations"; \
	echo "trade default target: 10-50 unique users per active event"; \
	$(REGISTER_BIN) $(ARGS) & users_pid=$$!; echo $$users_pid > $(USERS_PID); \
	$(EVENTS_BIN) $(EVENT_ARGS) & events_pid=$$!; echo $$events_pid > $(EVENTS_PID); \
	$(TRADES_BIN) $(TRADE_ARGS) & trades_pid=$$!; echo $$trades_pid > $(TRADES_PID); \
	$(VIEW_BIN) $(VIEW_ARGS) & view_pid=$$!; echo $$view_pid > $(VIEW_PID); \
	trap 'kill $$users_pid $$events_pid $$trades_pid $$view_pid 2>/dev/null || true; wait $$users_pid $$events_pid $$trades_pid $$view_pid 2>/dev/null || true; $(MAKE) stop >/dev/null 2>&1 || true' INT TERM EXIT; \
	echo "users pid=$$users_pid, events pid=$$events_pid, trades pid=$$trades_pid, view pid=$$view_pid"; \
	echo "view: http://$(VIEW_ADDR)"; \
	while true; do \
		if ! kill -0 $$users_pid 2>/dev/null; then wait $$users_pid; exit $$?; fi; \
		if ! kill -0 $$events_pid 2>/dev/null; then wait $$events_pid; exit $$?; fi; \
		if ! kill -0 $$trades_pid 2>/dev/null; then wait $$trades_pid; exit $$?; fi; \
		if ! kill -0 $$view_pid 2>/dev/null; then wait $$view_pid; exit $$?; fi; \
		sleep 2; \
	done

stop:
	@set -e; \
	pids=""; \
	self=$$$$; \
	if [ -d "$(PID_DIR)" ]; then \
		for pidfile in $(USERS_PID) $(EVENTS_PID) $(TRADES_PID) $(VIEW_PID); do \
			if [ -f "$$pidfile" ]; then \
				pid=$$(cat "$$pidfile" 2>/dev/null || true); \
				if [ -n "$$pid" ]; then pids="$$pids $$pid"; fi; \
				rm -f "$$pidfile"; \
			fi; \
		done; \
		rmdir $(PID_DIR) 2>/dev/null || true; \
	fi; \
	for pattern in "walletone-bin/register_c_users" "walletone-bin/sports_events" "walletone-bin/user_trades" "walletone-bin/view"; do \
		found=$$(ps -ax -o pid= -o command= | awk -v self="$$self" -v pat="$$pattern" '$$1 != self && index($$0, pat) {print $$1}'); \
		if [ -n "$$found" ]; then pids="$$pids $$found"; fi; \
	done; \
	pids=$$(printf '%s\n' $$pids | tr ' ' '\n' | awk 'NF && !seen[$$1]++'); \
	if [ -n "$$pids" ]; then \
		kill $$pids 2>/dev/null || true; \
		sleep 1; \
		still=""; \
		for pid in $$pids; do \
			if kill -0 $$pid 2>/dev/null; then still="$$still $$pid"; fi; \
		done; \
		if [ -n "$$still" ]; then kill -9 $$still 2>/dev/null || true; fi; \
	fi

restart: stop start

start-users:
	$(GO) run $(REGISTER_SCRIPT) $(ARGS)

start-events:
	$(GO) run $(SPORTS_EVENTS_SCRIPT) $(EVENT_ARGS)

start-trades:
	$(GO) run $(TRADES_SCRIPT) $(TRADE_ARGS)

view:
	$(GO) run $(VIEW_SCRIPT) $(VIEW_ARGS)

test:
	$(GO) test ./...
