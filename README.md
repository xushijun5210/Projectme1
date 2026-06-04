# walletone

本项目目前提供三个自动化脚本：一个是自动注册 `yoloarc-services` C 端用户；一个是通过 `yoloarc-admin` 的接口每 30 分钟自动创建一组体育事件，并把正在上架、已过期和创建流水分别写入不同文档；还有一个是随机执行用户交易，并把交易流水单独写入 `user_trades.csv`。注册脚本默认按北京时间每天随机生成 `50` 到 `100` 个成功用户；交易脚本默认按每个事件随机安排 `10` 到 `50` 个不同用户参与。

## 运营视图

本项目提供一个本地看板，可以同时查看用户注册情况和事件创建/上架/过期情况。看板只读取本项目里的 CSV 记录，不会修改业务数据：

- 用户记录：`registered_c_users.csv`
- 事件创建流水：`created_sports_events.csv`
- 正在上架事件：`active_sports_events.csv`
- 已过期事件：`expired_sports_events.csv`
- 交易流水：`user_trades.csv`

事件状态按后台字典统计：主事件 `DRAFT/PUBLISHED/CLOSED`，子事件 `DRAFT/OPEN/LOCKED/ONGOING/GRADING/SETTLED/CANCELED`。如果记录里出现历史脏值 `PENDING`，看板会单独标成脏数据，不算入正常状态。

```bash
make view
```

默认地址是 `http://127.0.0.1:7777`。如果要换端口：

```bash
make view VIEW_ADDR=127.0.0.1:7778
```

## 一键启动

默认一条命令会同时启动用户注册、体育事件创建和本地看板：

```bash
make start
```

现在这条命令还会一起启动随机交易脚本，形成完整闭环。
执行 `make start` 前会先调用 `make stop`，尽量把上一轮残留进程清干净；如果有残留的 `walletone` 本地脚本，也会继续补一次强制清理。

为了尽量避开常见本地服务端口冲突，`make start` 默认使用这组 `7` 开头端口：

- C 端 API：`http://127.0.0.1:7080`
- Admin API：`http://127.0.0.1:7081`
- 看板：`http://127.0.0.1:7777`

如果你的后端仍然跑在别的地址，也可以覆盖：

```bash
make start BASE_URL=http://127.0.0.1:8080 ADMIN_BASE_URL=http://127.0.0.1:8081 VIEW_ADDR=127.0.0.1:7778
```

如果只想启动某一部分，可以用：

```bash
make start-users
make start-events
make start-trades
make view
```

## 自动注册 C 端用户

脚本会调用 `yoloarc-services` 的 `POST /api/v1/user/register` 接口。脚本默认按北京时间每天随机生成一个 `50` 到 `100` 的注册配额，按 `1m` 间隔持续执行到当天配额完成后自动等待下一天。
如果没有手动传 `-parent-address`，它会优先从数据库里随机挑一个流水达到有效用户门槛的用户作为上级；如果当前库里没有这种用户，则回退为随机挑一个已存在、`is_active=true` 的用户。

```bash
make start-users
```

```bash
go run ./scripts/register_c_users.go
```

常用参数：

```bash
go run ./scripts/register_c_users.go \
  -base-url http://127.0.0.1:8080 \
  -parent-address 0xParentAddress \
  -interval 1m \
  -count 0 \
  -output registered_c_users.csv
```

参数说明：

- `-base-url`：`yoloarc-services` C 端 API 地址，默认 `http://127.0.0.1:8080`。
- `-parent-address`：可选，已注册的上级用户地址；不填时会自动从数据库中随机选择一个有效上级。
- `-auto-parent`：默认开启；当 `-parent-address` 为空时，自动从数据库随机挑一个上级。
- `-effective-min-trade-amount`：自动选上级时优先使用的有效用户流水门槛，默认 `300`。
- `-interval`：注册间隔，默认 `1m`。
- `-count`：注册数量，默认 `0` 表示按每日配额一直运行。
- `-daily-min-count`：`count=0` 时每天最少成功注册数，默认 `50`。
- `-daily-max-count`：`count=0` 时每天最多成功注册数，默认 `100`。
- `-output`：CSV 结果日志，默认 `registered_c_users.csv`；设为空字符串会输出到终端。
- `-db-url`：PostgreSQL 连接串；也可以改用 `-db-host/-db-port/-db-name/-db-user/-db-password` 或对应的 `PG*` 环境变量。
- `-db-config`：可选，直接指定 `yoloarc-services-config.local.yaml`；如果不填，脚本会自动尝试在相邻目录里查找这个文件并读取 `master_db`。
- `-dry-run`：只生成请求和日志，不调用接口，适合验证脚本行为。

