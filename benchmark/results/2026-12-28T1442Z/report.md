# Benchmark of one c7g.medium

Commit 180ea08-dirty, ap-southeast-7. Load from one c7g.xlarge in the same availability zone.

## Capacity

**650 requests per second, about 6190 Concurrent Users** (median of 650).

## Cost of a million requests

| | US dollars |
|---|---|
| Server, fully used | 0.0151 |
| Server, at 10% of Capacity | 0.1513 |
| DynamoDB, on either deployment | 0.5324 |
| Lambda and API Gateway, **estimated** | 1.5794 |

The Lambda figure is not measured here: it assumes the average of 46 ms per call in Development over the last 60 days, live updates included. By that estimate the server is cheaper above 6.2 requests per second on average.

Prices are on-demand, retrieved 2026-12-21, without the free tier, disk, public address or data transfer.

## Steps

| Run | Requests/s | p50 ms | p95 ms | p99 ms | Failed | Unsent | Server processor | Server memory | Load generator processor | Result |
|---|---|---|---|---|---|---|---|---|---|---|
| 1 | 200 | 5 | 7 | 11 | 0.00% | 0 | 18% | 15% | 0% | pass |
| 1 | 400 | 6 | 9 | 11 | 0.00% | 0 | 41% | 15% | 1% | pass |
| 1 | 800 | 1276 | 1360 | 1656 | 0.00% | 9879 | 70% | 22% | 2% | fail |
| 1 | 600 | 10 | 23 | 28 | 0.00% | 0 | 61% | 20% | 2% | pass |
| 1 | 700 | 1126 | 1184 | 1404 | 0.00% | 4114 | 67% | 22% | 2% | fail |
| 1 | 650 | 13 | 30 | 92 | 0.00% | 0 | 62% | 20% | 3% | pass |

A step passes with at most 1% of requests failed, at most 1% unsent, p95 under 300 ms and p99 under 1 second. Requests go over plain HTTP inside the network, so the cost of HTTPS is not included, and live updates are not exercised.
