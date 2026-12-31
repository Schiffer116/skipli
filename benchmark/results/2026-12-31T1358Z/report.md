# Benchmark of 1, 2, 4 c7g.medium servers

Commit 565c57d, ap-southeast-7. The servers are On-Demand. Load from one c7g.2xlarge in the same availability zone, which sends the requests to the servers in turn: there is no load balancer, so its delay and cost are not included.

## Capacity

| Servers | Requests/s | Requests/s per server | Per server, compared with 1 server | Concurrent Users | Each run |
|---|---|---|---|---|---|
| 1 | **800** | 800 | 100% | 7619 | 800 |
| 2 | **1600** | 800 | 100% | 15238 | 1600 |
| 4 | **3000** | 750 | 94% | 28571 | 3000 |

At 100% Capacity grows evenly with the number of servers. With more than one run, the Capacity is their median.

## Cost of a million requests

| | US dollars |
|---|---|
| 4 servers at 3000 requests/s | 0.0131 |
| 4 servers at a tenth of that | 0.1311 |
| DynamoDB, on either deployment | 0.4591 |
| Lambda and API Gateway, **estimated** | 1.5880 |

The Lambda figure is not measured here: it assumes the average of 47 ms per call in Development over the last 60 days, live updates included. By that estimate one server is cheaper above 6.2 requests per second on average.

Prices are On-Demand, for Spot servers too, retrieved 2026-12-30, without the free tier, disk, public address, data transfer or a load balancer.

## Steps

| Servers | Run | Requests/s | p50 ms | p95 ms | p99 ms | Failed | Unsent | Boards unchanged | Received per request | Servers' processor | Load generator processor | Result |
|---|---|---|---|---|---|---|---|---|---|---|---|---|
| 1 | 1 | 200 | 5 | 7 | 9 | 0.00% | 0 | - | - | 39% | 0% | pass |
| 1 | 1 | 400 | 5 | 8 | 12 | 0.00% | 0 | - | - | 39% | 1% | pass |
| 1 | 1 | 800 | 10 | 91 | 196 | 0.00% | 0 | - | - | 95% | 2% | pass |
| 1 | 1 | 1600 | 1875 | 2520 | 3079 | 0.00% | 46714 | - | - | 99% | 2% | fail |
| 1 | 1 | 1200 | 1399 | 1898 | 2306 | 0.00% | 22368 | - | - | 100% | 3% | fail |
| 1 | 1 | 1000 | 1154 | 1580 | 1911 | 0.00% | 10429 | - | - | 100% | 2% | fail |
| 1 | 1 | 900 | 1008 | 1427 | 1791 | 0.00% | 4690 | - | - | 100% | 3% | fail |
| 2 | 1 | 400 | 4 | 7 | 10 | 0.00% | 0 | - | - | 21% (16-26%) | 2% | pass |
| 2 | 1 | 800 | 5 | 9 | 16 | 0.00% | 0 | - | - | 58% (58-59%) | 2% | pass |
| 2 | 1 | 1600 | 11 | 59 | 166 | 0.00% | 0 | - | - | 95% (95-96%) | 3% | pass |
| 2 | 1 | 3200 | 1879 | 4391 | 4751 | 0.00% | 95376 | - | - | 100% (100-100%) | 5% | fail |
| 2 | 1 | 2400 | 1306 | 5270 | 10001 | 10.81% | 65323 | - | - | 89% (81-98%) | 8% | fail |
| 2 | 1 | 2000 | 830 | 5093 | 10001 | 7.12% | 44080 | - | - | 88% (77-100%) | 6% | fail |
| 2 | 1 | 1800 | 677 | 2123 | 2350 | 0.00% | 9895 | - | - | 100% (100-100%) | 5% | fail |
| 4 | 1 | 800 | 4 | 7 | 10 | 0.00% | 0 | - | - | 21% (7-46%) | 3% | pass |
| 4 | 1 | 1600 | 5 | 10 | 18 | 0.00% | 0 | - | - | 54% (46-63%) | 5% | pass |
| 4 | 1 | 3200 | 22 | 3942 | 5146 | 0.00% | 7737 | - | - | 94% (91-100%) | 10% | fail |
| 4 | 1 | 2400 | 5 | 28 | 43 | 0.00% | 0 | - | - | 77% (74-80%) | 5% | pass |
| 4 | 1 | 2800 | 6 | 34 | 51 | 0.00% | 0 | - | - | 87% (86-90%) | 7% | pass |
| 4 | 1 | 3000 | 7 | 46 | 125 | 0.00% | 0 | - | - | 92% (90-95%) | 10% | pass |

A step passes with at most 1% of requests failed, at most 1% unsent, p95 under 500 ms and p99 under 1 second. Requests go over plain HTTP inside the network, so the cost of HTTPS is not included, and live updates are not exercised.

## Utilization per server

In the highest step that passed and the lowest that failed, for each number of servers.

| Servers | Requests/s | Result | Server | Processor, mean | Processor, highest | Memory | Goroutines, mean | Goroutines, highest |
|---|---|---|---|---|---|---|---|---|
| 1 | 800 | pass | 1 | 95% | 97% | 28% | 1148 | 1161 |
| 1 | 900 | fail | 1 | 100% | 100% | 73% | 3451 | 3612 |
| 2 | 1600 | pass | 1 | 96% | 99% | 34% | 1303 | 1315 |
| 2 | 1600 | pass | 2 | 95% | 96% | 27% | 1256 | 1272 |
| 2 | 1800 | fail | 1 | 100% | 100% | 57% | 2986 | 3059 |
| 2 | 1800 | fail | 2 | 100% | 100% | 86% | 5270 | 5471 |
| 4 | 3000 | pass | 1 | 92% | 93% | 32% | 1217 | 1242 |
| 4 | 3000 | pass | 2 | 92% | 93% | 30% | 1152 | 1165 |
| 4 | 3000 | pass | 3 | 90% | 91% | 29% | 1125 | 1144 |
| 4 | 3000 | pass | 4 | 95% | 98% | 35% | 1278 | 1303 |
| 4 | 3200 | fail | 1 | 92% | 95% | 43% | 3339 | 3381 |
| 4 | 3200 | fail | 2 | 93% | 96% | 44% | 3515 | 3543 |
| 4 | 3200 | fail | 3 | 91% | 94% | 43% | 3904 | 3936 |
| 4 | 3200 | fail | 4 | 100% | 100% | 91% | 9296 | 9375 |

## Top functions

From the profiles of the last 20 seconds of each step, of all its servers together. The files are `profiles/<step>/server-<number>-<kind>.pprof` beside this report; open one with `go tool pprof -http=: <file>`.

### 1 server at 200 requests/s, run 1: pass

`step-01-servers-1-rate-200`

Processor time, by the function itself:

```
      flat  flat%   sum%        cum   cum%
     280ms  6.21%  6.21%      280ms  6.21%  github.com/aws/smithy-go/io.(*RingBuffer).Write
     210ms  4.66% 10.86%      210ms  4.66%  internal/runtime/syscall/linux.Syscall6
     190ms  4.21% 15.08%      690ms 15.30%  encoding/json.(*Decoder).readValue
     180ms  3.99% 19.07%      210ms  4.66%  runtime.(*mspan).writeHeapBitsSmall
     140ms  3.10% 22.17%      160ms  3.55%  encoding/json.unquoteBytes
     140ms  3.10% 25.28%      150ms  3.33%  internal/runtime/maps.(*Iter).Next
     120ms  2.66% 27.94%      120ms  2.66%  runtime.nextFreeFast (inline)
     110ms  2.44% 30.38%      140ms  3.10%  encoding/json.(*decodeState).rescanLiteral
     100ms  2.22% 32.59%      150ms  3.33%  internal/runtime/maps.(*Map).getWithoutKeySmallFastStr
     100ms  2.22% 34.81%      490ms 10.86%  runtime.mapassign_faststr
```

Processor time, with the functions it calls:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%      1.94s 43.02%  encoding/json.(*Decoder).Decode
     0.01s  0.22%  0.22%      1.25s 27.72%  encoding/json.(*decodeState).arrayInterface
         0     0%  0.22%      1.25s 27.72%  encoding/json.(*decodeState).object
     0.07s  1.55%  1.77%      1.25s 27.72%  encoding/json.(*decodeState).objectInterface
         0     0%  1.77%      1.25s 27.72%  encoding/json.(*decodeState).unmarshal
         0     0%  1.77%      1.25s 27.72%  encoding/json.(*decodeState).value
     0.05s  1.11%  2.88%      1.25s 27.72%  encoding/json.(*decodeState).valueInterface
         0     0%  2.88%      1.19s 26.39%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
     0.03s  0.67%  3.55%      1.16s 25.72%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
     0.03s  0.67%  4.21%      0.89s 19.73%  runtime.mallocgc
     0.08s  1.77%  5.99%      0.74s 16.41%  runtime.mallocgcSmallScanNoHeader
         0     0%  5.99%      0.72s 15.96%  github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue.UnmarshalMap
     0.19s  4.21% 10.20%      0.69s 15.30%  encoding/json.(*Decoder).readValue
         0     0% 10.20%      0.69s 15.30%  github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue.(*Decoder).Decode
     0.01s  0.22% 10.42%      0.67s 14.86%  github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue.(*Decoder).decode
```

Heap allocated since the server started:

```
      flat  flat%   sum%        cum   cum%
 3004.73MB 31.91% 31.91%  3595.78MB 38.18%  encoding/json.(*decodeState).objectInterface
 1165.06MB 12.37% 44.28%  1165.56MB 12.38%  encoding/json.(*Decoder).refill
  612.12MB  6.50% 50.78%  7529.87MB 79.96%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
  488.59MB  5.19% 55.97%   683.59MB  7.26%  github.com/aws/aws-sdk-go-v2/service/dynamodb.awsAwsjson10_deserializeDocumentAttributeMap
  406.03MB  4.31% 60.28%   406.03MB  4.31%  encoding/json.unquote (inline)
```

Waiting for mutexes:

```
      flat  flat%   sum%        cum   cum%
    2.77ms   100%   100%     2.77ms   100%  runtime.unlock (inline)
         0     0%   100%     2.77ms   100%  runtime.gcBgMarkWorker
         0     0%   100%     2.77ms   100%  runtime.gcMarkDone
         0     0%   100%     2.77ms   100%  runtime.gcMarkTermination
         0     0%   100%     2.77ms   100%  runtime.gcMarkTermination.func3
```

Blocked while answering requests:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%     10.94s  6.28%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
         0     0%     0%     10.94s  6.28%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
     6.91s  3.96%  3.96%      6.91s  3.96%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).Query
         0     0%  3.96%      6.91s  3.96%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*QueryPaginator).NextPage
     4.55s  2.61%  6.57%      4.55s  2.61%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).BatchGetItem
```

### 1 server at 400 requests/s, run 1: pass

`step-02-servers-1-rate-400`

Processor time, by the function itself:

