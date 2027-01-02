# 1, 2 and 4 servers, 31 December 2026

**800 requests per second on one c7g.medium, 1,600 on two and 3,000 on four**: Capacity grows evenly up to four servers, as far as one run can show. The servers' processors set the limit each time. Run at 565c57d with the workload of that day, in which no browser holds a board yet. The P95 limit was 500 ms, no longer 300. Full results: `benchmark/results/2026-12-31T1358Z`.

| Servers | Capacity | Per server | Lowest rate that failed | p95 at Capacity | Servers' processor at Capacity |
|---|---|---|---|---|---|
| 1 | 800 | 800 | 900 | 91 ms | 95% |
| 2 | 1,600 | 800 | 1,800 | 59 ms | 95% |
| 4 | 3,000 | 750 | 3,200 | 46 ms | 92% |

- **The 750 is not evidence of worse scaling.** At 3,200, so 800 each, one of the four servers reached 100% and fell behind, while the others stayed at 91% to 93%. An overloaded server answers about 820 requests/s, so 800 leaves almost no room, and requests go to the servers in turn, whatever their load. The whole fleet therefore fails with its first full server.
- **Not the table:** no request was throttled. Its busiest minute took about 7,900 read units/s on average. That is below the 12,000 of a new table, so whether the 24,000 paid for were needed is unknown.
- **Not the load generator:** it stayed at or below 10% processor.
- **An overloaded server crashes.** With two servers, one API process restarted at 2,400 requests/s and the other at 2,000, and 11% and 7% of requests failed. Memory was at 97% and 99% of 2 GB just before, so the system probably stopped them for lack of memory; its log was not kept. The 1,500 MB limit that `reduceCollections` set then did not prevent this, as Go may exceed it; it is 1,200 MiB since ("Kept: collect garbage from 1,200 MiB" in `optimization_log.md`). It did not happen at a rate that passed.
- **Units per request:** 2.63 read and 0.19 write, as the laptop's stand-in predicted (2.65 and 0.19).

One laptop core predicts a c7g.medium well for this workload. Measured with `WORKLOAD=small benchmark/compare_revisions.sh 6a8087a 565c57d`:

| | Laptop core, full | c7g.medium, full | Difference |
|---|---|---|---|
| December's API | 581 requests/s | about 633 requests/s | +9% |
| 565c57d | 804 requests/s | about 820 requests/s | +2% |
| Gain | +38% | +30% | |

"Full" is what a server answers when it gets more than it can. Capacity is a little lower. The laptop row for December is 6a8087a, newer than what ran on AWS on 28 December.

Limits: each count was measured once, and only at steps of 50 to 100 requests/s per server. The processor figures at low rates are unreliable: servers with equal load showed 7% and 46%.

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
