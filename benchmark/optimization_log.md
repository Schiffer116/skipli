# Optimization log

What was tried to make one API server do more, including what did not help.
Newest last. The server is a c7g.medium: 1 core, 2 GB.

Figures are estimates from `benchmark/compare_revisions.sh` on one core of an
x86 laptop, with a DynamoDB stand-in over TLS, until a run on the real server
confirms them. The requests are those of `workload.js`, 64 in progress at once.
Medians of 6 measurements each.

**Noise:** in three comparisons of a revision with itself, the medians of
processor time and requests/s differed by at most 1.5% and p99 by 3%, and
benchstat called two of these differences significant. So a gain under 3% is
not taken as one. Single measurements vary by 5%. When another program uses the
same core, requests/s and response times suffer (once by 30%) while processor
time per request hardly changes, so that is the figure to judge by.
Allocations and DynamoDB units do not vary.

## Start (6a8087a)

About 550 requests/s, 1,760 us of processor time per request, p95 154 ms, p99
174 ms, 33 MB of memory, 3.04 read and 0.19 write units per request.

| Request | Share | Processor time | Allocations | Memory | Read units | Write units |
|---|---|---|---|---|---|---|
| Open a board | 49/63 | 1,510 us | 5,171 | 483 KB | 3.5 | 0 |
| Edit a task | 12/63 | 388 us | 1,290 | 134 KB | 1 | 1 |
| Board list | 1/63 | 868 us | 3,357 | 315 KB | 7.5 | 0 |
| Profile | 1/63 | 184 us | 503 | 54 KB | 0.5 | 0 |

The requests by themselves leave out the network and its encryption, which the
whole server includes.

## Kept: collect garbage less often on a server

A server holds about 4 MB between requests and allocates 480 KB to open a
board, so Go's default (collect when the heap has doubled) collects many times
a second. `GOGC` alone, one comparison of four measurements each:

| GOGC | Processor time | Requests/s | Memory |
|---|---|---|---|
| 100 (default) | 1,690 us | 570 | 34 MB |
| 400 | 1,310 us | 735 | 72 MB |
| **800** | 1,245 us | 775 | 130 MB |
| 1600 | 1,220 us | 790 | 240 MB |
| off, limited to 1,500 MB | 1,420 us | 680 | 890 MB |

800 with a limit of 1,500 MB was built: 1,700 -> 1,274 us (-25%), 568 -> 754
requests/s (+33%), p99 167 -> 125 ms. 1600 adds under 3% for twice the memory.
Without collections the heap keeps growing into memory the system must first
hand out, which costs more than collecting; the measurement is too short to
show how that settles.

The gain was not seen with many people connected: a review held 10,000 and
20,000 WebSockets open on either revision and measured 290 against 270 and 222
against 216 requests/s, one measurement each. The server also held more memory
after the load, 1,478 MB instead of 714 MB at 10,000 sockets, which is close to
the limit of 1,500 MB.

## Kept: check membership in the board's own Query

Opening a board first asked whether the caller is a member, then read the whole
partition, which holds every member. Now only the second. 1,288 -> 1,193 us
(-7%), 744 -> 806 requests/s (+8%); an open uses 3 read units instead of 3.5,
the mix 2.65 instead of 3.04. p99 rose from 122 to 133 ms at full load, p95
stayed at 112 ms.

An outsider who asks for a board now costs the pages of its Query up to the
board item (2.5 read units for a board of 50 tasks) instead of two small reads
(1). They get nothing of it.

## Since January 2027: measured with realistic traffic

Everything above was measured with 50 users, each with two boards of 50 tasks.
That misled twice: keeping verified tokens looked like 17% and is close to
nothing with many users, and fewer garbage collections gained nothing with
10,000 open WebSockets. `compare_revisions.sh` now sends the traffic described
in `api/internal/workload/settings.json`: 5,000 users with 10,000 boards, from
empty to 6,000 tasks. `WORKLOAD=small` is the traffic from before.

d6e5d0b does about 400 requests/s with it, at 2,400 us of processor time per
request, p95 235 ms, p99 515 ms, about 240 MB of memory, 10.2 read and 0.21
write units per request. The laptop ran on its battery, so compare these with
each other and not with the figures above.

**Noise:** d6e5d0b against itself, 6 measurements each: processor time differed
by 0.7%, requests/s by 1.3%, p95 by 2%, p99 by 2.4%, memory by 12%, DynamoDB
units not at all. A measurement during which other programs take more than 10%
of the core is repeated, up to twice.

How the figures move when one setting changes to its small value, or to its
`variation` (medians of 4 measurements):

| Setting changed | Requests/s | Processor time | p99 | Read units | Memory |
|---|---|---|---|---|---|
| none | 402 | 2,393 us | 528 ms | 10.2 | 213 MB |
| `boardSizes`: all of 50 tasks | +45% | -31% | -37% | -24% | -38% |
| `users`: 50 | +36% | -26% | -36% | -24% | -19% |
| `requestShares`: 30 edits per 63 requests, not 12 | +19% | -20% | -24% | -27% | +16% |
| `vocabulary`: one word | +13% | -12% | -14% | 0 | +22% |
| `sockets`: 4,000 | -11% | +12% | +4% | 0 | +533% |
| `boardsPerUser`: 4 | -11% | +11% | +74% | +11% | +51% |
| `descriptionLengths`: all of 120 bytes | +7% | -10% | -9% | -10% | +16% |
| `returningShare`: 1 | +4% | -6% | -16% | -7% | +7% |
| `boardPopularity`: even | -5% | +4% | +2% | 0 | +27% |
| `membersPerBoard`: 1 | +3% | -3% | -49% | -48% | +33% |
| `escapedShare`: 0 | +1% | -2% | +1% | 0 | +14% |

- The sizes of boards matter most, and they are a guess. A few large boards
  make most of the read units and the slowest answers.
- 50 users have only 100 boards, too few for one of the largest, which explains
  part of that row. `returningShare` draws other users and so other boards; the
  API keeps nothing between requests that it could save.
- A change to what the server keeps per user or per board has to be measured
  with `returningShare` and `sockets` at more than one value.
- Memory varies too much between measurements to read anything but the
  WebSockets' row from it.