```
      flat  flat%   sum%        cum   cum%
     360ms  7.10%  7.10%      360ms  7.10%  internal/runtime/syscall/linux.Syscall6
     180ms  3.55% 10.65%      180ms  3.55%  addMulVVWx
     180ms  3.55% 14.20%      180ms  3.55%  github.com/aws/smithy-go/io.(*RingBuffer).Write
     120ms  2.37% 16.57%      120ms  2.37%  compress/flate.(*huffmanEncoder).bitCounts
     110ms  2.17% 18.74%      470ms  9.27%  runtime.mallocgcSmallScanNoHeader
     110ms  2.17% 20.91%      110ms  2.17%  runtime.nextFreeFast (inline)
     100ms  1.97% 22.88%      340ms  6.71%  encoding/json.(*Decoder).readValue
     100ms  1.97% 24.85%      130ms  2.56%  internal/runtime/maps.(*Map).getWithoutKeySmallFastStr
      90ms  1.78% 26.63%       90ms  1.78%  runtime.memclrNoHeapPointers
      80ms  1.58% 28.21%      270ms  5.33%  crypto/internal/fips140/bigmod.(*Nat).montgomeryMul
```

Processor time, with the functions it calls:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%      1.21s 23.87%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
     0.02s  0.39%  0.39%      1.03s 20.32%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
         0     0%  0.39%      0.80s 15.78%  encoding/json.(*Decoder).Decode
     0.06s  1.18%  1.58%      0.70s 13.81%  runtime.mallocgc
         0     0%  1.58%      0.55s 10.85%  github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue.UnmarshalMap
         0     0%  1.58%      0.51s 10.06%  github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue.(*Decoder).Decode
     0.05s  0.99%  2.56%      0.50s  9.86%  github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue.(*Decoder).decode
         0     0%  2.56%      0.49s  9.66%  encoding/json.(*decodeState).object
         0     0%  2.56%      0.49s  9.66%  encoding/json.(*decodeState).unmarshal
         0     0%  2.56%      0.49s  9.66%  encoding/json.(*decodeState).value
     0.02s  0.39%  2.96%      0.47s  9.27%  github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue.(*Decoder).decodeMap
     0.11s  2.17%  5.13%      0.47s  9.27%  runtime.mallocgcSmallScanNoHeader
         0     0%  5.13%      0.46s  9.07%  encoding/json.(*decodeState).objectInterface
         0     0%  5.13%      0.44s  8.68%  encoding/json.(*decodeState).valueInterface
         0     0%  5.13%      0.43s  8.48%  encoding/json.(*decodeState).arrayInterface
```

Heap allocated since the server started:

```
      flat  flat%   sum%        cum   cum%
 5989.95MB 32.64% 32.64%  7167.06MB 39.06%  encoding/json.(*decodeState).objectInterface
 2308.69MB 12.58% 45.22%  2311.19MB 12.59%  encoding/json.(*Decoder).refill
 1275.84MB  6.95% 52.18% 15111.95MB 82.35%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
  943.17MB  5.14% 57.31%  1338.68MB  7.29%  github.com/aws/aws-sdk-go-v2/service/dynamodb.awsAwsjson10_deserializeDocumentAttributeMap
  819.55MB  4.47% 61.78%   819.55MB  4.47%  encoding/json.unquote (inline)
```

Waiting for mutexes:

```
None recorded.
```

Blocked while answering requests:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%     20.80s  3.25%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
         0     0%     0%     20.80s  3.25%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
    12.93s  2.02%  2.02%     12.95s  2.02%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).Query
         0     0%  2.02%     12.95s  2.02%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*QueryPaginator).NextPage
     8.91s  1.39%  3.41%      8.94s  1.40%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).BatchGetItem
```

### 1 server at 800 requests/s, run 1: pass

`step-03-servers-1-rate-800`

Processor time, by the function itself:

```
      flat  flat%   sum%        cum   cum%
    1370ms  7.53%  7.53%     1370ms  7.53%  github.com/aws/smithy-go/io.(*RingBuffer).Write
     990ms  5.44% 12.97%     3280ms 18.03%  encoding/json.(*Decoder).readValue
     890ms  4.89% 17.87%      890ms  4.89%  internal/runtime/syscall/linux.Syscall6
     690ms  3.79% 21.66%      690ms  3.79%  addMulVVWx
     470ms  2.58% 24.24%      530ms  2.91%  encoding/json.unquoteBytes
     450ms  2.47% 26.72%     1860ms 10.23%  runtime.mallocgcSmallScanNoHeader
     440ms  2.42% 29.14%      450ms  2.47%  runtime.nextFreeFast (inline)
     390ms  2.14% 31.28%      400ms  2.20%  encoding/json.stateInString
     350ms  1.92% 33.21%      380ms  2.09%  encoding/json.(*decodeState).rescanLiteral
     260ms  1.43% 34.63%      260ms  1.43%  runtime.memmove
```

Processor time, with the functions it calls:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%      5.88s 32.33%  encoding/json.(*Decoder).Decode
         0     0%     0%      3.67s 20.18%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
     0.99s  5.44%  5.44%      3.28s 18.03%  encoding/json.(*Decoder).readValue
     0.05s  0.27%  5.72%      3.17s 17.43%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
         0     0%  5.72%      2.80s 15.39%  encoding/json.(*decodeState).unmarshal
     0.01s 0.055%  5.77%      2.79s 15.34%  encoding/json.(*decodeState).object
         0     0%  5.77%      2.79s 15.34%  encoding/json.(*decodeState).value
     0.20s  1.10%  6.87%      2.78s 15.28%  runtime.mallocgc
     0.09s  0.49%  7.37%      2.57s 14.13%  encoding/json.(*decodeState).objectInterface
     0.02s  0.11%  7.48%      2.53s 13.91%  encoding/json.(*decodeState).valueInterface
         0     0%  7.48%      2.48s 13.63%  encoding/json.(*decodeState).arrayInterface
     0.45s  2.47%  9.95%      1.86s 10.23%  runtime.mallocgcSmallScanNoHeader
     0.01s 0.055% 10.01%      1.79s  9.84%  encoding/json.(*Decoder).refill
     0.01s 0.055% 10.06%      1.61s  8.85%  github.com/Schiffer116/skipli/api/internal/auth.(*TokenVerifier).Verify
         0     0% 10.06%      1.60s  8.80%  github.com/golang-jwt/jwt/v5.Parse
```

Heap allocated since the server started:

```
      flat  flat%   sum%        cum   cum%
   11.74GB 33.33% 33.33%    13.99GB 39.72%  encoding/json.(*decodeState).objectInterface
    4.45GB 12.63% 45.96%     4.45GB 12.64%  encoding/json.(*Decoder).refill
    2.45GB  6.97% 52.92%    29.43GB 83.55%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
    1.84GB  5.23% 58.15%     2.59GB  7.35%  github.com/aws/aws-sdk-go-v2/service/dynamodb.awsAwsjson10_deserializeDocumentAttributeMap
    1.57GB  4.45% 62.60%     1.57GB  4.45%  encoding/json.unquote (inline)
```

Waiting for mutexes:

```
None recorded.
```

Blocked while answering requests:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%    122.26s 14.50%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
         0     0%     0%    122.26s 14.50%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
    66.94s  7.94%  7.94%     67.03s  7.95%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).Query
         0     0%  7.94%     67.03s  7.95%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*QueryPaginator).NextPage
    61.23s  7.26% 15.21%     61.23s  7.26%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).BatchGetItem
```

### 1 server at 1600 requests/s, run 1: fail

`step-04-servers-1-rate-1600`

Processor time, by the function itself:

```
      flat  flat%   sum%        cum   cum%
    1360ms  6.87%  6.87%     1360ms  6.87%  github.com/aws/smithy-go/io.(*RingBuffer).Write
     870ms  4.40% 11.27%      870ms  4.40%  internal/runtime/syscall/linux.Syscall6
     730ms  3.69% 14.96%     3150ms 15.92%  encoding/json.(*Decoder).readValue
     560ms  2.83% 17.79%      560ms  2.83%  addMulVVWx
     440ms  2.22% 20.01%      480ms  2.43%  encoding/json.unquoteBytes
     430ms  2.17% 22.18%      450ms  2.27%  runtime.nextFreeFast
     410ms  2.07% 24.25%      500ms  2.53%  encoding/json.(*decodeState).rescanLiteral
     340ms  1.72% 25.97%      350ms  1.77%  encoding/json.stateInString
     330ms  1.67% 27.64%      390ms  1.97%  runtime.(*mspan).writeHeapBitsSmall
     320ms  1.62% 29.26%      930ms  4.70%  crypto/internal/fips140/bigmod.(*Nat).montgomeryMul
```

Processor time, with the functions it calls:

```
      flat  flat%   sum%        cum   cum%
     0.01s 0.051% 0.051%      6.35s 32.09%  encoding/json.(*Decoder).Decode
         0     0% 0.051%      3.91s 19.76%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
         0     0% 0.051%      3.45s 17.43%  encoding/json.(*decodeState).unmarshal
     0.02s   0.1%  0.15%      3.44s 17.38%  encoding/json.(*decodeState).object
         0     0%  0.15%      3.44s 17.38%  encoding/json.(*decodeState).value
     0.22s  1.11%  1.26%      3.25s 16.42%  runtime.mallocgc
     0.02s   0.1%  1.36%      3.20s 16.17%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
     0.73s  3.69%  5.05%      3.15s 15.92%  encoding/json.(*Decoder).readValue
     0.12s  0.61%  5.66%      3.15s 15.92%  encoding/json.(*decodeState).objectInterface
     0.02s   0.1%  5.76%      3.14s 15.87%  encoding/json.(*decodeState).valueInterface
         0     0%  5.76%      3.09s 15.61%  encoding/json.(*decodeState).arrayInterface
     0.31s  1.57%  7.33%      2.23s 11.27%  runtime.mallocgcSmallScanNoHeader
         0     0%  7.33%      1.86s  9.40%  encoding/json.(*Decoder).refill
     1.39s  7.02% 14.35%      1.72s  8.69%  io.(*teeReader).Read
     0.19s  0.96% 15.31%      1.57s  7.93%  runtime.newobject
```

Heap allocated since the server started:

```
      flat  flat%   sum%        cum   cum%
   17.40GB 33.54% 33.54%    20.69GB 39.90%  encoding/json.(*decodeState).objectInterface
    6.49GB 12.51% 46.05%     6.50GB 12.54%  encoding/json.(*Decoder).refill
    3.59GB  6.92% 52.98%    43.34GB 83.56%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
    2.71GB  5.23% 58.21%     3.82GB  7.37%  github.com/aws/aws-sdk-go-v2/service/dynamodb.awsAwsjson10_deserializeDocumentAttributeMap
    2.28GB  4.40% 62.60%     2.28GB  4.40%  encoding/json.unquote (inline)
```

Waiting for mutexes:

```
None recorded.
```

Blocked while answering requests:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%    4.31hrs 28.69%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
         0     0%     0%    4.31hrs 28.69%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
   2.28hrs 15.19% 15.19%    2.28hrs 15.19%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).Query
         0     0% 15.19%    2.28hrs 15.19%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*QueryPaginator).NextPage
   2.25hrs 14.96% 30.15%    2.25hrs 14.96%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).BatchGetItem
