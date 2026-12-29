# Sending a board only when it changed

Design for approval, 29 December 2026. Nothing is built.

## Recommendation

**Answer 304 when a hash of the finished response matches the one the browser holds. Do not build a stored version now.**

Now that responses are compressed, a stored version costs more in DynamoDB writes than it saves in reads: the Benchmark makes 24 edits per 100 board opens, and a version pays only below about 9. The hash saves the same data, adds no database units, and needs no migration and no change to the app.

## The design

**Server.** `GET /boards/{id}` runs `RequireMember` and reads the board as today. It hashes the JSON (SHA-256, 14 µs for 14 KB on a development machine) and sends:

- `ETag: W/"<hash>"`. It is weak because the gzip and plain bodies share it.
- `Cache-Control: private, no-cache`: the browser may keep the body, but must ask before each use.

If `If-None-Match` names the same hash, the answer is 304 with those headers and no body. `Vary: Accept-Encoding` stays, and `compression.go` already passes answers without a body.

**App.** No change. The browser keeps the body, sends `If-None-Match` and gives `fetch` a normal 200 with the kept body. I confirmed this in Chromium with a small test server. `fetchBoard` then lays Pending changes on top as today. The Offline copy cannot serve as the body for a 304, because it also holds Pending and live changes.

Older app versions benefit too. skipli-cli sends no `If-None-Match`, so it always gets the whole board.

**CloudFront and API Gateway.** Caching is disabled for `/api/*` and all viewer headers but Host are forwarded. AWS's documentation conflicts here: it lists `If-None-Match` as forwarded, but says conditional requests are "not supported" when cookies are forwarded, as ours are. This must be tested on Development first. If the header is lost, a CloudFront function can copy it to another header that the server also reads.

## Correctness

| Case | Result |
|---|---|
| Any board write, member change or profile rename | The hash covers the finished response, names included, so no write has to announce itself |
| Write that fails halfway, concurrent writes, read during a write | The hash describes exactly what was read. The next open compares again, so no copy is wrongly labelled for good |
| Boards that exist already | Nothing to migrate |
| New response format after a deployment | The hash changes by itself |
| Eventually consistent read | **Can miss a write from moments before**, as today. A 304 then confirms the same outdated board that a full answer would have sent. See question 1 |

## Units and cost

All figures are **estimates**, on demand, at the prices in `prices.json` and $0.072 per GB. An open costs 3.5 read units: access check 0.5, board 2.5, one member's name 0.5. The mix then gives 3.04 per request; 3.15 was measured. In the mix, 78% of requests open a board and 19% edit. **80% of opens find the board unchanged** (49 opens to 12 edits), if each edit falls between two opens and the browser still holds the board.

| | Today | Hash | Stored version |
|---|---|---|---|
| Read units, unchanged / changed open | 3.5 / 3.5 | 3.5 / 3.5 | 1.5 / 9 |
| Write units per edit | 1 | 1 | 4 |
| Read / write units per request | 3.15 / 0.20 | 3.15 / 0.20 | 2.76 / 0.77 |
| At 250,000 requests/s: DynamoDB, $/hour | 479 | 479 | about 760 |
| Data sent, $/hour | 73 to 227 | 15 to 45 | 15 to 45 |
| **Change from today, $/hour** | | **-59 to -181** | **+103 to +225** |

The data range is a 50-task board compressed to 1.5 KB (the Benchmark's repetitive text) or 4.5 KB (generated text with varied words). The capacity report's $700 per hour predates compression.

**Share of unchanged opens needed to pay off:**

- Hash: any.
- Stored version, against today: about 91% with 4.5 KB boards; never with 1.5 KB boards.
- Stored version, against the hash: never at this rate of edits; it wins below about 9 edits per 100 opens.

## If edits prove rare: the stored version

It would replace the hash behind the same `ETag`.

- **Place:** a `Version` number on the board's `META` item. A missing one counts as 0 and the first write creates it, so there is no migration.
- **Card and task changes:** the write and `ADD Version 1` go in one transaction, so a failure leaves neither. Deleting a card and cleaning up become transactions of up to 99 deletes, each advancing the version.
- **Board edits:** the same single update also advances the version. An invite becomes a transaction. Deleting a board first marks `META`, and a marked board is never answered as current. Favorites and personal order do not advance it, as the response omits them.
- **Concurrent writes:** they conflict on `META`, and the AWS SDK does not retry that. The server must retry, then answer 5xx so the app's Pending queue resends.
- **Check:** one strongly consistent read of `META`. If the version differs, read it again with `TransactGetItems`, *then* read the board with strong consistency, and label it with that earlier version. A plain read is unsafe: during a transaction it can show the new version while the board still shows old tasks. This is why a changed open costs 9 units.
- **Profile rename:** one transaction writes the name and advances up to 99 of the person's boards. The `Member` index lags, so each invite must also record the board on the invitee's profile, and the rename must fail and retry if that record changed.
- **Rollback:** older code would not advance versions, so the ETag needs a constant that changes on redeployment.

## Rejected alternatives

- **Version written after the change, without a transaction:** 2 write units, but a crash between the two leaves outdated copies called current. It still loses to the hash at 80%.
- **Version written before the change:** a read between the two labels the old board with the new version.
- **Version with an "in progress" mark:** safe, but 3 write units and a cleanup of abandoned marks.
- **Version advanced by DynamoDB Streams:** outdated copies are called current until the stream catches up.
- **The app sending the hash itself:** a second saved copy of each board, for the same saving.

## Risks

- CloudFront may drop `If-None-Match` (above). The result is today's behaviour, not a wrong answer.
- The browser's kept body outlives sign-out, while the Offline copy is deleted. Sign-out should answer `Clear-Site-Data: "cache"`; support must be checked in each browser. Another person still gets 403 from the server.
- Browsers may discard the body, and real use may differ from the Benchmark's 80%.
- DynamoDB remains the largest cost. Only caching (capacity report, change 3) would reduce it.

## Tests

- **Go:** an unchanged board gives 304 with headers and no body, also through the Lambda adapter; every kind of Board change, board edit, invite and rename gives 200; a non-member with a matching hash gets 403, and a deleted board 404.
- **End to end, local, then through CloudFront on Development:** open a board twice (304); edit it from skipli-cli (200, edit shown); rename a member; edit offline and reconnect; sign out and find no kept body.

## Pull requests

1. **API:** hash, 304 and headers, sign-out header, tests, and the CloudFront function only if Development shows it is needed.
2. **Benchmark:** `workload.js` sends `If-None-Match`; record data sent and the share of 304 answers; correct the capacity report's data cost.
3. **Stored version**, only if real use shows fewer than about 9 edits per 100 opens: first every write advances it, then, once that is deployed everywhere, the check uses it.

## Questions for the user

1. **Is a check as fresh as today's reads enough?** Strongly consistent reads would close the moment described above, but cost about $270 per hour more at the target, which exceeds the saving. I recommend yes.
2. **May the browser keep board contents on disk until sign-out,** as the Offline copy already does? I recommend yes.
3. **Is the Benchmark's 24 edits per 100 opens realistic?** If real use is mostly reading, the stored version becomes worthwhile.

Sources: AWS on [transaction isolation and cost](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/transaction-apis.html), [CloudFront request headers](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/RequestAndResponseBehaviorCustomOrigin.html) and [cookies](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/Cookies.html).
