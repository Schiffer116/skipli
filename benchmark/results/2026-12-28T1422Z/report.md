# Benchmark of one c7g.medium

Commit 91c5f28, ap-southeast-7. Load from one c7g.xlarge in the same availability zone.

## Capacity

**350 requests per second, about 3333 Concurrent Users** (median of 350).

## Cost of a million requests

| | US dollars |
|---|---|
| Server, fully used | 0.0281 |
| Server, at 10% of Capacity | 0.2810 |
| DynamoDB, on either deployment | 0.4945 |
| Lambda and API Gateway, **estimated** | 1.5795 |

The Lambda figure is not measured here: it assumes the average of 46 ms per call in Development over the last 60 days, live updates included. By that estimate the server is cheaper above 6.2 requests per second on average.

Prices are on-demand, retrieved 2026-12-21, without the free tier, disk, public address or data transfer.

## Steps

| Run | Requests/s | p50 ms | p95 ms | p99 ms | Failed | Unsent | Server processor | Server memory | Load generator processor | Result |
|---|---|---|---|---|---|---|---|---|---|---|
| 1 | 200 | 5 | 7 | 12 | 0.00% | 0 | 25% | 15% | 3% | pass |
| 1 | 400 | 837 | 1463 | 1666 | 0.00% | 2209 | 57% | 17% | 3% | fail |
| 1 | 300 | 6 | 8 | 17 | 0.00% | 0 | 23% | 17% | 1% | pass |
| 1 | 350 | 6 | 13 | 120 | 0.00% | 0 | 36% | 16% | 2% | pass |
| 1 | 375 | 866 | 1345 | 1584 | 0.00% | 1359 | 56% | 18% | 2% | fail |

A step passes with at most 1% of requests failed, at most 1% unsent, p95 under 300 ms and p99 under 1 second. Requests go over plain HTTP inside the network, so the cost of HTTPS is not included, and live updates are not exercised.
