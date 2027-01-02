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

## Not kept: edit a task without reading it first

An edit read the task to learn which card it is in now, then wrote it. The
write already fails when the task isn't where the change saw it, so only then is
it searched for. 671 -> 643 us (-4%), 1,397 -> 1,460 requests/s (+4%); an edit
by itself 390 -> 288 us, 1,290 -> 885 allocations, and 0.5 read units instead
of 1, all with the traffic from before January 2027.

A task that a teammate has moved costs one failed write more than before, 1
write unit. The search for it reads consistently at once, for twice the read
units, as an edit right after a move would otherwise be refused as gone.

With realistic traffic, against c42f173, the server gains nothing that can be
measured: 2,830 -> 2,807 us (p=0.49), 334 -> 336 requests/s (p=0.36), p99 the
same. p95 fell from 153 to 137 ms (p=0.02), but single measurements of it vary
by 9%. 11.39 -> 11.29 read units per request, write units unchanged at 0.22, as
this traffic edits no moved tasks. An edit by itself still takes 384 -> 284 us
(-26%) and 1,298 -> 890 allocations. Edits are 12 of 63 requests, so that is
some 19 us of the average request, under 1%.

## Not kept: profile-guided build

A build guided by a processor profile of opening boards and editing tasks:
620 -> 627 us, no difference (p=0.09). Little of the time is in the API's own
code. This entry and the next two were measured with tokens remembered as well,
which has since been taken out of this sequence.

## No option of the SDK saves anything

Response checksums, endpoint discovery, account endpoints, clock correction,
retries and a fixed endpoint, each switched off by itself: a call stays at 47
us without the network, within 1 us. That cost is the SDK building, signing and
cloning each request; two calls are about a fifth of the average request.

## Not kept: Go 1.27

Its rewritten compression made no difference: 526 -> 522 us (p=0.18), the same
requests/s and memory.

## Not kept: compress with klauspost/compress

Compression was the largest single cost left, 15% of the processor time, most
of it in building code tables for each answer. This library's encoder needs
half the time for a board's answer (43 -> 22 us by itself) and makes it 5%
smaller. 618 -> 566 us (-8%), 1,527 -> 1,660 requests/s (+9%), p99 76 -> 72 ms.
That was with the traffic from before January 2027.

With realistic traffic, against 5edeea1: 1,859 -> 1,824 us (-1.9%, p=0.03), 487
-> 494 requests/s (p=0.42), p95 and p99 the same, answers 5.5% smaller. Three of
four opens are now answered with 304 and no body, so little is left to compress.
That is under 3%, and not worth a dependency.

## Where the processor time goes (5edeea1)

A profile of 20 seconds under the realistic traffic, late in a run of 15,000
requests, with each request labelled by its kind. The requests that come with an
open, for its WebSocket and `/presence`, are listed by themselves.

| Request | Share | | Activity | Share |
|---|---|---|---|---|
| Open a board | 54% | | DynamoDB: the SDK builds and signs calls | 16% |
| WebSocket: connect, hold, leave | 20% | | DynamoDB: HTTP and encryption | 15% |
| `/presence` | 8% | | Decode the board | 14% |
| Edit a task | 5% | | Check tokens | 12% |
| Board list | 2% | | Compress answers | 9% |
| Of no single request | 11% | | HTTP server | 8% |
| | | | DynamoDB: decode other answers | 7% |
| | | | Collect garbage | 4% |
| | | | Encode the board as JSON | 4% |
| | | | Send presence and changes | 3% |

An open makes five DynamoDB calls: two for the board, two to connect the
WebSocket (is the person a member, and their name) and one for `/presence` (is
the person a member). Each of its three requests checks the token's signature.

## Memory: open WebSockets, not a leak, but for one small one

The profile above came with 1.5 GB of the server's 2 GB in use, and rising. So
dev was followed through 40,000 requests, in which everyone left twice (MB;
"in use" is after a garbage collection):

