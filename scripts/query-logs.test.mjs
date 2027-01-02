// Runs query-logs on a local log, and with a substitute for the AWS CLI.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { delimiter, join } from "node:path";
import { after, test } from "node:test";
import { fileURLToPath } from "node:url";

const script = fileURLToPath(new URL("query-logs", import.meta.url));
const directory = mkdtempSync(join(tmpdir(), "query-logs-"));
after(() => rmSync(directory, { recursive: true }));

const board = "0b6f8f5e-2c3a-4f7e-9a51-1f2d3c4b5a69";
const request = "5b6f8f5e-2c3a-4f7e-9a51-1f2d3c4b5a69";
const run = "7b6f8f5e-2c3a-4f7e-9a51-1f2d3c4b5a69";
const now = Date.now();
const at = (secondsAgo) => new Date(now - secondsAgo * 1000).toISOString();
const line = (secondsAgo, level, msg, fields) =>
  JSON.stringify({ time: at(secondsAgo), level, msg, ...fields });
const answered = (ms, fields) => ({ status: 200, ms, aws_calls: 2, aws_ms: ms / 2, aws_retries: 0, ...fields });

const log = [
  "go run ./cmd/skipli",
  line(7200, "ERROR", "failed to get board", { error: "timeout", board_id: board }),
  line(50, "INFO", "request", answered(20, { route: "GET /boards/{id}", board_id: board, request_id: request, lambda_request_id: run })),
  // The same log may hold times of another zone.
  line(40, "INFO", "broadcast", { type: "change", board_id: board, request_id: request }).replace(
    at(40), new Date(now - 40_000 + 7 * 3_600_000).toISOString().replace("Z", "+07:00")),
  line(30, "INFO", "request", answered(900, { route: "GET /boards", request_id: "another" })),
  line(20, "ERROR", "request", answered(5, { route: "GET /me", status: 500 })),
  line(10, "ERROR", "request", answered(6, { route: "GET /me", status: 500 })),
  line(5, "WARN", "failed to send", { error: "GoneException" }),
];
const local = join(directory, "api.log");
writeFileSync(local, log.join("\n") + "\n");

function query(args, options = {}) {
  const { status, stdout, stderr } = spawnSync(script, args, { encoding: "utf8", ...options });
  return { status, stderr, lines: stdout.split("\n").filter(Boolean) };
}
const messages = ({ lines }) => lines.map((text) => JSON.parse(text).msg);

test("an id finds its lines in order, whatever their zone", () => {
  const found = query(["id", request, "--file", local, "--json"]);
  assert.deepEqual(messages(found), ["request", "broadcast"]);
  assert.match(found.stderr, /^Lines in another form, not shown: 1\. .*: 0\.$/m);
});

test("a board's lines are those since the given time", () => {
  assert.equal(query(["board", board, "--file", local]).lines.length, 3);
  assert.equal(query(["board", board, "--file", local, "--since", "1h"]).lines.length, 2);
});

test("errors are grouped, the most frequent first", () => {
  const { lines } = query(["errors", "--file", local]);
  assert.match(lines[1], /^2 +ERROR .* request {2}GET \/me {2}500/);
  assert.equal(lines.length, 4);
});

test("slow requests are sorted by their duration", () => {
  const { lines } = query(["slow", "--file", "-", "--limit", "2"], { input: log.join("\n") });
  assert.match(lines[1], /^900 +50% +2 .*GET \/boards {2}another$/);
  assert.match(lines[2], /^20 .*GET \/boards\/\{id\}/);
  assert.equal(lines.length, 3);
});

test("what the limit leaves out is counted", () => {
  const many = Array.from({ length: 120 }, (_, i) => line(i, "ERROR", `kind ${i}`, { ...answered(i + 1), request_id: "x" })).join("\n");
  for (const [args, message] of [
    [["recent"], "the last 50 of 120 lines"], [["recent", "--json"], "the last 50 of 120 lines"],
    [["errors"], "50 of 120 groups"], [["errors", "--json"], "the last 50 of 120 lines"],
    [["slow"], "50 of 120 requests"], [["slow", "--json"], "50 of 120 lines"],
  ]) {
    const { stderr, lines } = query([...args, "--file", "-"], { input: many });
    assert.equal(stderr, `Showing ${message}: see --limit.\n`, args.join(" "));
    assert.equal(lines.filter((text) => !/^(COUNT|MS) /.test(text)).length, 50);
  }
  assert.equal(query(["recent", "--file", "-", "--limit", "120"], { input: many }).stderr, "");
});

test("a UUID is found in capitals too", () => {
  assert.equal(query(["id", request.toUpperCase(), "--file", local]).lines.length, 2);
});