```

### 1 server at 1200 requests/s, run 1: fail

`step-05-servers-1-rate-1200`

Processor time, by the function itself:

```
      flat  flat%   sum%        cum   cum%
    1320ms  6.68%  6.68%     1320ms  6.68%  github.com/aws/smithy-go/io.(*RingBuffer).Write
    1090ms  5.52% 12.20%     1090ms  5.52%  internal/runtime/syscall/linux.Syscall6
     960ms  4.86% 17.05%     3400ms 17.21%  encoding/json.(*Decoder).readValue
     580ms  2.94% 19.99%      580ms  2.94%  addMulVVWx
     510ms  2.58% 22.57%      570ms  2.88%  encoding/json.unquoteBytes
     490ms  2.48% 25.05%     2170ms 10.98%  runtime.mallocgcSmallScanNoHeader
     460ms  2.33% 27.38%      470ms  2.38%  encoding/json.stateInString
     370ms  1.87% 29.25%      370ms  1.87%  runtime.memmove
     300ms  1.52% 30.77%      310ms  1.57%  runtime.nextFreeFast (inline)
     280ms  1.42% 32.19%      900ms  4.55%  crypto/internal/fips140/bigmod.(*Nat).montgomeryMul
```

Processor time, with the functions it calls:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%      6.60s 33.40%  encoding/json.(*Decoder).Decode
         0     0%     0%      3.56s 18.02%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
         0     0%     0%      3.43s 17.36%  encoding/json.(*decodeState).unmarshal
     0.02s   0.1%   0.1%      3.42s 17.31%  encoding/json.(*decodeState).object
         0     0%   0.1%      3.42s 17.31%  encoding/json.(*decodeState).value
     0.96s  4.86%  4.96%      3.40s 17.21%  encoding/json.(*Decoder).readValue
     0.12s  0.61%  5.57%      3.30s 16.70%  runtime.mallocgc
     0.10s  0.51%  6.07%      3.15s 15.94%  encoding/json.(*decodeState).objectInterface
     0.04s   0.2%  6.28%      3.12s 15.79%  encoding/json.(*decodeState).valueInterface
         0     0%  6.28%      3.08s 15.59%  encoding/json.(*decodeState).arrayInterface
     0.04s   0.2%  6.48%      2.97s 15.03%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
     0.49s  2.48%  8.96%      2.17s 10.98%  runtime.mallocgcSmallScanNoHeader
         0     0%  8.96%      1.77s  8.96%  encoding/json.(*Decoder).refill
     1.35s  6.83% 15.79%      1.65s  8.35%  io.(*teeReader).Read
         0     0% 15.79%      1.46s  7.39%  github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue.UnmarshalMap
```

Heap allocated since the server started:

```
      flat  flat%   sum%        cum   cum%
   23.84GB 33.60% 33.60%    28.32GB 39.91%  encoding/json.(*decodeState).objectInterface
    8.92GB 12.57% 46.17%     8.94GB 12.60%  encoding/json.(*Decoder).refill
    4.86GB  6.84% 53.02%    59.41GB 83.73%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
    3.75GB  5.29% 58.30%     5.27GB  7.43%  github.com/aws/aws-sdk-go-v2/service/dynamodb.awsAwsjson10_deserializeDocumentAttributeMap
    3.13GB  4.41% 62.71%     3.13GB  4.41%  encoding/json.unquote (inline)
```

Waiting for mutexes:

```
None recorded.
```

Blocked while answering requests:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%    3.22hrs 29.41%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
         0     0%     0%    3.22hrs 29.41%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
   1.71hrs 15.62% 15.62%    1.71hrs 15.62%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).Query
         0     0% 15.62%    1.71hrs 15.62%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*QueryPaginator).NextPage
   1.68hrs 15.29% 30.91%    1.68hrs 15.29%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).BatchGetItem
```

### 1 server at 1000 requests/s, run 1: fail

`step-06-servers-1-rate-1000`

Processor time, by the function itself:

```
      flat  flat%   sum%        cum   cum%
    1230ms  6.22%  6.22%     1230ms  6.22%  github.com/aws/smithy-go/io.(*RingBuffer).Write
     980ms  4.95% 11.17%      980ms  4.95%  internal/runtime/syscall/linux.Syscall6
     880ms  4.45% 15.61%     2980ms 15.06%  encoding/json.(*Decoder).readValue
     630ms  3.18% 18.80%      630ms  3.18%  addMulVVWx
     540ms  2.73% 21.53%      640ms  3.23%  encoding/json.unquoteBytes
     530ms  2.68% 24.20%      590ms  2.98%  encoding/json.(*decodeState).rescanLiteral
     440ms  2.22% 26.43%     2180ms 11.02%  runtime.mallocgcSmallScanNoHeader
     400ms  2.02% 28.45%      410ms  2.07%  encoding/json.stateInString
     370ms  1.87% 30.32%      380ms  1.92%  runtime.nextFreeFast (inline)
     300ms  1.52% 31.83%      400ms  2.02%  internal/runtime/maps.(*Iter).Next
```

Processor time, with the functions it calls:

```
      flat  flat%   sum%        cum   cum%
     0.01s 0.051% 0.051%      6.47s 32.69%  encoding/json.(*Decoder).Decode
     0.01s 0.051%   0.1%      3.95s 19.96%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
     0.02s   0.1%   0.2%      3.67s 18.54%  encoding/json.(*decodeState).object
         0     0%   0.2%      3.67s 18.54%  encoding/json.(*decodeState).unmarshal
         0     0%   0.2%      3.67s 18.54%  encoding/json.(*decodeState).value
     0.13s  0.66%  0.86%      3.41s 17.23%  encoding/json.(*decodeState).objectInterface
     0.06s   0.3%  1.16%      3.37s 17.03%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
     0.02s   0.1%  1.26%      3.36s 16.98%  encoding/json.(*decodeState).valueInterface
     0.19s  0.96%  2.22%      3.34s 16.88%  runtime.mallocgc
     0.01s 0.051%  2.27%      3.32s 16.78%  encoding/json.(*decodeState).arrayInterface
     0.88s  4.45%  6.72%      2.98s 15.06%  encoding/json.(*Decoder).readValue
     0.44s  2.22%  8.94%      2.18s 11.02%  runtime.mallocgcSmallScanNoHeader
     0.01s 0.051%  8.99%      1.60s  8.08%  encoding/json.(*Decoder).refill
     0.01s 0.051%  9.04%      1.56s  7.88%  github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue.UnmarshalMap
     0.20s  1.01% 10.06%      1.54s  7.78%  runtime.mapassign_faststr
```

Heap allocated since the server started:

```
      flat  flat%   sum%        cum   cum%
   30.06GB 33.69% 33.69%    35.71GB 40.01%  encoding/json.(*decodeState).objectInterface
   11.28GB 12.63% 46.32%    11.30GB 12.67%  encoding/json.(*Decoder).refill
    6.10GB  6.84% 53.16%    74.89GB 83.92%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
    4.78GB  5.36% 58.52%     6.69GB  7.49%  github.com/aws/aws-sdk-go-v2/service/dynamodb.awsAwsjson10_deserializeDocumentAttributeMap
    3.94GB  4.41% 62.93%     3.94GB  4.41%  encoding/json.unquote (inline)
```

Waiting for mutexes:

```
None recorded.
```

Blocked while answering requests:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%    2.68hrs 22.09%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
         0     0%     0%    2.68hrs 22.09%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
   1.44hrs 11.86% 11.86%    1.44hrs 11.86%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).Query
         0     0% 11.86%    1.44hrs 11.86%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*QueryPaginator).NextPage
   1.40hrs 11.53% 23.38%    1.40hrs 11.53%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).BatchGetItem
```

### 1 server at 900 requests/s, run 1: fail

`step-07-servers-1-rate-900`

Processor time, by the function itself:

```
      flat  flat%   sum%        cum   cum%
    1360ms  6.86%  6.86%     1360ms  6.86%  github.com/aws/smithy-go/io.(*RingBuffer).Write
     900ms  4.54% 11.40%     3100ms 15.64%  encoding/json.(*Decoder).readValue
     900ms  4.54% 15.94%      900ms  4.54%  internal/runtime/syscall/linux.Syscall6
     590ms  2.98% 18.92%      590ms  2.98%  addMulVVWx
     480ms  2.42% 21.34%     2220ms 11.20%  runtime.mallocgcSmallScanNoHeader
     410ms  2.07% 23.41%      490ms  2.47%  encoding/json.(*decodeState).rescanLiteral
     410ms  2.07% 25.48%      500ms  2.52%  encoding/json.unquoteBytes
     390ms  1.97% 27.45%      390ms  1.97%  runtime.nextFreeFast (inline)
     370ms  1.87% 29.31%      370ms  1.87%  runtime.memmove
     300ms  1.51% 30.83%      410ms  2.07%  internal/runtime/maps.(*Map).getWithoutKeySmallFastStr
```

Processor time, with the functions it calls:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%      6.23s 31.43%  encoding/json.(*Decoder).Decode
         0     0%     0%      3.95s 19.93%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
     0.04s   0.2%   0.2%      3.34s 16.85%  encoding/json.(*decodeState).object
         0     0%   0.2%      3.34s 16.85%  encoding/json.(*decodeState).unmarshal
         0     0%   0.2%      3.34s 16.85%  encoding/json.(*decodeState).value
     0.06s   0.3%   0.5%      3.31s 16.70%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
     0.15s  0.76%  1.26%      3.19s 16.09%  runtime.mallocgc
     0.90s  4.54%  5.80%      3.10s 15.64%  encoding/json.(*Decoder).readValue
     0.10s   0.5%  6.31%      3.09s 15.59%  encoding/json.(*decodeState).objectInterface
     0.01s  0.05%  6.36%      3.08s 15.54%  encoding/json.(*decodeState).valueInterface
     0.01s  0.05%  6.41%      3.04s 15.34%  encoding/json.(*decodeState).arrayInterface
     0.48s  2.42%  8.83%      2.22s 11.20%  runtime.mallocgcSmallScanNoHeader
         0     0%  8.83%      1.75s  8.83%  encoding/json.(*Decoder).refill
         0     0%  8.83%      1.72s  8.68%  github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue.UnmarshalMap
     1.37s  6.91% 15.74%      1.63s  8.22%  io.(*teeReader).Read
```

Heap allocated since the server started:

```
      flat  flat%   sum%        cum   cum%
   36.45GB 33.77% 33.77%    43.26GB 40.08%  encoding/json.(*decodeState).objectInterface
   13.66GB 12.66% 46.43%    13.70GB 12.69%  encoding/json.(*Decoder).refill
    7.33GB  6.80% 53.23%    90.63GB 83.98%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
    5.78GB  5.35% 58.58%     8.07GB  7.47%  github.com/aws/aws-sdk-go-v2/service/dynamodb.awsAwsjson10_deserializeDocumentAttributeMap
    4.75GB  4.40% 62.98%     4.75GB  4.40%  encoding/json.unquote (inline)