| Requests | WebSockets | Goroutines | In use: heap | stacks | From the system |
|---|---|---|---|---|---|
| 0 | 0 | 7 | 1.5 | 0.3 | 21 |
| 4,000 | 2,276 | 2,419 | 51 | 39 | 597 |
| 12,000 | 4,552 | 4,695 | 89 | 76 | 1,468 |
| 20,000 | 4,917 | 5,060 | 92 | 82 | 1,469 |
| all left | 0 | 143 | 12 | 1 | 1,256 |
| 40,000 | 4,917 | 5,050 | 91 | 82 | 1,472 |
| all left | 0 | 133 | 12 | 1 | 1,251 |

- It levels off once each of the workload's 5,000 users has a WebSocket. In the
  workload nobody closes one without opening another.
- An open WebSocket holds about 32 KB: 16 KB of heap, half of it the buffers of
  its HTTP connection, and 16 KB of stack.
- The rest is garbage: a server collects when it holds nine times what is in use,
  or 1,500 MB. 4,500 WebSockets are enough to reach that. It is a limit, not a need.
- The server gives memory back slowly. 90 seconds after everyone had left, without
  any request, it still held 1,499 MB. After a forced collection and some 10
  seconds of new requests it was down to 898 MB.
- One real leak: about 650 bytes for every different board ever opened over a
  WebSocket. Fixed by itself.

More WebSockets cost processor time, as each collection goes through all of them
and comes sooner:

| WebSockets | In use | Processor time per request | Requests/s |
|---|---|---|---|
| 2,300 to 3,700 | 90 to 146 MB | 2,062 us | 453 |
| 8,700 to 9,600 | 296 to 348 MB | 2,318 us | 399 |
| 14,600 to 14,800 | 487 to 527 MB | 2,673 us | 345 |
| 19,700 to 19,800 | 660 to 694 MB | 3,195 us | 286 |
| 24,900 to 25,000 | 827 to 857 MB | 3,685 us | 248 |

One measurement of 4,000 requests each. 25,000 fit, with a peak of 1,527 MB. By
the 32 KB, some 40,000 would leave no room for garbage under the 1,500 MB. The
processor is the limit long before: at one request in 10 seconds per person, 400
requests/s are 4,000 people.

## Kept: one read when a WebSocket connects

Connecting read the membership, then the name. One `BatchGetItem` now reads both.
Someone who turns out not to be a member, or an answer that is not complete, goes
through the two reads from before. Read units are the same for members; an
outsider's attempt costs about 2 instead of 1, and one call more.

While DynamoDB refuses reads, connecting takes longer, as the SDK tries each call
several times:

| DynamoDB refuses | Before | After |
|---|---|---|
| Every read | 500 after 3 calls and 3.2 s | 500 after 6 calls and 5.6 s |
| Only the combined read | let in after 2.6 s | let in after 5.4 s |

With realistic traffic, against 1cfbad7, 8 measurements each at full load: 926 ->
865 us (-6.6%), 970 -> 1,040 requests/s (+7.2%), connecting a WebSocket 35%
faster. An earlier comparison of 12 gave -5.8% and +6.6%. The laptop was twice as
fast as on the days before, so only the differences compare.

p95 rose by 11% in the same comparison, 56 -> 62 ms. That comes from how full load
is measured: 64 requests are always in progress, and p95 leaves out connecting the
WebSocket and `/presence`. Connecting takes less of each turn, so more of the 64 are
requests whose time counts, and they wait for each other:

| Mean per request, full load | Before | After |
|---|---|---|
| The request, which p95 is taken of | 31.6 ms | 34.2 ms |
| Its WebSocket | 20.8 ms | 13.6 ms |
| Its `/presence` | 13.0 ms | 13.5 ms |
| Together | 65.3 ms | 61.2 ms |

So p95 was also compared at a fixed rate, the same for both. No clear change in
p95 at a fixed rate; the measurement can't exclude a few milliseconds either way:

| Requests/s | Requests | Measurements each | p95 |
|---|---|---|---|
| 600 | one stretch | 6 | median +31% (p=0.18) |
| 700 | one stretch | 16 | median +18% (p=0.02) |
| 700 | the same stretch again | 8 | median -24% (p=0.65) |
| 700 | eight stretches | 2 of each | mean 39 -> 36 ms, lower in five, higher in three |
| 800 | one stretch | 6 | median +15% (p=1.0) |

