# Alert engine

Traders set rules on live prices, indicators, company data and press releases. One Go program checks those rules, saves alerts and serves the trading page.

[Trading page](https://alert-engine-production-c4e46412.up.railway.app/?user=demo) · [OpenAPI](https://alert-engine-production-c4e46412.up.railway.app/openapi.json) · [Rule catalog](https://alert-engine-production-c4e46412.up.railway.app/catalog) · [Status](https://alert-engine-production-c4e46412.up.railway.app/status)

## Run it

```bash
export TD_KEY=...          # your Twelve Data key
go run . serve             # Go 1.27; http://localhost:8080/?user=demo, data in data/alerts.db
```

`PORT` and `DATA_FILE` change the port and the data file. Without a key the engine still runs on `POST /eval/ticks`. With Docker:

```bash
docker build -t alert-engine .
docker run --rm -p 8080:8080 -e TD_KEY -v alert-data:/data alert-engine
```

The image starts `alert-engine keep`, a small parent process that starts `serve` again whenever it dies, so `kill -9` inside the container is safe.

```bash
go test ./... && go vet ./...            # GitHub also runs go test -race, golangci-lint and the page's tests
node --test app/page/static/rules.test.js
```

Run the public checks from the [organisers' repository](https://github.com/twelvedata/hackathon-backend) with `TD_KEY` set on the server.

```bash
python evals/run_evals.py --cases evals/public_cases.json --url http://localhost:8080 --save-state state.json
# Force-stop the server and restart it on the same data file before continuing.
python evals/run_evals.py --cases evals/public_cases.json --url http://localhost:8080 --after-restart state.json
```

## Levels

All nine are built.

| Level | How it was checked, 12 Dec |
|---|---|
| 1 · Daily data | The public script on the public link: 13 of 13. Of 200 random rules on five other symbols 199 equal a separate calculation from the API's values; the limit of the last one is a value that the API itself rounds differently from call to call. `app/daily/*_test.go` |
| 2 · Stream | The public script on the public link: 9 of 9. `app/market/twelvedata/feed_test.go` (loss of the connection, refused symbols) |
| 3 · Restart | The public script after a forced kill: 3 of 3. `checks/reference.py` stopped half way by a kill: nothing missing, nothing twice |
| 4 · Indicators on the stream | `checks/reference.py`: 120 random rules, 4,000 ticks: 3,737 of 3,737 alerts, 8,712 values without a difference. The six formulas against the API's own values on AAPL, TSLA, BTC/USD and ETH/USD: equal to about 10 decimals |
| 5 · Scale | `checks/flood.py`, see [Measured](#measured) |
| 6 · Fundamentals | The public script on the public link: 3 of 3. `app/rule/rule_test.go` (paths), `app/daily/service_test.go` |
| 7 · Thousands of instruments | A made-up Twelve Data that counts credits: 900 daily rules of 300 users on 3,000 symbols gave 18,856 of 18,856 alerts. 52 calls for prices and RSI, 840 for company numbers, at most 500 in a minute, none in the rest of a minute with a `429`. `app/daily/worker_test.go`, `TestRateLimit` |
| 8 · News and earnings | A made-up news service with a kill in between: each item fires once for each rule. `app/news/*_test.go`, `app/engine/events_test.go` |
| 9 · Page | [Open it](https://alert-engine-production-c4e46412.up.railway.app/?user=demo). `app/page/static/rules.test.js` |

### Checks from outside

`checks/reference.py` makes random rules and ticks, works out by itself when each rule must fire, and compares. It shares no code with the engine. `checks/flood.py` sends load on a fixed clock and counts every alert. Both need only Python 3.10 or newer and a running engine:

```bash
python checks/reference.py --seed 2 --out half.json      # then kill and restart the engine
python checks/reference.py --seed 2 --resume half.json
python checks/flood.py --users 500 --rules 10000 --rate 2000 --clean
```

## Follow one rule

With a key set, create this rule once. The first positive BTC/USD tick fires it. Wait for a tick before reading the alerts.

```bash
user=http://localhost:8080/users/demo
rule='{"name":"BTC feed check","symbols":["BTC/USD"],"condition":{"left":{"price":{}},"op":"gt","right":{"value":0}}}'
curl -fsS -H 'Content-Type: application/json' -d "$rule" "$user/rules"
curl -fsS "$user/alerts?since=1970-01-01T00:00:00Z"
curl -fsS -H 'Content-Type: application/json' -d "$rule" "$user/backtest?days=30"
```

The backtest checks 30 daily closes with its own state. It returns no alerts if the price was positive before the window and stayed positive throughout.

## How it works

```mermaid
flowchart LR
  F[WebSocket] --> Q[One queue]
  T["POST /eval/ticks"] --> Q
  B[Shared REST budget] --> H[Live history]
  B --> D[Daily worker]
  B --> N[News worker]
  H & D & N --> Q
  Q --> W[One writer] --> S[(One bbolt transaction per changed batch)] --> A[Saved alerts]
```

| Package | Job |
|---|---|
| `cmd` | Wire up `serve` and supervise it with `keep`. |
| `app/rule` | Parse, validate and store rule trees. |
| `app/engine` | Check conditions and decide when to fire. |
| `app/alert` | Save and list each trader's alerts. |
| `app/market` | Define ticks, candles and intervals. |
| `app/market/twelvedata` | Stream prices and share the REST budget. |
| `app/live` | Deliver feed ticks and requested history to the engine. |
| `app/indicator` | Describe indicator settings and update live calculations. |
| `app/daily` | Check daily closes and run backtests. |
| `app/news` | Share press release polls and deliver changes. |
| `app/eval` | Accept test ticks. |
| `app/page` | Serve the trading page from the binary. |
| `app/symbols` | Find instruments by name or ticker. |
| `app/describe` | Serve the catalog and OpenAPI document. |
| `app/status` | Report rule state, feed health and engine speed. |
| `platform/store` | Open the data file. |
| `platform/web` | Set HTTP middleware order and format errors. |

### Which rules see a tick?

A map links each symbol to its active rules. A tick checks only those rules. They share the previous and current values. Each indicator runs once per symbol, interval and settings, even when rules read different lines.
A local scan of 10,000 rules on one symbol took 0.14 ms before storage. We kept the scan because a price index would also have to track the move back below each threshold.

### Why does an alert fire only once?

For each rule and symbol, the engine remembers whether it has seen a tick, whether the whole condition held and its firing count.
A plain comparison can fire on the first tick. A crossing needs two observations. For `price > 100`, prices `99, 101, 102, 98, 103` fire at `101` and `103`.
A failed data read or pending history leaves the decision unchanged. An absent field or unready indicator makes its comparison false.

One writer drains up to 1,024 commands from a queue of 4,096. It saves every alert and each changed rule's final state in one bbolt transaction.
Only committed alerts are visible. `/eval/ticks` waits for the save. A failed save stops the writer.
A `kill -9` before the save leaves the previous state. During the save, the alert and state survive together or neither does. After commit, both survive even if the HTTP reply was lost.
A restart restores state before opening the port. Uncommitted live ticks can be lost because the feed has no replay.

For press releases use `{"left":{"news":{}},"op":"gt","right":{"value":0}}`. Items from before the rule are only remembered; each newer one fires once. The ids of the last 50 items per rule and symbol are saved in the same transaction as the alert. Items are told apart by id, because two can share a timestamp.

### How credits are spent

The REST client budgets 600 of the key's 610 credits per minute. Daily work and news leave 100 credits and two of eight request slots for urgent work such as live history.
A `429` pauses new calls across both queues until the next minute plus up to half a second. The client then retries.
The daily worker fetches each matching series once and caches it by symbol, endpoint and query. A one-credit batch fits up to 120 symbols, with a limit of 36,000 rows.
With an empty cache and full batches, 3,000 symbols need 25 calls for `time_series` dates and 25 for one daily indicator. **Total cost is 50 credits.**
Company data costs one call per endpoint and symbol and stays cached for 20 hours. News costs one call per symbol, shared by all its readers.

### Candles and reconnects

The first tick in a later interval closes the previous candle. The engine updates SMA, EMA, RSI, MACD, Bollinger Bands and ROC before checking that tick. Open candles stay out of the calculations.
EMA, RSI and MACD target at least 250 closed candles. The worker allows for the open candle and rounds requests up to 300, 1,000, 2,500 or 5,000 rows.
Prices in the same minute keep their arrival order. A price for an earlier minute corrects the close of that minute's candle and the indicators on it. It is not a new price, so no rule is checked on it and it never makes a crossing by itself.
The live feed leaves out some prices that the API's own candles hold, so our closes of forex minutes can be a pip off and RSI, MACD and ROC drift. A new rule on an indicator that already runs therefore reads history again, at most once a minute, and begins with the API's exact values. The API shows a minute about half a minute after its end; until then the last close is ours. Older rules go on meanwhile, and the reading by itself makes nothing cross.
After a reconnect the engine asks for fresh history, which takes about a second. Price rules go on meanwhile. A rule on an indicator waits, and its first check afterwards compares with its last check before, so a price that crossed in between still gives its one alert. Only a crossing that came and went within that second is not seen.
`EVAL:` symbols build and persist their own candles. Out-of-order test ticks reject the whole request. Equal times retain input order.

### Rule choices

- Price alone runs live. Backtests use daily closes. Intraday indicators in a backtest or mixed with `1day`, `field` or `news` return `400` with a reason.
- `output` selects a line such as `macd_signal`. The default is the first line, e.g. `macd` or `upper_band`.
- ETF earnings count as missing even if the provider returns rows. For stocks, `earnings.earnings.0.surprise_prc` reads the latest report.
- Live `triggered_at` uses arrival time. Eval alerts use the supplied timestamp. `detected_at` records the decision before the save.
- The engine accepts rules beyond this key's 500 live symbols. Check `/status` for waiting subscriptions.

### Known limits

- One engine process uses one local file on one machine. Empty intervals create no candle and trigger no history fetch. Feed closes can differ from REST closes.
- `obv`, `ad` and `stochrsi` can vary with the requested row count. Future rows in `ichimoku` can leave gaps beyond about 14 days in the default 40-row request.
- A `field` uses today's value on both candles. Two fields, or a field and a constant, cannot cross.
- News reads the latest ten items per poll, at most 100 symbol polls per minute. With more symbols each one is read less often.

## Where to extend it

| Addition | Edit |
|---|---|
| Operand | Define its parser, schema, key and `Follow` or `Load` in `app/rule/operand_<name>.go`. Add one entry to `operandKinds` at `app/rule/operand.go:82`. |
| Operator | Add a comparison to `operators` at `app/rule/operator.go:18`. |
| Indicator | Add a daily spec to `app/indicator/catalog.json:1`. For live use, register its calculation and warm-up in `app/indicator/live.go:19`. |
| Intraday interval | Add its name and duration to `intraday` at `app/market/market.go:62`. |
| Company endpoint | Append its path to `fieldEndpoints` at `app/rule/operand_field.go:72`. |
| Market provider | Implement `engine.Market` (`app/engine/engine.go:21`), `daily.Provider` (`app/daily/data.go:21`) and `news.Provider` (`app/news/reader.go:15`). Adapt the provider types, feed and history at `app/live/worker.go:24–39,67`. Wire clients, status and search in `cmd/serve.go:90–100,111–113`. |

## Measured

`checks/flood.py`: rules on prices, ticks on a fixed clock through `POST /eval/ticks`, which takes the same way through the engine as the live feed.

| | One PC | The public link (small Railway container) |
|---|---|---|
| Users, rules, symbols | 500, 10,000, 200 | 300, 3,000, 150 |
| Ticks a second | 2,000 | 2,000 |
| Alerts expected, missing, extra, repeated | 11,989, 0, 0, 0 | 4,998, 0, 0, 0 |
| From sending to saved: half, 99%, worst | 21 ms, 78 ms, 111 ms | 0.57 s, 1.4 s, 1.4 s, with one second of ticks in each request and the network from India in it |
| Back after a restart | 0.5 s | 1.4 s |

On the live feed the public link has half of the prices checked and their alerts saved within 5 ms of their arrival, and 99% within 100 ms (`speed` in [/status](https://alert-engine-production-c4e46412.up.railway.app/status) shows it now).