```

Waiting for mutexes:

```
None recorded.
```

Blocked while answering requests:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%    2.40hrs 22.82%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
         0     0%     0%    2.40hrs 22.82%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
   1.27hrs 12.09% 12.09%    1.27hrs 12.09%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).Query
         0     0% 12.09%    1.27hrs 12.09%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*QueryPaginator).NextPage
   1.25hrs 11.85% 23.95%    1.25hrs 11.85%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).BatchGetItem
```

### 2 servers at 400 requests/s, run 1: pass

`step-08-servers-2-rate-400`

Processor time, by the function itself:

```
      flat  flat%   sum%        cum   cum%
     570ms 10.69% 10.69%      570ms 10.69%  internal/runtime/syscall/linux.Syscall6
     490ms  9.19% 19.89%      490ms  9.19%  addMulVVWx
     200ms  3.75% 23.64%      300ms  5.63%  compress/flate.(*deflateFast).encode
     160ms  3.00% 26.64%      170ms  3.19%  encoding/json.appendString[go.shape.string]
     150ms  2.81% 29.46%      660ms 12.38%  crypto/internal/fips140/bigmod.(*Nat).montgomeryMul
     130ms  2.44% 31.89%      130ms  2.44%  crypto/internal/fips140/sha256.blockSHA2
     130ms  2.44% 34.33%      130ms  2.44%  runtime.memmove
     100ms  1.88% 36.21%      150ms  2.81%  compress/flate.(*huffmanEncoder).bitCounts
      80ms  1.50% 37.71%       80ms  1.50%  compress/flate.(*deflateFast).matchLen
      70ms  1.31% 39.02%       80ms  1.50%  encoding/json.unquoteBytes
```

Processor time, with the functions it calls:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%      1.13s 21.20%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
     0.01s  0.19%  0.19%      0.91s 17.07%  github.com/Schiffer116/skipli/api/internal/auth.(*TokenVerifier).Verify
         0     0%  0.19%      0.90s 16.89%  github.com/golang-jwt/jwt/v5.Parse
         0     0%  0.19%      0.89s 16.70%  github.com/golang-jwt/jwt/v5.(*Parser).Parse (inline)
         0     0%  0.19%      0.89s 16.70%  github.com/golang-jwt/jwt/v5.(*Parser).ParseWithClaims
         0     0%  0.19%      0.75s 14.07%  github.com/golang-jwt/jwt/v5.(*SigningMethodRSA).Verify
         0     0%  0.19%      0.73s 13.70%  crypto/rsa.VerifyPKCS1v15
         0     0%  0.19%      0.67s 12.57%  compress/flate.(*Writer).Close (inline)
         0     0%  0.19%      0.67s 12.57%  compress/flate.(*compressor).close
         0     0%  0.19%      0.67s 12.57%  compress/flate.(*compressor).encSpeed
         0     0%  0.19%      0.67s 12.57%  compress/gzip.(*Writer).Close
         0     0%  0.19%      0.67s 12.57%  github.com/Schiffer116/skipli/api/internal/server.(*compressedWriter).finish
     0.15s  2.81%  3.00%      0.66s 12.38%  crypto/internal/fips140/bigmod.(*Nat).montgomeryMul
     0.01s  0.19%  3.19%      0.64s 12.01%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
     0.57s 10.69% 13.88%      0.57s 10.69%  internal/runtime/syscall/linux.Syscall6
```

Heap allocated since the server started:

```
      flat  flat%   sum%        cum   cum%
   42.52GB 33.64% 33.64%    50.53GB 39.98%  encoding/json.(*decodeState).objectInterface
      16GB 12.66% 46.30%    16.04GB 12.69%  encoding/json.(*Decoder).refill
    8.59GB  6.80% 53.10%   105.88GB 83.76%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
    6.72GB  5.32% 58.42%     9.41GB  7.44%  github.com/aws/aws-sdk-go-v2/service/dynamodb.awsAwsjson10_deserializeDocumentAttributeMap
    5.58GB  4.41% 62.83%     5.58GB  4.41%  encoding/json.unquote (inline)
```

Waiting for mutexes:

```
      flat  flat%   sum%        cum   cum%
  178.30us   100%   100%   178.30us   100%  runtime.unlock (inline)
         0     0%   100%   178.30us   100%  bufio.(*Reader).Peek
         0     0%   100%   178.30us   100%  bufio.(*Reader).fill
         0     0%   100%   178.30us   100%  bytes.(*Buffer).ReadFrom
         0     0%   100%   178.30us   100%  crypto/tls.(*Conn).Read
```

Blocked while answering requests:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%     19.45s  2.56%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
         0     0%     0%     19.45s  2.56%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
    11.97s  1.58%  1.58%     11.98s  1.58%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).Query
         0     0%  1.58%     11.98s  1.58%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*QueryPaginator).NextPage
     8.48s  1.12%  2.70%      8.49s  1.12%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).BatchGetItem
```

### 2 servers at 800 requests/s, run 1: pass

`step-09-servers-2-rate-800`

Processor time, by the function itself:

```
      flat  flat%   sum%        cum   cum%
    1080ms  6.23%  6.23%     1080ms  6.23%  github.com/aws/smithy-go/io.(*RingBuffer).Write
     970ms  5.60% 11.83%     2970ms 17.14%  encoding/json.(*Decoder).readValue
     840ms  4.85% 16.68%      840ms  4.85%  addMulVVWx
     670ms  3.87% 20.54%      670ms  3.87%  internal/runtime/syscall/linux.Syscall6
     400ms  2.31% 22.85%      400ms  2.31%  runtime.nextFreeFast (inline)
     370ms  2.14% 24.99%      380ms  2.19%  encoding/json.stateInString
     360ms  2.08% 27.06%      460ms  2.65%  encoding/json.unquoteBytes
     330ms  1.90% 28.97%     1260ms  7.27%  crypto/internal/fips140/bigmod.(*Nat).montgomeryMul
     330ms  1.90% 30.87%      420ms  2.42%  encoding/json.(*decodeState).rescanLiteral
     310ms  1.79% 32.66%     1270ms  7.33%  runtime.mapassign_faststr
```

Processor time, with the functions it calls:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%      5.74s 33.12%  encoding/json.(*Decoder).Decode
         0     0%     0%      3.26s 18.81%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
     0.01s 0.058% 0.058%      3.09s 17.83%  encoding/json.(*decodeState).object
         0     0% 0.058%      3.09s 17.83%  encoding/json.(*decodeState).unmarshal
         0     0% 0.058%      3.09s 17.83%  encoding/json.(*decodeState).value
         0     0% 0.058%      2.98s 17.20%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
     0.97s  5.60%  5.65%      2.97s 17.14%  encoding/json.(*Decoder).readValue
     0.10s  0.58%  6.23%      2.74s 15.81%  encoding/json.(*decodeState).objectInterface
     0.05s  0.29%  6.52%      2.72s 15.70%  encoding/json.(*decodeState).valueInterface
     0.01s 0.058%  6.58%      2.70s 15.58%  encoding/json.(*decodeState).arrayInterface
     0.16s  0.92%  7.50%      2.53s 14.60%  runtime.mallocgc
         0     0%  7.50%      2.03s 11.71%  github.com/Schiffer116/skipli/api/internal/auth.(*TokenVerifier).Verify
         0     0%  7.50%      2.03s 11.71%  github.com/golang-jwt/jwt/v5.Parse
         0     0%  7.50%      2.02s 11.66%  github.com/golang-jwt/jwt/v5.(*Parser).Parse (inline)
     0.01s 0.058%  7.56%      2.02s 11.66%  github.com/golang-jwt/jwt/v5.(*Parser).ParseWithClaims
```

Heap allocated since the server started:

```
      flat  flat%   sum%        cum   cum%
   48.47GB 33.70% 33.70%    57.55GB 40.01%  encoding/json.(*decodeState).objectInterface
   18.24GB 12.68% 46.38%    18.28GB 12.71%  encoding/json.(*Decoder).refill
    9.77GB  6.79% 53.17%   120.65GB 83.88%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
    7.65GB  5.32% 58.49%    10.71GB  7.45%  github.com/aws/aws-sdk-go-v2/service/dynamodb.awsAwsjson10_deserializeDocumentAttributeMap
    6.34GB  4.41% 62.90%     6.34GB  4.41%  encoding/json.unquote (inline)
```

Waiting for mutexes:

```
      flat  flat%   sum%        cum   cum%
  167.20us   100%   100%   167.20us   100%  runtime.unlock (inline)
         0     0%   100%   167.20us   100%  bufio.(*Reader).Peek
         0     0%   100%   167.20us   100%  bufio.(*Reader).fill
         0     0%   100%   167.20us   100%  internal/poll.(*FD).Read
         0     0%   100%   167.20us   100%  internal/poll.ignoringEINTRIO (inline)
```

Blocked while answering requests:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%     45.09s  2.41%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
         0     0%     0%     45.09s  2.41%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
    27.27s  1.46%  1.46%     27.32s  1.46%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).Query
         0     0%  1.46%     27.32s  1.46%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*QueryPaginator).NextPage
    20.25s  1.08%  2.54%     20.27s  1.08%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).BatchGetItem
```

### 2 servers at 1600 requests/s, run 1: pass

`step-10-servers-2-rate-1600`

Processor time, by the function itself:

```
      flat  flat%   sum%        cum   cum%
    2530ms  7.04%  7.04%     2530ms  7.04%  github.com/aws/smithy-go/io.(*RingBuffer).Write
    1840ms  5.12% 12.17%     1840ms  5.12%  internal/runtime/syscall/linux.Syscall6
    1590ms  4.43% 16.59%     5880ms 16.37%  encoding/json.(*Decoder).readValue
    1230ms  3.42% 20.02%     1230ms  3.42%  addMulVVWx
     860ms  2.39% 22.41%     3700ms 10.30%  runtime.mallocgcSmallScanNoHeader
     830ms  2.31% 24.72%      990ms  2.76%  encoding/json.unquoteBytes
     710ms  1.98% 26.70%      720ms  2.00%  runtime.nextFreeFast (inline)
     610ms  1.70% 28.40%      610ms  1.70%  runtime.memmove
     600ms  1.67% 30.07%      700ms  1.95%  encoding/json.(*decodeState).rescanLiteral
     590ms  1.64% 31.71%      590ms  1.64%  encoding/json.stateInString
```