The mean of the eight stretches rests on one slow measurement of 96 ms before the
change. p95 and p99 depend on a few very large boards, and on which of them happen
to meet. Processor time was about 4% less at 700 requests/s, beside the 6.6% at full
load.

## Kept: collect garbage from 1,200 MiB, as an overloaded server runs out of memory

Two API processes restarted in the AWS run of 2026-12-31, each as an overloading
step began. One server had 99% of its memory in use two seconds before. **That it
ran out of memory is very likely, not proven:** the log of its operating system was
not kept.

Locally it is proven. A c7g.medium leaves some 1,528 MiB (1,602 MB) to the API, by
an estimate from the memory in use while idle in that run. With that as the limit
of its control group, up to 2,400 requests at once and a new connection for each
person in every burst of 7 seconds, Linux killed the API for lack of memory:

| Build and boards | Limit of Go | Result |
|---|---|---|
| 565c57d as on AWS, realistic | 1,500 MiB | killed in burst 4 |
| the same without profiling | 1,500 MiB | killed in burst 3 |
| 1cfbad7, realistic | 1,500 MiB | killed in burst 11 |
| 565c57d, all boards of 50 tasks, with and without profiling | 1,500 MiB | 12 bursts, peak 1,512 and 1,529 MB |
| 1cfbad7, realistic | 1,200 MiB | 12 bursts, peak 1,295 MB |
| 53d4623 with this change, realistic | 1,200 MiB | 12 bursts, peak 1,318 MB |

The AWS run had boards of 50 tasks, which did not crash here. Buffers of a real
network may make the difference; that is a guess. One run each.

Go counts only its own memory, and may exceed the limit for a moment. Buffers of
connections and other memory of the system come on top. 1,500 MiB is 1,573 MB, so
30 MB were left for all of that; now it is 344 MB.

The cost, against 53d4623:

| | Requests/s | Processor time | p95 | Peak memory |
|---|---|---|---|---|
| Realistic traffic, 6 measurements each | 1,156 -> 1,159 | 766 -> 763 us | 57 -> 57 ms | 381 -> 375 MB |
| With 10,000 more WebSockets, 12 each | 968 -> 937 (-3%, p=0.04) | 954 -> 985 us (p=0.2) | 69 -> 67 ms | 1,364 -> 1,107 MB |

A comparison of 6 with the 10,000 WebSockets gave -9% requests/s and +7% processor
time, one of 5 no difference. So with that many people on one server expect to lose
a few percent, as their WebSockets leave less room for garbage.

Fewer requests at once do not lower the memory: 128 instead of 2,400, with the limit
of 1,500 MiB, peaked at 1,530 MB. But 491 instead of some 345 requests/s were
answered, with a p95 of 0.2 instead of 4 seconds.

## Kept: at most 128 requests at once on a server

An overloaded server took on everything, so everyone waited for seconds and it
answered fewer requests than it can. Above 128 in progress it now answers 503 with
`Retry-After: 1` at once. An open WebSocket counts only until it is connected, and
`GET /api/health` never. A request counts only once all of it has arrived.

12 seconds at each rate, from up to 2,400 people at once, each waiting for their
answer; one run each. An open whose WebSocket or `/presence` was refused still counts
as answered, and is less work than a whole one, so at 2,000 and above the bound gains
less than the table shows:

| Offered | Bound | Answered per second | p95 | Refused requests | Opens without live updates |
|---|---|---|---|---|---|
| 800/s | none | 793 | 79 ms | 0 | 0 |
| | 128 | 795 | 68 ms | 0 | 0 |
| 1,000/s | none | 983 | 400 ms | 0 | 0 |
| | 128, two runs | 954, 962 | 148, 123 ms | 4%, 2% | 792, 422 |
| | 256 | 977 | 183 ms | 0.5% | 74 |
| | 512 | 953 | 416 ms | 1% | 119 |
| 2,000/s | none | 816 | 1,995 ms | none, 13,042 not sent | 0 |
| | 128 | 1,216 | 178 ms | 9,233 | 8,425 |
| | 256 | 1,216 | 340 ms | 9,097 | 9,118 |
| | 512 | 1,191 | 727 ms | 8,975 | 9,143 |
| 4,000/s | none | 748 | 2,414 ms | none, 37,613 not sent | 0 |
| | 128 | 1,303 | 186 ms | 32,163 | 11,873 |
| | 256 | 1,237 | 396 ms | 32,806 | 11,441 |
| | 512 | 1,221 | 799 ms | 32,732 | 11,495 |
| 8,000/s | 128 | 1,190 | 209 ms | 81,519 | 11,182 |

