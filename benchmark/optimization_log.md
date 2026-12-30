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
