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

Everything above was measured with 50 users, each with two boards of 50 tasks,
who only sent requests. That misled twice: keeping verified tokens looked like
17% and is close to nothing with many users, and fewer garbage collections
gained nothing with 10,000 open WebSockets. `compare_revisions.sh` now sends the
traffic described in `api/internal/workload/settings.json`: 5,000 users with
10,000 boards, from empty to 6,000 tasks. As in the app, opening a board also
connects a WebSocket and asks who is present, and most browsers already hold the
board. Neither counts as a request, so requests/s still gives the number of
people served. `WORKLOAD=small` is the traffic from before.

d6e5d0b does about 336 requests/s with it, at 2,790 us of processor time per
request, p95 154 ms, p99 306 ms, about 460 MB of memory, 11.4 read and 0.22
write units per request.

**Noise:** d6e5d0b against itself, 6 measurements each: processor time differed
by 0.5%, requests/s by 0.1%, p95 by 0.8%, p99 by 3.3%, memory by 2.4%, DynamoDB
units not at all; in earlier comparisons memory differed by up to 18%. A
measurement during which other programs take more than 10% of the core is
repeated, up to twice.

How the figures move when one setting changes to its small value, or to its
`variation` (medians of 3 measurements, so nothing under 5% means much):

| Setting changed | Requests/s | Processor time | p99 | Read units | Memory |
|---|---|---|---|---|---|
| none | 336 | 2,789 us | 287 ms | 11.4 | 466 MB |
| `liveShare`: no WebSocket or presence | +37% | -26% | +53% | -10% | -48% |
| `boardSizes`: all of 50 tasks | +34% | -24% | -28% | -22% | -21% |
| `requestShares`: 30 edits per 63 requests, not 12 | +34% | -24% | -11% | -28% | -27% |
| `users`: 50 | +21% | -18% | -22% | -22% | -61% |
| `unchangedShare`: no browser holds the board | -8% | +10% | +12% | 0 | 0 |
| `descriptionLengths`: all of 120 bytes | +7% | -7% | +1% | -9% | -6% |
| `boardsPerUser`: 4 | -7% | +6% | +91% | +10% | +12% |
| `returningShare`: 1 | +4% | -5% | -3% | -6% | 0 |
| `membersPerBoard`: 1 | +5% | -4% | -33% | -44% | -3% |
| `escapedShare`: 0 | +5% | -4% | +1% | 0 | -8% |
| `sockets`: 4,000 more | -4% | +4% | +7% | 0 | +179% |
| `vocabulary`: one word | 0 | -2% | -3% | 0 | -1% |
| `servedShare`: 0.99 | +3% | -1% | +2% | 0 | -4% |
| `boardPopularity`: even | +1% | 0 | +6% | 0 | -3% |

- The sizes of boards matter much, and they are a guess. A few large boards make
  most of the read units.
- 50 users have only 100 boards, too few for one of the largest, which explains
  part of that row. `returningShare` draws other users and so other boards.
- `servedShare` and `returningShare` do little here, as this API keeps nothing
  about boards or users between requests. Judge a change that does at several
  values of both, and of `sockets`.

The DynamoDB stand-in now answers after a delay (`databaseDelays`, about 2 ms).
It changes little at full load. Measured before opens brought a WebSocket: 2,409
us, 398 requests/s and p95 236 ms without it, 2,404 us, 399 requests/s and 239
ms with it. The core is busy either way, and requests wait far longer for the
core than for the database. Writes stopped by their condition count their units,
as DynamoDB charges them; the workload has none, so its figures are the same.

Results are saved since then. Two separate runs of d6e5d0b, four minutes apart,
differed by up to 1.7% in processor time per request, 2.3% in requests/s, 5.2%
in p95 and 4% in the time of a single request, and benchstat called several of
these significant. So `compare_results.sh` warns only above limits: 5% for
processor time and 10 to 20% for the other times. With cf46a1c as before and
0a65e46 as after, which lacks the two optimizations above, it warned of +29%
processor time and of the units and allocations. These runs were made before
opens brought a WebSocket. On another day a laptop may be faster or slower as a
whole; then compare the two revisions side by side.

**In CI** only counts can be judged, as machines there are shared and not equally
fast. `TestRequestUnits` already fails when a request uses other DynamoDB units.
Allocations hardly vary (0.1%) and could be compared with the target branch in
the same job, but they say little about speed: worth adding once a change has
slipped through, not before.

## Kept: decode a board's items in one pass

The SDK decodes a Query's answer into generic maps, then into attribute values;
the API then turned those into structs, reading each item twice. A decoder of
our own now replaces the SDK's for this one call, through its middleware; the
SDK still sends, signs, retries and makes the errors. Two versions:

| | Processor time | Requests/s | An open: allocations | memory |
|---|---|---|---|---|
| Before | 1,209 us | 794 | 4,818 | 446 KB |
| `encoding/json` into structs | 967 us | not usable, the machine was busy | 1,316 | 165 KB |
| **A scanner for this format** | 676 us (-44%) | 1,393 (+76%) | 927 | 204 KB |

The scanner is some 130 lines more than `encoding/json`, and was kept because
it nearly doubles the gain. It is checked against `encoding/json` by a fuzz
test. Afterwards its search for the end of each string was made simpler, which
took another 6% off an open and is not in the table.

The table was measured with `WORKLOAD=small`'s traffic, before the board hash.
With realistic traffic, against 3e8bfde: 2,865 -> 1,908 us (-33%), 324 -> 473
requests/s (+46%), p95 160 -> 119 ms, p99 314 -> 217 ms, 421 -> 362 MB of
memory, DynamoDB units unchanged. The share is smaller, as WebSockets and
presence are part of the work now, but more time is saved per request, as some
boards are large.