A 503 costs 25 us of processor time, about 3% of an answer: 1,000 refusals a second
take 2.5% of the core.

**The price:** refusals start at about 800/s, not only near 1,000/s. A review
measured the same rates again, one run each but for two at 1,000/s:

| Offered | No bound: answered per second, p95 | 128: answered per second, p95 | Refused |
|---|---|---|---|
| 800/s | 786, 128 ms | 775, 157 ms | 2.3% |
| 1,000/s | 808 and 727, 1.9 and 2.0 s | 952 and 939, 156 and 172 ms | 3.9% and 5.3% |
| 2,000/s | 728, 2.3 s | 1,207, 184 ms | 39% |

With under 1% of errors allowed, 800/s passes without the bound and fails with it, so
the Capacity that a Benchmark finds will be lower. 256 refuses fewer, but the real
server is slower than this laptop, so 256 at once would probably take it beyond 500
ms. The next Benchmark on AWS settles which of the two it is to be.

**A short crowd**, by the same review: 750/s, with 2,500/s for 4 seconds, and refused
people trying again as the app does; one run each. Without the bound up to 11,140
requests piled up and Linux killed the server for lack of memory, even with Go's limit
of 1,200 MiB. With it the server survived, p95 about 200 ms, but refused 7 to 22% of
the normal requests for some 22 seconds more. Without the app's retries, every 3
seconds after a refused WebSocket, that took 2 seconds.

**Time limits** came with the bound, as 128 requests that never end would keep everyone
out: 30 seconds for the headers, for each further part of a body and for each further
16 KB of an answer, and 2 minutes for a whole body and a whole answer. An open WebSocket has
none. Against #88, with both: 1,067 -> 1,065 requests/s, 827 -> 845 us (p=1.0), p95 58
-> 60 ms, 6 measurements each.

**A bound of memory** came with them: 64 MiB for all arriving bodies together, without
the first 4 KiB of each, so that a small one such as a sign-in always fits, and 16 KB of
headers for each request. With the 1,528 MiB an instance leaves, one run each:

| Unfinished requests, without an account | Before | After |
|---|---|---|
| 1,600 bodies of 1 MiB | killed | peak 906 MB, all others answered |
| 5,000 bodies of 1 MiB | not tried | peak 1,129 MB, all others answered |
| 1,600 times 1 MB of headers, one long or many short | killed | peak 379 and 426 MB, all others answered |
| 8,000 times 15 KB of headers, one long | not tried | peak 410 MB, all others answered |
| 4,000 times 15 KB of headers, many short | not tried | peak 1,290 MB, others time out at first |
| 8,000 times 15 KB of headers, many short | not tried | **killed** |

Short headers take some ten times the memory of their bytes. Only a limit of connections,
or something in front that passes on complete requests, stops the last one. The cost at
normal traffic, all of this against #88: 513 -> 511 requests/s, 1,758 -> 1,754 us, p95
116 -> 119 ms, 6 measurements each, none beyond the noise. The laptop was half as fast
as in the other tables.

At normal traffic the bound alone changes nothing: 1,151 -> 1,163 requests/s, 761 ->
771 us, p95 55 -> 54 ms, 6 measurements each, none of it beyond the noise.

## Kept: the app tries a lost WebSocket again at growing, random intervals

After a refused or lost WebSocket the app read the whole board, waited 3 seconds,
connected, and began again, for as long as it took. After a short crowd those tries kept
a server with the bound of 128 requests full, so it did not recover. Now the app waits
first, 1 to 2 seconds and twice as long each time up to 15 to 30, asks only who is
present, and connects if that is answered. Returning to the tab, or the connection coming
back, ends the wait.