// A substitute that answers the queries in turn and records how it was called.
function queryCloudWatch(args, answers) {
  const calls = join(directory, "calls");
  writeFileSync(calls, "");
  answers.forEach((texts, i) => {
    const results = texts.map((text) => [
      { field: "@timestamp", value: at(1).replace("T", " ").replace("Z", "") },
      { field: "@message", value: text },
      { field: "@ptr", value: "x" },
    ]);
    writeFileSync(join(directory, `answer${i + 1}`), JSON.stringify({ status: "Complete", results }));
  });
  writeFileSync(
    join(directory, "aws"),
    `#!/usr/bin/env bash
if [ "$2" = start-query ]; then
  printf '%s\\n' "$AWS_REGION $AWS_PROFILE $*" >>"${calls}"
  grep -c start-query "${calls}"
else
  cat "${directory}/answer$4"
fi
`,
    { mode: 0o755 },
  );
  const env = { ...process.env, PATH: directory + delimiter + process.env.PATH };
  delete env.AWS_PROFILE;
  return { ...query(args, { env }), calls: readFileSync(calls, "utf8").split("\n").filter(Boolean) };
}

test("CloudWatch is asked about Development and the last hour by default", () => {
  const { calls, lines } = queryCloudWatch(["errors"], [["Task timed out after 3.00 seconds"], []]);
  assert.match(calls[0], /^ap-southeast-7 iamadmin-general .*\/aws\/lambda\/SkipliAPI/);
  const start = Number(calls[0].match(/--start-time (\d+)/)[1]);
  assert.ok(Math.abs(now / 1000 - 3600 - start) < 60, `started at ${start}`);
  assert.match(lines[1], /^1 +ERROR .*lambda_failure/);
});

test("lines in an older form are counted, not taken for no errors", () => {
  for (const question of ["errors", "slow"]) {
    const older = ["2026/12/30 10:00:00 ERROR Failed to refresh", "2026/12/30 10:00:01 got it"];
    const { lines, stderr } = queryCloudWatch([question], [[], older]);
    assert.deepEqual(lines, []);
    assert.match(stderr, /^Lines in another form, not shown: 2\. .*: 1\.\nNothing found in the present form\.\n$/);
  }
});

test("lines of one millisecond keep their order, with Lambda's after ours", () => {
  const time = at(1).slice(0, -1);
  const ours = (digits, msg) => JSON.stringify({ time: `${time}${digits}Z`, level: "INFO", msg });
  // CloudWatch has the latest first.
  const { lines } = queryCloudWatch(["recent", "--json"], [
    [`REPORT RequestId: ${run}\tDuration: 1 ms`, ours("2", "third"), ours("1", "second"), ours("1", "first"), `START RequestId: ${run}`],
  ]);
  assert.deepEqual(messages({ lines }), ["first", "second", "third", "lambda_report"]);
});

test("a start that failed is an error", () => {
  const starts = ["INIT_REPORT Init Duration: 10005.05 ms\tPhase: init\tStatus: timeout\n", "INIT_REPORT Init Duration: 12.10 ms\tPhase: init\n"];
  const { calls, lines, stderr } = queryCloudWatch(["errors", "--json"], [["INIT_START Runtime Version: provided:al2023", ...starts], []]);
  assert.match(calls[0], /\^INIT_REPORT /);
  assert.deepEqual(lines.map((text) => JSON.parse(text)).map(({ level, msg }) => `${level} ${msg}`), ["ERROR lambda_failure", "ERROR lambda_failure"]);
  assert.equal(stderr, "");
  // Neither is it left out of the plain list, as what Lambda writes about every run is.
  const recent = queryCloudWatch(["recent"], [starts]);
  assert.equal(recent.lines.length, 2);
  assert.doesNotMatch(recent.calls[0], /INIT_REPORT/);
});

test("Production is asked only when named", () => {
  const { calls } = queryCloudWatch(["recent", "--env", "prod"], [[]]);
  assert.match(calls[0], /^ap-southeast-1 {2}logs/);
});

test("an id also finds how Lambda ended its run", () => {
  const { calls, lines } = queryCloudWatch(
    ["id", request],
    [[log[2]], [`REPORT RequestId: ${run}\tDuration: 3000.00 ms\tStatus: timeout\n`]],
  );
  assert.ok(calls[1].includes(run));
  assert.match(lines[1], /ERROR lambda_report lambda_request_id=7b6f8f5e/);
});

test("what could change the query is refused", () => {
  for (const args of [
    ["id", 'x" or @message like "'], ["id", "short"], ["recent", "--since", "1 h"],
    ["recent", "--since"], ["recent", "--file", ""], ["recent", "--since", ""], ["recent", "--env", "../x"], ["slow", "--limit", "0"], ["nothing"], [],
  ]) {
    const { status, calls } = queryCloudWatch(args, [[]]);
    assert.equal(status, 2, args.join(" "));
    assert.deepEqual(calls, []);
  }
});