Processor time, with the functions it calls:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%     11.41s 31.77%  encoding/json.(*Decoder).Decode
         0     0%     0%      7.04s 19.60%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
         0     0%     0%      6.09s 16.95%  encoding/json.(*decodeState).unmarshal
     0.01s 0.028% 0.028%      6.08s 16.93%  encoding/json.(*decodeState).value
     0.06s  0.17%  0.19%      6.07s 16.90%  encoding/json.(*decodeState).object
     0.04s  0.11%  0.31%         6s 16.70%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
     1.59s  4.43%  4.73%      5.88s 16.37%  encoding/json.(*Decoder).readValue
     0.26s  0.72%  5.46%      5.46s 15.20%  encoding/json.(*decodeState).objectInterface
     0.15s  0.42%  5.87%      5.41s 15.06%  runtime.mallocgc
     0.08s  0.22%  6.10%      5.39s 15.01%  encoding/json.(*decodeState).valueInterface
     0.02s 0.056%  6.15%      5.27s 14.67%  encoding/json.(*decodeState).arrayInterface
     0.86s  2.39%  8.55%      3.70s 10.30%  runtime.mallocgcSmallScanNoHeader
     0.01s 0.028%  8.57%      3.39s  9.44%  encoding/json.(*Decoder).refill
         0     0%  8.57%      3.22s  8.96%  github.com/Schiffer116/skipli/api/internal/auth.(*TokenVerifier).Verify
         0     0%  8.57%      3.20s  8.91%  github.com/golang-jwt/jwt/v5.Parse
```

Heap allocated since the server started:

```
      flat  flat%   sum%        cum   cum%
   60.53GB 33.84% 33.84%    71.87GB 40.18%  encoding/json.(*decodeState).objectInterface
   22.72GB 12.70% 46.54%    22.77GB 12.73%  encoding/json.(*Decoder).refill
   12.14GB  6.79% 53.33%   150.41GB 84.09%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
    9.53GB  5.33% 58.66%    13.34GB  7.46%  github.com/aws/aws-sdk-go-v2/service/dynamodb.awsAwsjson10_deserializeDocumentAttributeMap
    7.94GB  4.44% 63.09%     7.94GB  4.44%  encoding/json.unquote (inline)
```

Waiting for mutexes:

```
None recorded.
```

Blocked while answering requests:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%    273.27s 14.06%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
         0     0%     0%    273.27s 14.06%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
   149.25s  7.68%  7.68%    149.46s  7.69%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).Query
         0     0%  7.68%    149.46s  7.69%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*QueryPaginator).NextPage
   137.11s  7.05% 14.73%    137.21s  7.06%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).BatchGetItem
```

### 2 servers at 3200 requests/s, run 1: fail

`step-11-servers-2-rate-3200`

Processor time, by the function itself:

```
      flat  flat%   sum%        cum   cum%
    2650ms  6.70%  6.70%     2650ms  6.70%  github.com/aws/smithy-go/io.(*RingBuffer).Write
    1860ms  4.70% 11.41%     6750ms 17.07%  encoding/json.(*Decoder).readValue
    1840ms  4.65% 16.06%     1840ms  4.65%  internal/runtime/syscall/linux.Syscall6
    1210ms  3.06% 19.12%     1210ms  3.06%  addMulVVWx
     990ms  2.50% 21.62%     1000ms  2.53%  runtime.nextFreeFast (inline)
     840ms  2.12% 23.75%      840ms  2.12%  encoding/json.stateInString
     800ms  2.02% 25.77%     1050ms  2.66%  encoding/json.unquoteBytes
     790ms  2.00% 27.77%      930ms  2.35%  encoding/json.(*decodeState).rescanLiteral
     700ms  1.77% 29.54%     4260ms 10.77%  runtime.mallocgcSmallScanNoHeader
     600ms  1.52% 31.06%      710ms  1.80%  runtime.tryDeferToSpanScan
```

Processor time, with the functions it calls:

```
      flat  flat%   sum%        cum   cum%
     0.01s 0.025% 0.025%     13.04s 32.98%  encoding/json.(*Decoder).Decode
         0     0% 0.025%      7.57s 19.15%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
     0.31s  0.78%  0.81%      7.04s 17.80%  runtime.mallocgc
     0.02s 0.051%  0.86%      6.77s 17.12%  encoding/json.(*decodeState).unmarshal
     1.86s  4.70%  5.56%      6.75s 17.07%  encoding/json.(*Decoder).readValue
     0.02s 0.051%  5.61%      6.73s 17.02%  encoding/json.(*decodeState).object
         0     0%  5.61%      6.73s 17.02%  encoding/json.(*decodeState).value
     0.09s  0.23%  5.84%      6.14s 15.53%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
     0.25s  0.63%  6.47%      6.12s 15.48%  encoding/json.(*decodeState).objectInterface
     0.01s 0.025%  6.50%      6.08s 15.38%  encoding/json.(*decodeState).valueInterface
         0     0%  6.50%      6.01s 15.20%  encoding/json.(*decodeState).arrayInterface
     0.70s  1.77%  8.27%      4.26s 10.77%  runtime.mallocgcSmallScanNoHeader
     0.03s 0.076%  8.35%      3.80s  9.61%  encoding/json.(*Decoder).refill
     2.67s  6.75% 15.10%      3.39s  8.57%  io.(*teeReader).Read
         0     0% 15.10%      3.08s  7.79%  github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue.UnmarshalMap
```

Heap allocated since the server started:

```
      flat  flat%   sum%        cum   cum%
   72.06GB 33.80% 33.80%    85.56GB 40.14%  encoding/json.(*decodeState).objectInterface
   27.01GB 12.67% 46.47%    27.10GB 12.72%  encoding/json.(*Decoder).refill
   14.40GB  6.76% 53.23%   179.12GB 84.03%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
   11.38GB  5.34% 58.57%    15.92GB  7.47%  github.com/aws/aws-sdk-go-v2/service/dynamodb.awsAwsjson10_deserializeDocumentAttributeMap
    9.49GB  4.45% 63.02%     9.49GB  4.45%  encoding/json.unquote (inline)
```

Waiting for mutexes:

```
      flat  flat%   sum%        cum   cum%
  286.90us   100%   100%   286.90us   100%  runtime.unlock (inline)
         0     0%   100%   286.90us   100%  net/http.(*persistConn).readLoop
         0     0%   100%   286.90us   100%  runtime.goready (inline)
         0     0%   100%   286.90us   100%  runtime.ready
         0     0%   100%   286.90us   100%  runtime.selectgo
```

Blocked while answering requests:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%    8.62hrs 33.81%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
         0     0%     0%    8.62hrs 33.81%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
   4.55hrs 17.85% 17.85%    4.55hrs 17.86%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).Query
         0     0% 17.85%    4.55hrs 17.86%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*QueryPaginator).NextPage
   4.51hrs 17.69% 35.54%    4.51hrs 17.69%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).BatchGetItem
```

### 2 servers at 2400 requests/s, run 1: fail

`step-12-servers-2-rate-2400`

Processor time, by the function itself:

```
      flat  flat%   sum%        cum   cum%
    2380ms  6.07%  6.07%     2380ms  6.07%  github.com/aws/smithy-go/io.(*RingBuffer).Write
    2270ms  5.79% 11.86%     2270ms  5.79%  internal/runtime/syscall/linux.Syscall6
    1620ms  4.13% 15.99%     5990ms 15.28%  encoding/json.(*Decoder).readValue
    1320ms  3.37% 19.36%     1320ms  3.37%  addMulVVWx
    1010ms  2.58% 21.94%     1240ms  3.16%  encoding/json.unquoteBytes
     860ms  2.19% 24.13%      860ms  2.19%  runtime.nextFreeFast (inline)
     700ms  1.79% 25.92%      790ms  2.02%  encoding/json.(*decodeState).rescanLiteral
     690ms  1.76% 27.68%      710ms  1.81%  encoding/json.stateInString
     690ms  1.76% 29.44%     4110ms 10.48%  runtime.mallocgcSmallScanNoHeader
     680ms  1.73% 31.17%      680ms  1.73%  runtime.memmove
```

Processor time, with the functions it calls:

```
      flat  flat%   sum%        cum   cum%
     0.01s 0.026% 0.026%     11.98s 30.56%  encoding/json.(*Decoder).Decode
         0     0% 0.026%      7.64s 19.49%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
     0.08s   0.2%  0.23%      6.48s 16.53%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
     0.01s 0.026%  0.26%      6.44s 16.43%  encoding/json.(*decodeState).unmarshal
         0     0%  0.26%      6.42s 16.38%  encoding/json.(*decodeState).value
     0.02s 0.051%  0.31%      6.40s 16.33%  encoding/json.(*decodeState).object
     0.36s  0.92%  1.22%      6.36s 16.22%  runtime.mallocgc
     1.62s  4.13%  5.36%      5.99s 15.28%  encoding/json.(*Decoder).readValue
     0.16s  0.41%  5.77%      5.89s 15.03%  encoding/json.(*decodeState).objectInterface
     0.05s  0.13%  5.89%      5.85s 14.92%  encoding/json.(*decodeState).valueInterface
     0.02s 0.051%  5.94%      5.77s 14.72%  encoding/json.(*decodeState).arrayInterface
     0.69s  1.76%  7.70%      4.11s 10.48%  runtime.mallocgcSmallScanNoHeader
     0.01s 0.026%  7.73%      3.35s  8.55%  encoding/json.(*Decoder).refill
         0     0%  7.73%      3.20s  8.16%  github.com/Schiffer116/skipli/api/internal/auth.(*TokenVerifier).Verify
         0     0%  7.73%      3.20s  8.16%  github.com/golang-jwt/jwt/v5.Parse
```

Heap allocated since the server started:

```
      flat  flat%   sum%        cum   cum%
   62.57GB 33.78% 33.78%    74.27GB 40.10%  encoding/json.(*decodeState).objectInterface
   23.48GB 12.68% 46.46%    23.56GB 12.72%  encoding/json.(*Decoder).refill
   12.51GB  6.76% 53.22%   155.69GB 84.06%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
    9.91GB  5.35% 58.57%    13.87GB  7.49%  github.com/aws/aws-sdk-go-v2/service/dynamodb.awsAwsjson10_deserializeDocumentAttributeMap
    8.20GB  4.43% 62.99%     8.20GB  4.43%  encoding/json.unquote (inline)
```

Waiting for mutexes:

```
None recorded.
```

Blocked while answering requests:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%    6.34hrs 30.26%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
         0     0%     0%    6.34hrs 30.26%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
   3.36hrs 16.03% 16.03%    3.36hrs 16.03%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).Query
         0     0% 16.03%    3.36hrs 16.03%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*QueryPaginator).NextPage
   3.29hrs 15.69% 31.72%    3.29hrs 15.69%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).BatchGetItem
```

### 2 servers at 2000 requests/s, run 1: fail

`step-13-servers-2-rate-2000`

Processor time, by the function itself:

```
      flat  flat%   sum%        cum   cum%
    2700ms  6.82%  6.82%     2700ms  6.82%  github.com/aws/smithy-go/io.(*RingBuffer).Write
    2050ms  5.18% 11.99%     2050ms  5.18%  internal/runtime/syscall/linux.Syscall6
    1700ms  4.29% 16.29%     6800ms 17.17%  encoding/json.(*Decoder).readValue
    1210ms  3.06% 19.34%     1210ms  3.06%  addMulVVWx
     940ms  2.37% 21.72%      970ms  2.45%  encoding/json.stateInString
     910ms  2.30% 24.02%     1060ms  2.68%  encoding/json.unquoteBytes
     860ms  2.17% 26.19%      860ms  2.17%  runtime.nextFreeFast (inline)
     650ms  1.64% 27.83%     3540ms  8.94%  runtime.mallocgcSmallScanNoHeader
     640ms  1.62% 29.44%      790ms  1.99%  encoding/json.(*decodeState).rescanLiteral
     640ms  1.62% 31.06%      640ms  1.62%  runtime.memmove
```

