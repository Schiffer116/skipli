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

## Kept: edit a task without reading it first

An edit read the task to learn which card it is in now, then wrote it. The
write already fails when the task isn't where the change saw it, so only then is
it searched for. 671 -> 643 us (-4%), 1,397 -> 1,460 requests/s (+4%); an edit
by itself 390 -> 288 us, 1,290 -> 885 allocations, and 0.5 read units instead
of 1. A task that a teammate has moved costs one failed write more than before
and one small read less.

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

## Kept: compress with klauspost/compress

Compression was the largest single cost left, 15% of the processor time, most
of it in building code tables for each answer. This library's encoder needs
half the time for a board's answer (43 -> 22 us by itself) and makes it 5%
smaller. 618 -> 566 us (-8%), 1,527 -> 1,660 requests/s (+9%), p99 76 -> 72 ms.
It is one more dependency, for one import; it does not depend on the changes
before it.

## Kept: decode a board straight into its cards

Opening a board filled a 32 KB copy buffer, a list of items and a list of tasks,
all thrown away, and sorted all tasks together. Now each item goes to its card
as it is decoded, each card's tasks are sorted by themselves, and the copy
buffer is reused. 552 -> 523 us (-5%), 1,708 -> 1,798 requests/s (+5%), medians
of 12; an open by itself 286 -> 242 us with 133 KB allocated instead of 199 KB. Depends on
decoding a board's items in one pass.

## Not kept: read a single profile with GetItem

A board with one member, and the profile page, need one profile, for which
GetItem is a simpler call than BatchGetItem: 437 -> 428 us (-2%, p=0.03),
requests/s within the noise (p=0.09). Boards with several members would gain
nothing.

## Not kept: read plain attribute values without the general scanner

A shortcut for `{"S":"..."}` without escapes: an open by itself -5%, the server
436 -> 422 us (-3.2%) and requests/s +3.2% (p=0.02). That is at the edge of the
noise, for a second way to read the same text.

## Running total

All of the kept changes above against the start: 1,741 -> 531 us (-69%), 552 ->
1,770 requests/s (3.2 times), p99 171 -> 70 ms, 34 -> 111 MB of memory, 3.03 ->
2.56 read units per request, write units unchanged at 0.19. Medians of 7, with
other programs running on the other cores.

## Proposed, not built: DynamoDB calls without the SDK's request pipeline

A prototype builds, signs and sends the workload's four kinds of call itself,
through the SDK's own HTTP client and credentials, and leaves every call that
does not succeed at once to the SDK. 435 -> 289 us (-34%), with tokens remembered as well.
Its signatures equal the SDK's in a test.

## Proposed, not built: remember members' names

Opening a board reads its members' names each time. Without that read: 440 ->
342 us (-22%) and 2.56 -> 2.18 read units; on top of the prototype above, 286
-> 251 us (-12%). These are upper limits, as they never read a name, and were also
measured with tokens remembered.

## Undecided: check a token's signature once

A browser sends the same token until it expires, and checking its signature
takes about 80 us of every request. Here tokens found valid are remembered by
their hash, at most 10,000; the expiry is still checked every time.

The gain depends on how often a server sees the same token again:

| Different tokens | Processor time |
|---|---|
| 50 (the measurement's own) | 531 -> 434 us (-18%) |
| 17,000 | -7% |
| 40,000 | 1,024 -> 1,005 us (-2%) |

The last two rows are from a review. Behind
several servers almost nothing should be left, as the requests of one person
are spread over them. It stands at the end, by itself, and is in no total.

If AWS withdrew a signing key, a token already found valid would be accepted
until it expires, at most an hour after it was issued.