350 requests/s, with 1,200/s for 4 seconds, from 5,000 people whose WebSockets try again
as the app's do; the server with the bound, in 1,528 MiB; 3 runs each, in turns:

| | Every 3 s | Growing waits |
|---|---|---|
| Normal requests refused, 0 to 9 s after the crowd | 21% | 17% |
| 9 to 18 s | 24% | 16% |
| 18 to 27 s | 24% | 10% |
| 27 to 36 s | 23% | 2% |
| People without live updates when the crowd ends | about 2,700 | about 2,400 |
| 34 s later | 3,600 to 4,000, still growing | 240 to 460 |
| Requests per second from trying again, 27 to 36 s after | 2,063 | 190 |

**Growing waits alone made it worse** (one run: 42% of the normal requests refused in the
36 s after the crowd, against 23%): each try still read the whole board, and the server
then often refused the WebSocket, so its work was thrown away. Asking who is present makes
the same checks for a small part of the work. Connecting first and asking only once refused
was no clearer (one run: 11.9% against 13.8%), and would leave an expired session to be
found by a failed try.

The laptop ran on battery, at half the speed of the earlier tables, so the rates are about
half of those of the crowd described for the bound, and the two are not comparable.

## Kept: an open board is loaded again until that succeeds

Once its WebSocket is open again the app loads the board, for what was missed. If a full
server refused that, the board stayed outdated while new changes kept arriving. Now it is
tried again after the same growing waits, and at once when the person returns. The crowd
of the entry before, 3 runs each, in turns:

| | Not tried again | Tried again |
|---|---|---|
| Boards a refused reload left outdated | 491, 530, 753 | 0 once the run ended, in all three |
| Normal requests refused, 0 to 9 s after the crowd | 17% | 18% |
| 27 to 36 s after | 1.9% | 1.4% |

The first row counts boards that were closed again meanwhile, too.

The same holds when changes overtook three loads in a row. The crowd run does not cover
that case; a test does.

**Open, for servers of our own only:** everyone whose connection comes back at the same
moment tries at the same moment, and the first wait spreads people over only one second;
a random wait after "online" and a first wait of 1 to 5 seconds should soften both.

## Cost of finding a WebSocket that died without closing

The app now expects an answer to its ping: one when a WebSocket opens, one every 5
minutes, and one when the person returns to a quiet connection. Not measured under load;
by count, an open board sends the 12 pings an hour it sent before, and each now brings one
more message back. On the public site that is one call to API Gateway per ping, and no
read or write of DynamoDB. A connection that doesn't answer costs two reads of who is
present, one WebSocket and one load of the board.

## A dead HTTP connection no longer holds up the new WebSocket

When the whole network died without closing, Chromium keeps using its HTTP/2 connection.
It checks it only when a request is made after 10 quiet seconds, and replaces it 10 seconds
after that. Giving a request up and sending it again changes nothing, as the next one uses
the same connection. A WebSocket has its own, so it is now opened when the question who is
present has no answer after 3 seconds. Seconds from the return to the board, in Chromium
through a tunnel that stops passing bytes, on local stand-ins behind HTTP/2:

| | Before | After |
|---|---|---|
| Live again | 13.2 | 6.2 to 6.4 |
| The missed change shows | 13.2 | 13.2 |
| Live again, if an HTTP answer came just before | median 62.0, worst not within 90 | 6.3, 6.3 |
| The missed change shows, in that case | median 61.9, worst not within 90 | 28.1, 28.2 |

The missed change needs the whole board over HTTP, so it still waits for the browser. That
request, and the question, are now given up after 15 seconds without an answer and sent
again. On Development, before the change, the missed change showed after 14.3.

The WebSocket may itself begin while the network is still dead, and then never get an
answer. It gives way to another once the question is answered, or is itself given up after 15
seconds without an answer, and is given up after 15 seconds of its own. Seconds until live
again, with the network dead for a while after the return, as median and worst of the runs:

