# Capacity report, 28 December 2026

Target: **250,000 requests per second**, about 2.4 million Concurrent Users (GLOSSARY.md).

One c7g.medium server sustains **650 requests per second**, about 6,190 Concurrent Users. Servers are the cheap part of the target. The database and the data sent to users are the expensive parts, and live updates are untested.

## Measured

Two runs of about ten minutes each, in ap-southeast-7, with one c7g.medium server and one c7g.xlarge load generator.

| | First run | Second run |
|---|---|---|
| Capacity | 350 requests/s | **650 requests/s** |
| Lowest rate that failed | 375 requests/s | 700 requests/s |
| p95 at Capacity | 13 ms | 30 ms |
| Failed requests | none | none |
| DynamoDB read units per request | 2.93 | 3.15 |
| DynamoDB write units per request | 0.18 | 0.20 |

Full results are in `benchmark/results/2026-12-28T1422Z` and `benchmark/results/2026-12-28T1442Z`.

Two things changed between the runs:

1. **Utilization record.** The server uploaded it to S3 every 30 seconds, and both failures of the first run began at an upload. It is now uploaded once, after the load.
2. **Database connections.** The API kept 10 idle connections, the AWS SDK's default, so a burst opened a new encrypted connection for most calls. It now keeps 512 (`api/internal/config/config.go`, with a test).

In the first run the server went from about 56% processor to 100% and stayed there. In the second it slowed down only near 100%.

Limits of these results:

- Each configuration was run once, so the variation between runs is unknown.
- Both changes were made together, so their separate effects are unknown.
- Only one server was tested. That more servers scale evenly is an assumption.
- Requests were plain HTTP inside one network. HTTPS, a load balancer and live updates were not included.
- The utilization averages in the generated reports include idle seconds before each step, so they read low.

## At 250,000 requests per second

Straight-line estimates from the second run, at Thailand prices retrieved in December 2026, before free tiers, discounts and spare capacity:

| Part | Dollars per hour | Basis |
|---|---|---|
| Servers | 14 | 385 c7g.medium |
| DynamoDB, provisioned | 138 | 790,000 read and 50,000 write units per second, sized exactly |
| DynamoDB, on demand | 479 | The same units |
| Data sent to users | about 700 | About 10,000 GB per hour at $0.072 per GB |

The data figure is calculated, not measured: about 14 KB for a board of 50 tasks, uncompressed. Responses have been compressed since, and an unchanged board is no longer sent: `conditional_board_response.md` now estimates $15 to $45 per hour for data, and $416 for DynamoDB on demand.

Limits that would be reached first:

- The Skipli table caps itself at 5 read and 5 write units per second (`infra/api.tf`), about two requests per second. The Benchmark's table has no such cap.
- The AWS account allows 40,000 read units per second per table. It can be raised on request.

## Recommended changes, in order

1. **Compress responses.** Neither the API nor the infrastructure configures it.
2. **Send a board only when it changed.** The app already keeps an Offline copy, so the server can answer that the copy is current after a small version check. This reduces both the data sent and the database reads.
3. **Cache boards that are opened often**, with DAX or in server memory.

DAX does not fit the present code unchanged. Opening a board is a Query, and DAX does not update cached Query results on a write, so a person could reload and see an old board. Storing a ready-made copy of each board as single items would solve that, at the cost of an extra write per edit. Every write must then go through DAX, and the API must run inside its private network.

## Next tests, without a large bill

On demand is the cheaper billing mode for tests: provisioned capacity is billed by the hour and pays off only after about 17 minutes of full use per hour.

| Test | Question | Database cost |
|---|---|---|
| 1. API with a substitute database that gives fixed answers after a realistic delay | How fast is the API itself? | None |
| 2. 1, 2, then 4 servers on DynamoDB, up to about 5,000 requests/s | Does it scale evenly, also with a few very busy boards? | Under $2 |
| 3. Live updates with many open connections | How many connections does a server hold, and what does an edit to a shared board cost? | To be estimated |
| 4. Optional: one minute at 250,000 requests/s | Does anything fail only at full scale? | About $8, plus load generators and raised AWS limits |

Before test 2, cap the Benchmark's table at 20,000 read and 2,000 write units per second. That keeps the database under about $2.50 for any ten-minute run.