Processor time, with the functions it calls:

```
      flat  flat%   sum%        cum   cum%
     0.01s 0.025% 0.025%     12.43s 31.39%  encoding/json.(*Decoder).Decode
         0     0% 0.025%      7.85s 19.82%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
     1.70s  4.29%  4.32%      6.80s 17.17%  encoding/json.(*Decoder).readValue
     0.13s  0.33%  4.65%      6.54s 16.52%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
     0.35s  0.88%  5.53%      6.09s 15.38%  runtime.mallocgc
         0     0%  5.53%      6.08s 15.35%  encoding/json.(*decodeState).unmarshal
     0.01s 0.025%  5.56%      6.07s 15.33%  encoding/json.(*decodeState).object
         0     0%  5.56%      6.07s 15.33%  encoding/json.(*decodeState).value
     0.18s  0.45%  6.01%      5.51s 13.91%  encoding/json.(*decodeState).objectInterface
     0.03s 0.076%  6.09%      5.44s 13.74%  encoding/json.(*decodeState).valueInterface
         0     0%  6.09%      5.38s 13.59%  encoding/json.(*decodeState).arrayInterface
     0.01s 0.025%  6.11%      3.84s  9.70%  encoding/json.(*Decoder).refill
     0.65s  1.64%  7.75%      3.54s  8.94%  runtime.mallocgcSmallScanNoHeader
     2.76s  6.97% 14.72%      3.40s  8.59%  io.(*teeReader).Read
     0.02s 0.051% 14.77%      2.91s  7.35%  github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue.UnmarshalMap
```

Heap allocated since the server started:

```
      flat  flat%   sum%        cum   cum%
   11.87GB 32.96% 32.96%    14.11GB 39.19%  encoding/json.(*decodeState).objectInterface
    4.51GB 12.54% 45.49%     4.56GB 12.66%  encoding/json.(*Decoder).refill
    2.42GB  6.73% 52.22%    29.90GB 83.03%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
    1.91GB  5.32% 57.54%     2.68GB  7.44%  github.com/aws/aws-sdk-go-v2/service/dynamodb.awsAwsjson10_deserializeDocumentAttributeMap
    1.58GB  4.39% 61.92%     1.58GB  4.39%  encoding/json.unquote (inline)
```

Waiting for mutexes:

```
None recorded.
```

Blocked while answering requests:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%    5.32hrs 30.09%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
         0     0%     0%    5.32hrs 30.09%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
   2.82hrs 15.97% 15.97%    2.82hrs 15.97%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).Query
         0     0% 15.97%    2.82hrs 15.97%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*QueryPaginator).NextPage
   2.77hrs 15.66% 31.63%    2.77hrs 15.66%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).BatchGetItem
```

### 2 servers at 1800 requests/s, run 1: fail

`step-14-servers-2-rate-1800`

Processor time, by the function itself:

```
      flat  flat%   sum%        cum   cum%
    2480ms  6.28%  6.28%     2480ms  6.28%  github.com/aws/smithy-go/io.(*RingBuffer).Write
    2060ms  5.22% 11.50%     2060ms  5.22%  internal/runtime/syscall/linux.Syscall6
    1910ms  4.84% 16.34%     6560ms 16.62%  encoding/json.(*Decoder).readValue
    1360ms  3.45% 19.79%     1360ms  3.45%  addMulVVWx
    1010ms  2.56% 22.35%     1010ms  2.56%  runtime.nextFreeFast (inline)
     890ms  2.25% 24.60%     1110ms  2.81%  encoding/json.unquoteBytes
     870ms  2.20% 26.81%      870ms  2.20%  encoding/json.stateInString
     840ms  2.13% 28.93%     4060ms 10.29%  runtime.mallocgcSmallScanNoHeader
     690ms  1.75% 30.68%      770ms  1.95%  encoding/json.(*decodeState).rescanLiteral
     640ms  1.62% 32.30%      640ms  1.62%  runtime.memmove
```

Processor time, with the functions it calls:

```
      flat  flat%   sum%        cum   cum%
     0.02s 0.051% 0.051%     12.51s 31.69%  encoding/json.(*Decoder).Decode
         0     0% 0.051%      7.67s 19.43%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
     0.06s  0.15%   0.2%      6.64s 16.82%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
     1.91s  4.84%  5.04%      6.56s 16.62%  encoding/json.(*Decoder).readValue
     0.33s  0.84%  5.88%      6.43s 16.29%  runtime.mallocgc
     0.01s 0.025%  5.90%      6.40s 16.21%  encoding/json.(*decodeState).unmarshal
     0.04s   0.1%  6.00%      6.38s 16.16%  encoding/json.(*decodeState).object
     0.01s 0.025%  6.03%      6.38s 16.16%  encoding/json.(*decodeState).value
     0.17s  0.43%  6.46%      5.84s 14.80%  encoding/json.(*decodeState).objectInterface
     0.04s   0.1%  6.56%      5.81s 14.72%  encoding/json.(*decodeState).valueInterface
     0.02s 0.051%  6.61%      5.76s 14.59%  encoding/json.(*decodeState).arrayInterface
     0.84s  2.13%  8.74%      4.06s 10.29%  runtime.mallocgcSmallScanNoHeader
         0     0%  8.74%      3.49s  8.84%  encoding/json.(*Decoder).refill
         0     0%  8.74%      3.38s  8.56%  github.com/Schiffer116/skipli/api/internal/auth.(*TokenVerifier).Verify
         0     0%  8.74%      3.38s  8.56%  github.com/golang-jwt/jwt/v5.Parse
```

Heap allocated since the server started:

```
      flat  flat%   sum%        cum   cum%
   23.98GB 33.43% 33.43%    28.48GB 39.70%  encoding/json.(*decodeState).objectInterface
    9.05GB 12.61% 46.04%     9.11GB 12.70%  encoding/json.(*Decoder).refill
    4.89GB  6.81% 52.85%    60.13GB 83.82%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
    3.88GB  5.41% 58.26%     5.41GB  7.54%  github.com/aws/aws-sdk-go-v2/service/dynamodb.awsAwsjson10_deserializeDocumentAttributeMap
    3.19GB  4.44% 62.71%     3.19GB  4.44%  encoding/json.unquote (inline)
```

Waiting for mutexes:

```
None recorded.
```

Blocked while answering requests:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%    4.84hrs 26.20%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
         0     0%     0%    4.84hrs 26.20%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
   2.57hrs 13.93% 13.93%    2.57hrs 13.93%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).Query
         0     0% 13.93%    2.57hrs 13.93%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*QueryPaginator).NextPage
   2.52hrs 13.65% 27.58%    2.52hrs 13.65%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).BatchGetItem
```

### 4 servers at 800 requests/s, run 1: pass

`step-15-servers-4-rate-800`

Processor time, by the function itself:

```
      flat  flat%   sum%        cum   cum%
     680ms  6.95%  6.95%      680ms  6.95%  internal/runtime/syscall/linux.Syscall6
     450ms  4.60% 11.55%      450ms  4.60%  github.com/aws/smithy-go/io.(*RingBuffer).Write
     310ms  3.17% 14.72%     1160ms 11.86%  encoding/json.(*Decoder).readValue
     280ms  2.86% 17.59%     1170ms 11.96%  runtime.mallocgcSmallScanNoHeader
     250ms  2.56% 20.14%      280ms  2.86%  internal/runtime/maps.(*Map).getWithoutKeySmallFastStr
     210ms  2.15% 22.29%      230ms  2.35%  encoding/json.(*decodeState).rescanLiteral
     200ms  2.04% 24.34%      200ms  2.04%  runtime.nextFreeFast (inline)
     190ms  1.94% 26.28%     1110ms 11.35%  github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue.(*Decoder).decodeMap
     190ms  1.94% 28.22%      220ms  2.25%  internal/runtime/maps.(*Iter).Next
     180ms  1.84% 30.06%      240ms  2.45%  encoding/json.unquoteBytes
```

Processor time, with the functions it calls:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%      2.64s 26.99%  encoding/json.(*Decoder).Decode
         0     0%     0%      2.53s 25.87%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
     0.03s  0.31%  0.31%      2.42s 24.74%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
     0.04s  0.41%  0.72%      1.62s 16.56%  runtime.mallocgc
         0     0%  0.72%      1.48s 15.13%  encoding/json.(*decodeState).object
         0     0%  0.72%      1.48s 15.13%  encoding/json.(*decodeState).unmarshal
         0     0%  0.72%      1.48s 15.13%  encoding/json.(*decodeState).value
     0.02s   0.2%  0.92%      1.46s 14.93%  encoding/json.(*decodeState).objectInterface
         0     0%  0.92%      1.44s 14.72%  encoding/json.(*decodeState).valueInterface
     0.02s   0.2%  1.12%      1.43s 14.62%  encoding/json.(*decodeState).arrayInterface
         0     0%  1.12%      1.36s 13.91%  github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue.UnmarshalMap
         0     0%  1.12%      1.17s 11.96%  github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue.(*Decoder).Decode
     0.28s  2.86%  3.99%      1.17s 11.96%  runtime.mallocgcSmallScanNoHeader
     0.31s  3.17%  7.16%      1.16s 11.86%  encoding/json.(*Decoder).readValue
     0.03s  0.31%  7.46%      1.16s 11.86%  github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue.(*Decoder).decode
```

Heap allocated since the server started:

```
      flat  flat%   sum%        cum   cum%
   36.58GB 33.39% 33.39%    43.51GB 39.72%  encoding/json.(*decodeState).objectInterface
   13.78GB 12.58% 45.97%    13.84GB 12.63%  encoding/json.(*Decoder).refill
    7.41GB  6.76% 52.73%    91.31GB 83.36%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
    5.81GB  5.30% 58.03%     8.14GB  7.43%  github.com/aws/aws-sdk-go-v2/service/dynamodb.awsAwsjson10_deserializeDocumentAttributeMap
    4.93GB  4.50% 62.53%     4.93GB  4.50%  encoding/json.unquote (inline)
```

Waiting for mutexes:

```
      flat  flat%   sum%        cum   cum%
  269.40us   100%   100%   269.40us   100%  runtime.unlock (inline)
         0     0%   100%   141.10us 52.38%  bufio.(*Reader).Peek
         0     0%   100%   141.10us 52.38%  bufio.(*Reader).fill
         0     0%   100%   141.10us 52.38%  bytes.(*Buffer).ReadFrom
         0     0%   100%   141.10us 52.38%  crypto/tls.(*Conn).Read