| | Before | After |
|---|---|---|
| Dead for 8 s, connections begun meanwhile are never answered | 13.2, 13.2 (5 runs) | 13.5, 18.2 (5 runs) |
| Dead for 14 s, never answered | 35.2, 44.8 (3 runs) | 18.2, 18.4 (5 runs) |
| Dead for 20 s, never answered | 44.5 (1 run) | 22.7, 22.9 (3 runs) |
| Dead for 8 s, answered once the network is back | 13.2 (1 run) | 8.3 (1 run) |
| Dead for 20 s, answered once it is back | 20.1 (1 run) | 20.1 (1 run) |

What decides is whether Chromium's next HTTP connection begins while the network is still
dead. It begins after 13 seconds, or sooner when the laptop's network interfaces change, as
they did during these runs: then the question is never answered, and the last rule is what
helps. That happened in both 18-second runs of the first row, and in none of those before the
change, though once in an earlier run (not within 25).

## Kept, off by default: boards in the server's memory

With `BOARD_MEMORY=on` a server keeps the boards that people open. Opening one then
reads only the names of its members from the table, and an edit checks the membership in
memory. First of several steps: answers are still encoded and compressed for each open,
and WebSockets, presence, names, tokens and the board list still cost what they did.

Against 6098dbe, 6 measurements each. The left pair is the realistic traffic as it is,
which describes one of 26 servers. The right pair is that of a server alone
(`returningShare=0.98 servedShare=0.99`), which most opens find loaded:

| | Before | In memory | Before, alone | In memory, alone |
|---|---|---|---|---|
| Requests/s | 464 | 534 (+15%) | 493 | 604 (+23%) |
| Processor time | 1,935 us | 1,684 us (-13%) | 1,873 us | 1,531 us (-18%) |
| p95 | 128 ms | 113 ms | 122 ms | 90 ms |
| p99 | 171 ms | 170 ms (p=0.59) | 165 ms | 129 ms |
| Read units per request | 12.2 | 11.9 | 11.4 | 8.1 |
| Peak memory | 396 MiB | 589 MiB | 378 MiB | 816 MiB |

- A board is loaded with consistent reads, which cost twice as much. With 66% of the
  opens going to boards that were served before, that uses up nearly all the read units
  saved.
- One of the six measurements in the last column was disturbed by other programs.
- With the setting off, the four requests measured by themselves take the same time and
  the same units as before.

**The interface in front of the copies costs next to nothing.** They are kept behind
`copystore.Store`, so that something else than a map could keep them later. A lookup
among 7,000 boards takes 87 ns through it and 59 ns without, of which a part is noting
which board was used last. Turning a board of 75 tasks from JSON into objects at each
open, as a store outside the process would need, takes 212 us.

## Kept, off by default: finished answers of boards in memory

With `BOARD_MEMORY=on` a board is held as the text that the app gets, card by card,
instead of as objects. Its entity tag is made once per change. A card is compressed when
somebody first needs it, and kept so; an edit makes only its own card again.

Against the step before (6f085a4), memory on in both, 6 measurements each, on one core:

| | One of 26 servers | A server alone |
|---|---|---|
| Requests/s | 522 -> 557 (+7%) | 592 -> 733 (+24%) |
| Processor time | 1,728 -> 1,598 us (-7%) | 1,564 -> 1,242 us (-21%) |
| p95 | 114 -> 111 ms (p=0.13) | 93 -> 80 ms |
| Response per request | +10% | +12% |
| Peak memory | 593 -> 509 MiB | 845 -> 548 MiB |

- **Worse:** answers are some 10% longer, as each card is compressed by itself.
- **Rejected:** compressing every card when a board is loaded. One of 26 servers then
  took 9% more processor time than before, as 74% of the opens need no body.
- **The limit** counts a card's compressed text with its real length once there is one,
  and as long as the plain text until then. Of the realistic boards about 7,500 fit in
  350 MiB if all are compressed, about 5,200 if none is, and about 5,700 did as objects
  (calculated from 3,000 boards).
- **The interface in front of the copies** makes no difference that a whole server shows:
  1,285 us without it, 1,306 us with it (p=0.09), a server alone.

**What is still missing.** The prototype reached 1,331 requests/s at this step, a server
alone. Trial versions that leave out more calls to the table, unsafely and only to see
their price, gave these medians of 4 measurements, with 2,000 requests ahead of each as
for the prototype:

| | Requests/s | Processor time |
|---|---|---|
| This step | 650 | 1,412 us |
| and names from memory | 688 | 1,341 us |
| and WebSockets admitted from memory | 1,025 | 906 us |
| and a task edited without reading it first | 1,026 | 889 us |

So nearly all that can be had is in the step that takes names, WebSockets and presence
from memory. The step that edits without reading showed no clear gain here. What
separates the last line from the prototype is not explained. One profile of it has 19% of
the processor time in compressing cards for the first time and 13% in checking tokens,
which the step that remembers tokens takes away; the prototype still checked them here.

Firefox 157 and Chromium 155 read 120 compressed answers each, all equal to the plain
ones. Nothing was measured on AWS or on two cores.

## Kept, off by default: WebSockets, presence and names from memory

With `BOARD_MEMORY=on` a WebSocket is admitted, and who is present is told, by the board
in memory, and people's names are kept until they change. Opening a board that is held,
with its WebSocket and the question who is present, then asks the table nothing.

Against the step before (187ed11), memory on in both, 6 measurements each, on one core:

| | One of 26 servers | A server alone |
|---|---|---|
| Requests/s | 565 -> 860 (+52%) | 735 -> 1,156 (+57%) |
| Processor time | 1,571 -> 1,069 us (-32%) | 1,245 -> 807 us (-35%) |
| p95 | 106 -> 149 ms | 80 -> 99 ms |
| p99 | 148 -> 202 ms | 121 -> 178 ms |
| Read units per request | 11.9 -> 5.8 | 8.1 -> 2.3 |
| Peak memory | 510 -> 518 MiB | 539 -> 535 MiB |

- **Slower at the same number of requests at once.** The load generator keeps 64 requests
  going, and doesn't count connecting and asking who is present. Those took most of its
  time before, and now take little, so more of what it counts waits for the one core.
- **With 24 at once**, a server alone (4 measurements): 695 -> 1,125 requests/s, p95
  33 -> 47 ms. So this step answers more than the one before did with 64, and sooner.

## Kept: check a token's signature once on a server

A browser sends the same token until it expires, and checking its signature takes some
70 us of every request, also of those for a WebSocket and for who is present. A server now
remembers the SHA-256 of a token found valid, with its person and expiry. The expiry is
still checked every time. Lambda remembers nothing.

Realistic traffic, against c86f520, 8 measurements each:

| | One of 26 servers | A server alone |
|---|---|---|
| Requests/s | 464 -> 503 (+8%) | 475 -> 546 (+15%) |
| Processor time per request | 1,951 -> 1,763 us (-10%) | 1,925 -> 1,665 us (-14%) |
| p95 | 132 -> 126 ms (p=0.28) | 119 -> 112 ms (p=0.08) |
| p99 | 168 -> 168 ms | 166 -> 151 ms |
| Peak memory | 387 -> 395 MiB (p=0.5) | 374 -> 376 MiB (p=0.7) |

- DynamoDB units and answers stay the same.
- It was left out before, as one of many servers was thought to gain close to nothing. With
  the realistic traffic it gains, because an open board sends three requests with one token.
- At most 40,000 tokens are remembered, in 10 MB (measured full). The traffic has 5,000
  people; with far more than 40,000 in an hour on one server the gain falls.
- If AWS withdrew a signing key, a token already found valid would be accepted until it
  expires, at most an hour after it was issued.

## Kept: one frame for all of a board's WebSockets, collected on crowded boards

A server encoded each live message again for every WebSocket, in a goroutine of its own,
and two messages of one board could overtake each other. Now it makes one frame, and
passes it to everyone in the order of the calls, without waiting for anybody. Only a
WebSocket whose system buffer is full gets a goroutine, and is closed if it takes nothing
for 5 seconds or 1 MiB waits for it.

A board with 8 or more WebSockets also collects its messages for 20 ms, and sends them in
one write. Who is present is then sent once, however often it changed.

On top of boards, names and presence in memory and remembered tokens (d2273aa), a server
alone. 8 measurements each for few, 5 for the others. `some` has 300 people and `many` 50,
both with `sockets=3000`, and 42 and 205 live messages per request:

| | Before | One frame for all | and collected on crowded boards |
|---|---|---|---|
| **Few**, the realistic traffic of a server alone: requests/s | 1,667 | 1,687 (p=0.34) | 1,687 |
| processor time per request | 546 us | 534 us (-2%) | 536 us |
| **Some**, 5 WebSockets a board on average: requests/s | 816 | 983 (+20%) | 1,109 (+36%) |
| processor time | 965 us | 773 us | 701 us |
| p95 | 99 ms | 80 ms | 77 ms |
| **Many**, 30 a board: requests/s | 275 | 404 (+47%) | 559 (+103%) |
| processor time | 2,672 us | 1,633 us | 1,233 us |
| p95 | 318 ms | 195 ms | 150 ms |

- With few listeners there is next to nothing to gain, and collecting adds nothing. So
  smaller boards get each message at once.
- With some and many, other work took 21 to 31% of the measured core, most likely the
  system receiving the many messages. It is the same for all three, but the processor time
  given here leaves it out.

**p95 at a fixed rate.** At full load p95 rose when WebSockets and presence came from
memory. That comes from full load: at 350 requests/s, as one of 26 servers, 8 measurements
each, it falls with every step:

| | dev (c86f520) | Finished answers, remembered tokens | and WebSockets, presence, names |
|---|---|---|---|
| p95 | 75 ms | 44 ms | 25 ms |
| p99 | 111 ms | 87 ms | 61 ms |
| Processor time | 2,119 us | 1,689 us | 1,147 us |

## Kept, off by default: short cards in memory compressed together

With `BOARD_MEMORY=on` each card was compressed by itself, and a card without tasks gets
hardly any shorter that way. Now cards that follow each other are compressed together, up
to about 4 KB of text. 200 cards without tasks, 18.4 KB, are sent as 5.7 KB; as one piece
they would be 5.4 KB.

Against the step before (9d6bc4c), memory on in both, 6 measurements each, on one core:

| | One of 26 servers | A server alone |
|---|---|---|
| Requests/s | 867 -> 895 (p=0.39) | 1,150 -> 1,147 |
| Kilobytes per answer | 2.74 -> 2.71 | 2.39 -> 2.35 |

So it costs and brings no speed. Groups of 16 KB made answers another 4% smaller, with no
clear change of speed (1,164 -> 1,198 requests/s, runs from 1,128 to 1,261). An edit would
compress four times as much again, so the groups stay at 4 KB.

## Kept: one WebSocket for all boards of a tab, on a server of our own

The app closed its WebSocket and opened another for each board, and then asked over HTTP
who is present. Now a server of our own names the board in each message. By that the app
knows that it can join the next board on the WebSocket it has, and that the server says by
itself who is present. On API Gateway nothing changes. The load generator acts likewise.

Against the step before (33c8c84), memory on in both, on one core:

| | Before | One WebSocket | |
|---|---|---|---|
| **People who have a WebSocket**, 1,000 people, 5,000 requests first: requests/s | 1,883 | 2,478 | +32% (p=0.002, n=6) |
| processor time per request | 479 us | 368 us | -23% |
| p95, p99 at full load | 55, 77 ms | 57, 83 ms | +3%, +8% |
| peak memory | 791 MiB | 604 MiB | -24% |
| **A server alone**, usual settings: requests/s | 1,681 | 1,788 | +6% (p=0.015, n=8) |
| processor time per request | 541 us | 508 us | -6% |
| **One of 26 servers**, usual settings: requests/s | 1,034 | 1,061 | no clear change (p=0.74, n=8) |

With the usual settings most people open their first board during the short measurement,
which needs a new WebSocket either way. A server that has run for a while is closer to the
first rows.

**10,000 WebSockets** besides the 1,000 people's: the process peaks at 1.1 to 1.25 GB,
against 0.62 to 0.67 GB without them, so about 55 KB each. That leaves some 0.8 GB of 2 GB
for the system, whose own buffers for the connections are not counted. Requests/s fall to
about 1,000, as each request then causes 44 live messages and not 4. Other work, most
likely the system receiving those messages, took 27% of the core in these runs, so that
speed is rough.