也可以用环境变量配置：

```bash
YOLOARC_API_BASE_URL=http://127.0.0.1:8080 \
YOLOARC_PARENT_ADDRESS=0xParentAddress \
YOLOARC_REGISTER_INTERVAL=1m \
YOLOARC_DB_URL=postgres://user:pass@127.0.0.1:5432/yoloarc?sslmode=disable \
go run ./scripts/register_c_users.go
```

## 自动创建体育事件

脚本会每 30 分钟创建 1 个体育主事件，主事件会先走到 `PUBLISHED`，子事件会先走到 `OPEN`。它会自动登录 `yoloarc-admin`，创建主事件、绑定投注资产、创建子事件、创建体育 oracle 和选项，然后把事件写入 `created_sports_events.csv` 和 `active_sports_events.csv`。等事件到期后，会自动推进到结算和关闭流程，再归档到 `expired_sports_events.csv`。
如果后端库里还有历史默认值把新子事件建成 `PENDING`，脚本会自动把该子事件修正到 `DRAFT`，再继续流转到 `OPEN`，避免创建流程因为脏状态中断。
归档时只按后台字典里的子事件状态流转；如果活跃事件记录里出现历史 `PENDING`，脚本会跳过并在记录里标记脏状态，不把它当成正常开放事件处理。

```bash
make start-events
```

```bash
go run ./scripts/sports_events
```

常用参数：

```bash
go run ./scripts/sports_events \
  -interval 30m \
  -count 0 \
  -output created_sports_events.csv \
  -active-output active_sports_events.csv \
  -expired-output expired_sports_events.csv
```

- `-interval`：创建间隔，默认 `30m`。
- `-count`：创建数量，默认 `0` 表示一直运行。
- `-admin-base-url`：`yoloarc-admin` 地址，默认 `http://127.0.0.1:8081`。
- `-admin-user` / `-admin-password`：后台登录账号密码，默认 `admin` / `admin123`。
- `-main-status`：主事件状态，默认 `PUBLISHED`。
- `-sub-status`：子事件状态，默认 `OPEN`。
- `-play-type`：子事件玩法，默认 `WIN_LOSE`。
- `-oracle-source`：体育 oracle 来源，默认 `official_epl_api`。
- `-asset-guid`：投注资产 `asset_guid`，默认 `as000001-0000-0000-0000-000000000001`。
- `-output`：事件创建流水。
- `-active-output`：正在上架事件文档。
- `-expired-output`：已过期事件文档。

## 自动用户交易

脚本会从 `registered_c_users.csv` 里随机挑成功用户，从 `active_sports_events.csv` 里随机挑 `main_status=PUBLISHED` 且 `sub_status=OPEN` 的子事件，再随机选一个方向下单。每个子事件默认会随机安排 `10` 到 `50` 个不同用户参与，每笔金额随机 `5` 到 `1000U`，同一个用户在同一个子事件最多 5 单。它会按后台规则写入订单并累加 `user_daily_volume`，然后把结果写入 `user_trades.csv`。

```bash
make start-trades
```

```bash
go run ./scripts/user_trades
```

- `-interval`：交易间隔，默认 `1m`。
- `-count`：交易次数，默认 `0` 表示一直运行。
- `-min-amount`：随机金额下限，默认 `5`。
- `-max-amount`：随机金额上限，默认 `1000`。
- `-max-orders-per-user-sub`：单个用户在单个子事件最多下单次数，默认 `5`。
- `-fee-rate`：手续费率，默认 `0.001`。
- `-dry-run`：只写模拟交易记录，不真正写库。
- `-users-per-event-min`：每个事件最少交易用户数，默认 `10`。
- `-users-per-event-max`：每个事件最多交易用户数，默认 `50`。
- 也可以通过 `TRADE_USERS_PER_EVENT_MIN`、`TRADE_USERS_PER_EVENT_MAX` 传给 `make start-trades`。
- `-users`：用户 CSV，默认 `registered_c_users.csv`。
- `-events`：事件 CSV，默认 `active_sports_events.csv`。
- `-output`：交易流水，默认 `user_trades.csv`。