```

Blocked while answering requests:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%     41.61s  5.46%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
         0     0%     0%     41.61s  5.46%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
    25.56s  3.35%  3.35%     25.61s  3.36%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).Query
         0     0%  3.35%     25.61s  3.36%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*QueryPaginator).NextPage
    17.78s  2.33%  5.68%     17.82s  2.34%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).BatchGetItem
```

### 4 servers at 1600 requests/s, run 1: pass

`step-16-servers-4-rate-1600`

Processor time, by the function itself:

```
      flat  flat%   sum%        cum   cum%
    1650ms  5.37%  5.37%     1650ms  5.37%  internal/runtime/syscall/linux.Syscall6
    1630ms  5.30% 10.67%     1630ms  5.30%  github.com/aws/smithy-go/io.(*RingBuffer).Write
    1360ms  4.43% 15.10%     4640ms 15.10%  encoding/json.(*Decoder).readValue
     990ms  3.22% 18.32%      990ms  3.22%  addMulVVWx
     710ms  2.31% 20.63%      800ms  2.60%  encoding/json.unquoteBytes
     620ms  2.02% 22.65%      640ms  2.08%  runtime.nextFreeFast (inline)
     590ms  1.92% 24.57%      600ms  1.95%  encoding/json.stateInString
     530ms  1.72% 26.29%      640ms  2.08%  encoding/json.(*decodeState).rescanLiteral
     530ms  1.72% 28.02%     2760ms  8.98%  runtime.mallocgcSmallScanNoHeader
     490ms  1.59% 29.61%      630ms  2.05%  internal/runtime/maps.(*Iter).Next
```

Processor time, with the functions it calls:

```
      flat  flat%   sum%        cum   cum%
     0.01s 0.033% 0.033%      9.30s 30.26%  encoding/json.(*Decoder).Decode
         0     0% 0.033%      6.35s 20.66%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
     0.07s  0.23%  0.26%      5.61s 18.26%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
         0     0%  0.26%      5.01s 16.30%  encoding/json.(*decodeState).unmarshal
         0     0%  0.26%      4.99s 16.24%  encoding/json.(*decodeState).value
     0.03s 0.098%  0.36%      4.98s 16.21%  encoding/json.(*decodeState).object
     1.36s  4.43%  4.78%      4.64s 15.10%  encoding/json.(*Decoder).readValue
     0.28s  0.91%  5.69%      4.62s 15.03%  runtime.mallocgc
     0.14s  0.46%  6.15%      4.57s 14.87%  encoding/json.(*decodeState).objectInterface
     0.02s 0.065%  6.22%      4.51s 14.68%  encoding/json.(*decodeState).valueInterface
     0.03s 0.098%  6.31%      4.44s 14.45%  encoding/json.(*decodeState).arrayInterface
     0.53s  1.72%  8.04%      2.76s  8.98%  runtime.mallocgcSmallScanNoHeader
         0     0%  8.04%      2.68s  8.72%  github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue.UnmarshalMap
         0     0%  8.04%      2.57s  8.36%  github.com/Schiffer116/skipli/api/internal/auth.(*TokenVerifier).Verify
         0     0%  8.04%      2.56s  8.33%  github.com/golang-jwt/jwt/v5.Parse
```

Heap allocated since the server started:

```
      flat  flat%   sum%        cum   cum%
   48.36GB 33.52% 33.52%    57.52GB 39.87%  encoding/json.(*decodeState).objectInterface
   18.27GB 12.67% 46.18%    18.34GB 12.71%  encoding/json.(*Decoder).refill
    9.79GB  6.78% 52.97%   120.80GB 83.73%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
    7.68GB  5.33% 58.29%    10.72GB  7.43%  github.com/aws/aws-sdk-go-v2/service/dynamodb.awsAwsjson10_deserializeDocumentAttributeMap
    6.50GB  4.50% 62.80%     6.50GB  4.50%  encoding/json.unquote (inline)
```

Waiting for mutexes:

```
      flat  flat%   sum%        cum   cum%
  310.60us   100%   100%   310.60us   100%  runtime.unlock (inline)
         0     0%   100%   310.60us   100%  bufio.(*Reader).Peek
         0     0%   100%   310.60us   100%  bufio.(*Reader).fill
         0     0%   100%   310.60us   100%  bytes.(*Buffer).ReadFrom
         0     0%   100%   310.60us   100%  crypto/tls.(*Conn).Read
```

Blocked while answering requests:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%     93.89s  2.64%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
         0     0%     0%     93.89s  2.64%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
    55.96s  1.57%  1.57%     56.10s  1.58%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).Query
         0     0%  1.57%     56.10s  1.58%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*QueryPaginator).NextPage
       42s  1.18%  2.75%     42.06s  1.18%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).BatchGetItem
```

### 4 servers at 3200 requests/s, run 1: fail

`step-17-servers-4-rate-3200`

Processor time, by the function itself:

```
      flat  flat%   sum%        cum   cum%
     4.65s  6.57%  6.57%      4.65s  6.57%  github.com/aws/smithy-go/io.(*RingBuffer).Write
     3.57s  5.04% 11.61%     11.93s 16.84%  encoding/json.(*Decoder).readValue
     3.48s  4.91% 16.52%      3.48s  4.91%  internal/runtime/syscall/linux.Syscall6
     2.21s  3.12% 19.64%      2.21s  3.12%  addMulVVWx
     1.76s  2.48% 22.12%      2.03s  2.87%  encoding/json.unquoteBytes
     1.54s  2.17% 24.30%      1.57s  2.22%  encoding/json.stateInString
     1.35s  1.91% 26.20%      1.40s  1.98%  runtime.nextFreeFast (inline)
     1.32s  1.86% 28.07%      6.74s  9.52%  runtime.mallocgcSmallScanNoHeader
     1.30s  1.84% 29.90%      1.48s  2.09%  encoding/json.(*decodeState).rescanLiteral
     1.08s  1.52% 31.43%      1.08s  1.52%  runtime.memmove
```

Processor time, with the functions it calls:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%     22.87s 32.29%  encoding/json.(*Decoder).Decode
         0     0%     0%     13.13s 18.54%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
     3.57s  5.04%  5.04%     11.93s 16.84%  encoding/json.(*Decoder).readValue
         0     0%  5.04%     11.92s 16.83%  encoding/json.(*decodeState).unmarshal
     0.04s 0.056%  5.10%     11.89s 16.79%  encoding/json.(*decodeState).value
     0.07s 0.099%  5.20%     11.85s 16.73%  encoding/json.(*decodeState).object
     0.15s  0.21%  5.41%     11.13s 15.71%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
     0.62s  0.88%  6.28%     10.99s 15.52%  runtime.mallocgc
     0.38s  0.54%  6.82%     10.75s 15.18%  encoding/json.(*decodeState).objectInterface
     0.08s  0.11%  6.93%     10.64s 15.02%  encoding/json.(*decodeState).valueInterface
     0.04s 0.056%  6.99%     10.49s 14.81%  encoding/json.(*decodeState).arrayInterface
     1.32s  1.86%  8.85%      6.74s  9.52%  runtime.mallocgcSmallScanNoHeader
     0.03s 0.042%  8.89%      6.42s  9.06%  encoding/json.(*Decoder).refill
     0.01s 0.014%  8.91%      5.77s  8.15%  github.com/Schiffer116/skipli/api/internal/auth.(*TokenVerifier).Verify
     4.70s  6.64% 15.54%      5.77s  8.15%  io.(*teeReader).Read
```

Heap allocated since the server started:

```
      flat  flat%   sum%        cum   cum%
   70.75GB 33.63% 33.63%    84.17GB 40.00%  encoding/json.(*decodeState).objectInterface
   26.67GB 12.68% 46.30%    26.77GB 12.72%  encoding/json.(*Decoder).refill
   14.30GB  6.80% 53.10%   176.63GB 83.95%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
   11.22GB  5.33% 58.43%    15.67GB  7.45%  github.com/aws/aws-sdk-go-v2/service/dynamodb.awsAwsjson10_deserializeDocumentAttributeMap
    9.50GB  4.52% 62.95%     9.50GB  4.52%  encoding/json.unquote (inline)
```

Waiting for mutexes:

```
      flat  flat%   sum%        cum   cum%
  287.40us   100%   100%   287.40us   100%  runtime.unlock (inline)
         0     0%   100%   287.40us   100%  runtime.goschedImpl
         0     0%   100%   287.40us   100%  runtime.gosched_m
         0     0%   100%   287.40us   100%  runtime.mcall
```

Blocked while answering requests:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%    8.57hrs 35.02%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
         0     0%     0%    8.57hrs 35.02%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
   4.50hrs 18.38% 18.38%    4.50hrs 18.38%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).Query
         0     0% 18.38%    4.50hrs 18.38%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*QueryPaginator).NextPage
   4.47hrs 18.26% 36.64%    4.47hrs 18.26%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).BatchGetItem
```

### 4 servers at 2400 requests/s, run 1: pass

`step-18-servers-4-rate-2400`

Processor time, by the function itself:

```
      flat  flat%   sum%        cum   cum%
    3650ms  7.33%  7.33%     3650ms  7.33%  github.com/aws/smithy-go/io.(*RingBuffer).Write
    2530ms  5.08% 12.40%     8910ms 17.88%  encoding/json.(*Decoder).readValue
    2160ms  4.34% 16.74%     2160ms  4.34%  internal/runtime/syscall/linux.Syscall6
    1720ms  3.45% 20.19%     1720ms  3.45%  addMulVVWx
    1240ms  2.49% 22.68%     1540ms  3.09%  encoding/json.unquoteBytes
    1170ms  2.35% 25.03%     1350ms  2.71%  encoding/json.(*decodeState).rescanLiteral
    1090ms  2.19% 27.22%     1120ms  2.25%  encoding/json.stateInString
    1040ms  2.09% 29.31%     1050ms  2.11%  runtime.nextFreeFast (inline)
     920ms  1.85% 31.15%     5230ms 10.50%  runtime.mallocgcSmallScanNoHeader
     890ms  1.79% 32.94%     2780ms  5.58%  crypto/internal/fips140/bigmod.(*Nat).montgomeryMul
```

Processor time, with the functions it calls:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%     18.37s 36.87%  encoding/json.(*Decoder).Decode
         0     0%     0%     10.08s 20.23%  encoding/json.(*decodeState).unmarshal
     0.01s  0.02%  0.02%     10.03s 20.13%  encoding/json.(*decodeState).value
     0.05s   0.1%  0.12%     10.02s 20.11%  encoding/json.(*decodeState).object
     0.29s  0.58%   0.7%      9.30s 18.67%  encoding/json.(*decodeState).objectInterface
     0.06s  0.12%  0.82%      9.25s 18.57%  encoding/json.(*decodeState).valueInterface
     0.05s   0.1%  0.92%      9.16s 18.39%  encoding/json.(*decodeState).arrayInterface
     2.53s  5.08%  6.00%      8.91s 17.88%  encoding/json.(*Decoder).readValue
     0.01s  0.02%  6.02%      8.72s 17.50%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
     0.47s  0.94%  6.97%      7.97s 16.00%  runtime.mallocgc
     0.11s  0.22%  7.19%      7.36s 14.77%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
     0.92s  1.85%  9.03%      5.23s 10.50%  runtime.mallocgcSmallScanNoHeader
     0.01s  0.02%  9.05%      4.82s  9.67%  encoding/json.(*Decoder).refill
         0     0%  9.05%      4.71s  9.45%  github.com/Schiffer116/skipli/api/internal/auth.(*TokenVerifier).Verify
         0     0%  9.05%      4.68s  9.39%  github.com/golang-jwt/jwt/v5.Parse
```

Heap allocated since the server started:

```
      flat  flat%   sum%        cum   cum%
   89.40GB 33.74% 33.74%   106.34GB 40.13%  encoding/json.(*decodeState).objectInterface
   33.57GB 12.67% 46.41%    33.67GB 12.71%  encoding/json.(*Decoder).refill
   18.14GB  6.85% 53.26%   222.97GB 84.15%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
   14.07GB  5.31% 58.57%    19.73GB  7.45%  github.com/aws/aws-sdk-go-v2/service/dynamodb.awsAwsjson10_deserializeDocumentAttributeMap
   12.02GB  4.54% 63.11%    12.02GB  4.54%  encoding/json.unquote (inline)
```

Waiting for mutexes:

```
      flat  flat%   sum%        cum   cum%
    1131us 56.43% 56.43%     1131us 56.43%  sync.(*Mutex).Unlock
  873.30us 43.57%   100%   873.30us 43.57%  runtime.unlock (inline)
         0     0%   100%   630.20us 31.44%  bufio.(*Reader).Peek
         0     0%   100%   630.20us 31.44%  bufio.(*Reader).fill
         0     0%   100%   191.20us  9.54%  bytes.(*Buffer).ReadFrom
```

Blocked while answering requests:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%    0.05hrs  0.41%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
         0     0%     0%    0.05hrs  0.41%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
   0.03hrs  0.23%  0.23%    0.03hrs  0.23%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).Query
         0     0%  0.23%    0.03hrs  0.23%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*QueryPaginator).NextPage
   0.02hrs   0.2%  0.43%    0.02hrs   0.2%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).BatchGetItem
```

### 4 servers at 2800 requests/s, run 1: pass

`step-19-servers-4-rate-2800`

Processor time, by the function itself:

```
      flat  flat%   sum%        cum   cum%
    3870ms  6.41%  6.41%     3870ms  6.41%  github.com/aws/smithy-go/io.(*RingBuffer).Write
    2770ms  4.59% 11.01%     9820ms 16.28%  encoding/json.(*Decoder).readValue
    2740ms  4.54% 15.55%     2740ms  4.54%  internal/runtime/syscall/linux.Syscall6
    1840ms  3.05% 18.60%     1840ms  3.05%  addMulVVWx
    1470ms  2.44% 21.03%     1690ms  2.80%  encoding/json.unquoteBytes
    1320ms  2.19% 23.22%     1330ms  2.20%  encoding/json.stateInString
    1320ms  2.19% 25.41%     1330ms  2.20%  runtime.nextFreeFast (inline)
    1190ms  1.97% 27.38%     6350ms 10.53%  runtime.mallocgcSmallScanNoHeader
    1050ms  1.74% 29.12%     1300ms  2.15%  encoding/json.(*decodeState).rescanLiteral
     920ms  1.52% 30.65%      920ms  1.52%  runtime.memmove
```

Processor time, with the functions it calls:

```
      flat  flat%   sum%        cum   cum%
     0.04s 0.066% 0.066%     19.54s 32.39%  encoding/json.(*Decoder).Decode
     0.01s 0.017% 0.083%     12.06s 19.99%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
     0.02s 0.033%  0.12%     10.38s 17.21%  encoding/json.(*decodeState).unmarshal
     0.02s 0.033%  0.15%     10.32s 17.11%  encoding/json.(*decodeState).value
     0.05s 0.083%  0.23%     10.29s 17.06%  encoding/json.(*decodeState).object
     0.15s  0.25%  0.48%     10.29s 17.06%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
     2.77s  4.59%  5.07%      9.82s 16.28%  encoding/json.(*Decoder).readValue
     0.52s  0.86%  5.93%      9.64s 15.98%  runtime.mallocgc
     0.32s  0.53%  6.46%      9.46s 15.68%  encoding/json.(*decodeState).objectInterface
     0.08s  0.13%  6.60%      9.39s 15.56%  encoding/json.(*decodeState).valueInterface
     0.02s 0.033%  6.63%      9.28s 15.38%  encoding/json.(*decodeState).arrayInterface
     1.19s  1.97%  8.60%      6.35s 10.53%  runtime.mallocgcSmallScanNoHeader
     0.03s  0.05%  8.65%      5.23s  8.67%  encoding/json.(*Decoder).refill
         0     0%  8.65%      5.08s  8.42%  github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue.UnmarshalMap
         0     0%  8.65%      5.04s  8.35%  github.com/Schiffer116/skipli/api/internal/auth.(*TokenVerifier).Verify
```

Heap allocated since the server started:

```
      flat  flat%   sum%        cum   cum%
  110.45GB 33.81% 33.81%   131.41GB 40.22%  encoding/json.(*decodeState).objectInterface
   41.51GB 12.71% 46.51%    41.62GB 12.74%  encoding/json.(*Decoder).refill
   22.36GB  6.84% 53.36%   275.45GB 84.30%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
   17.42GB  5.33% 58.69%    24.40GB  7.47%  github.com/aws/aws-sdk-go-v2/service/dynamodb.awsAwsjson10_deserializeDocumentAttributeMap
   14.82GB  4.54% 63.22%    14.82GB  4.54%  encoding/json.unquote (inline)
```

Waiting for mutexes:

```
      flat  flat%   sum%        cum   cum%
  326.40us   100%   100%   326.40us   100%  runtime.unlock (inline)
         0     0%   100%   326.40us   100%  bufio.(*Reader).Peek
         0     0%   100%   326.40us   100%  bufio.(*Reader).fill
         0     0%   100%   156.90us 48.07%  bytes.(*Buffer).ReadFrom
         0     0%   100%   156.90us 48.07%  crypto/tls.(*Conn).Read
```

Blocked while answering requests:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%    291.56s  7.01%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
         0     0%     0%    291.56s  7.01%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
   162.97s  3.92%  3.92%    163.25s  3.92%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).Query
         0     0%  3.92%    163.25s  3.92%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*QueryPaginator).NextPage
   143.53s  3.45%  7.37%    143.64s  3.45%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).BatchGetItem
```

### 4 servers at 3000 requests/s, run 1: pass

`step-20-servers-4-rate-3000`

Processor time, by the function itself:

```
      flat  flat%   sum%        cum   cum%
     4.36s  6.41%  6.41%      4.36s  6.41%  github.com/aws/smithy-go/io.(*RingBuffer).Write
     3.55s  5.22% 11.63%      3.55s  5.22%  internal/runtime/syscall/linux.Syscall6
     2.92s  4.29% 15.93%     10.59s 15.57%  encoding/json.(*Decoder).readValue
     2.35s  3.46% 19.38%      2.35s  3.46%  addMulVVWx
     1.73s  2.54% 21.93%      2.05s  3.01%  encoding/json.unquoteBytes
     1.65s  2.43% 24.35%      1.69s  2.49%  runtime.nextFreeFast (inline)
     1.41s  2.07% 26.43%      1.67s  2.46%  encoding/json.(*decodeState).rescanLiteral
     1.34s  1.97% 28.40%      6.94s 10.21%  runtime.mallocgcSmallScanNoHeader
     1.26s  1.85% 30.25%      1.28s  1.88%  encoding/json.stateInString
     1.13s  1.66% 31.91%      1.13s  1.66%  runtime.memmove
```

Processor time, with the functions it calls:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%     21.49s 31.60%  encoding/json.(*Decoder).Decode
     0.01s 0.015% 0.015%     13.24s 19.47%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
     0.02s 0.029% 0.044%     11.96s 17.59%  encoding/json.(*decodeState).unmarshal
     0.10s  0.15%  0.19%     11.93s 17.54%  encoding/json.(*decodeState).object
     0.01s 0.015%  0.21%     11.93s 17.54%  encoding/json.(*decodeState).value
     0.11s  0.16%  0.37%     11.46s 16.85%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
     0.33s  0.49%  0.85%     10.70s 15.74%  encoding/json.(*decodeState).objectInterface
     0.16s  0.24%  1.09%     10.63s 15.63%  encoding/json.(*decodeState).valueInterface
     2.92s  4.29%  5.38%     10.59s 15.57%  encoding/json.(*Decoder).readValue
     0.03s 0.044%  5.43%     10.49s 15.43%  encoding/json.(*decodeState).arrayInterface
     0.56s  0.82%  6.25%     10.35s 15.22%  runtime.mallocgc
     1.34s  1.97%  8.22%      6.94s 10.21%  runtime.mallocgcSmallScanNoHeader
     0.01s 0.015%  8.24%      6.23s  9.16%  github.com/Schiffer116/skipli/api/internal/auth.(*TokenVerifier).Verify
     0.01s 0.015%  8.25%      6.20s  9.12%  github.com/golang-jwt/jwt/v5.Parse
         0     0%  8.25%      6.16s  9.06%  github.com/golang-jwt/jwt/v5.(*Parser).Parse (inline)
```

Heap allocated since the server started:

```
      flat  flat%   sum%        cum   cum%
  133.17GB 33.87% 33.87%   158.41GB 40.29%  encoding/json.(*decodeState).objectInterface
   49.91GB 12.69% 46.56%    50.03GB 12.72%  encoding/json.(*Decoder).refill
   26.95GB  6.85% 53.41%   331.87GB 84.40%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
   20.96GB  5.33% 58.74%    29.36GB  7.47%  github.com/aws/aws-sdk-go-v2/service/dynamodb.awsAwsjson10_deserializeDocumentAttributeMap
   17.87GB  4.54% 63.29%    17.87GB  4.54%  encoding/json.unquote (inline)
```

Waiting for mutexes:

```
      flat  flat%   sum%        cum   cum%
  347.70us   100%   100%   347.70us   100%  runtime.unlock (inline)
         0     0%   100%   347.70us   100%  bufio.(*Reader).Peek
         0     0%   100%   347.70us   100%  bufio.(*Reader).fill
         0     0%   100%   347.70us   100%  bytes.(*Buffer).ReadFrom
         0     0%   100%   347.70us   100%  crypto/tls.(*Conn).Read
```

Blocked while answering requests:

```
      flat  flat%   sum%        cum   cum%
         0     0%     0%    402.80s  8.01%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).get
         0     0%     0%    402.80s  8.01%  github.com/Schiffer116/skipli/api/internal/board.(*Handler).read
   222.28s  4.42%  4.42%    222.67s  4.43%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).Query
         0     0%  4.42%    222.67s  4.43%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*QueryPaginator).NextPage
   200.91s  4.00%  8.42%    201.07s  4.00%  github.com/aws/aws-sdk-go-v2/service/dynamodb.(*Client).BatchGetItem
```
