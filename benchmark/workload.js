// The Benchmark's workload: Concurrent Users (GLOSSARY.md) at a fixed total
// request rate. PHASE=seed creates the boards they use, PHASE=measure sends
// RATE requests per second for STEP_SECONDS and fails when a Capacity limit is
// exceeded. Requests go to each of SERVER_URLS in turn. With PROFILE_URLS, the
// servers also record profiles of the last PROFILE_SECONDS of the step.
// run_load_steps.sh calls both.
import { fail } from "k6";
import exec from "k6/execution";
import http from "k6/http";
import { Rate } from "k6/metrics";

const words = (list) => (list || "").split(" ").filter(Boolean);
const SERVER_URLS = words(__ENV.SERVER_URLS);
const PROFILE_URLS = words(__ENV.PROFILE_URLS);
const STEP_NAME = __ENV.STEP_NAME;
const PHASE = __ENV.PHASE;
const RATE = Number(__ENV.RATE);
const STEP_SECONDS = Number(__ENV.STEP_SECONDS || 60);
const PROFILE_SECONDS = Math.min(Number(__ENV.PROFILE_SECONDS || 20), STEP_SECONDS);
const USER_COUNT = Number(__ENV.USER_COUNT);
// Of the board opens, those by a browser that holds the board as it is.
const UNCHANGED_SHARE = Number(__ENV.UNCHANGED_SHARE);
const COGNITO_URL =
  __ENV.COGNITO_URL || "https://cognito-idp.us-east-1.amazonaws.com/";

const BOARDS_PER_USER = 2;
const CARDS_PER_BOARD = 5;
const TASKS_PER_CARD = 10;
const DESCRIPTION_LENGTH = 120;

// A user's session is ten minutes: the profile, the board list and a board to
// open the app, then a request every ten seconds, 80% opening boards and 20%
// editing tasks. These are the shares of its 63 requests.
const PROFILE_SHARE = 1 / 63;
const LIST_SHARE = 1 / 63;
const EDIT_SHARE = 12 / 63;

const measured = "{scenario:measure}";
// The board opens answered with 304, so without the board.
const notModified = new Rate("board_opens_not_modified");
const unsentLimit = Math.max(1, RATE * STEP_SECONDS * 0.01);

export const options =
  PHASE === "seed"
    ? {
        setupTimeout: "10m",
        batch: 100,
        batchPerHost: 50,
        scenarios: {
          seed: { executor: "shared-iterations", vus: 1, iterations: 1, maxDuration: "10m" },
        },
      }
    : {
        setupTimeout: "2m",
        // Nothing reads the answers, and keeping them costs the load generator.
        discardResponseBodies: true,
        summaryTrendStats: ["med", "p(95)", "p(99)"],
        scenarios: {
          // An arrival rate, so a slow server does not slow the users down.
          measure: {
            executor: "constant-arrival-rate",
            rate: RATE,
            timeUnit: "1s",
            duration: `${STEP_SECONDS}s`,
            preAllocatedVUs: Math.min(RATE, 1000),
            maxVUs: Math.min(Math.max(RATE, 100), 4000),
            gracefulStop: "10s",
          },
          // Ends with the load, so that writing the files does not disturb it.
          ...(PROFILE_URLS.length > 0 && {
            profile: {
              executor: "per-vu-iterations",
              exec: "recordProfiles",
              startTime: `${STEP_SECONDS - PROFILE_SECONDS}s`,
            },
          }),
        },
        thresholds: {
          [`http_req_duration${measured}`]: ["p(95)<500", "p(99)<1000"],
          [`http_req_failed${measured}`]: ["rate<=0.01"],
          // Requests with no user free to send them, because every one was
          // still waiting for an answer.
          [`dropped_iterations${measured}`]: [`count<=${unsentLimit}`],
          [`http_reqs${measured}`]: ["count>0"],
          // Never exceeded: k6 only sums up a scenario that has a limit.
          [`data_received${measured}`]: ["count>=0"],
        },
      };

// Identifiers follow from the position, so users need not carry a list of them.
function identifier(kind, board, item = 0) {
  const digits = (n) => String(n).padStart(6, "0");
  return `${kind}0000000-0000-4000-8000-${digits(board)}${digits(item)}`;
}
const boardId = (board) => identifier("a", board);
const cardId = (board, card) => identifier("b", board, card);
const taskId = (board, task) => identifier("c", board, task);
const cardOf = (task) => Math.floor(task / TASKS_PER_CARD);
const random = (n) => Math.floor(Math.random() * n);

// k6's users share nothing while they run, so none could know that another has
// just edited a board. Therefore each user's first board is never edited once
// seeded, and its entity tag holds for the whole step; edits go to the others.
const unchangedBoard = (user) => user;
const editedBoard = (user) => user + USER_COUNT * (1 + random(BOARDS_PER_USER - 1));

function description() {
  return `${Math.random()} `.padEnd(DESCRIPTION_LENGTH, "description ");
}

// Asks for compressed responses, as a browser does and k6 does not by itself.
function parameters(token, name) {
  return {
    headers: {
      "Content-Type": "application/json",
      "Accept-Encoding": "gzip",
      Cookie: `id_token=${token}`,
    },
    tags: { name },
    timeout: "10s",
  };
}

function updateTask(board, task) {
  return {
    type: "updateTask",
    boardId: boardId(board),
    cardId: cardId(board, cardOf(task)),
    taskId: taskId(board, task),
    description: description(),
  };
}

function signIn(user) {
  const response = http.post(
    COGNITO_URL,
    JSON.stringify({
      AuthFlow: "USER_PASSWORD_AUTH",
      ClientId: __ENV.USER_POOL_CLIENT_ID,
      AuthParameters: {
        USERNAME: `user${user}@benchmark.invalid`,
        PASSWORD: __ENV.USER_PASSWORD,
      },
    }),
    {
      headers: {
        "Content-Type": "application/x-amz-json-1.1",
        "X-Amz-Target": "AWSCognitoIdentityProviderService.InitiateAuth",
      },
      responseType: "text",
    },
  );
  if (response.status !== 200) fail(`sign-in answered ${response.status}: ${response.body}`);
  return response.json("AuthenticationResult.IdToken");
}

export function setup() {
  const tokens = Array.from({ length: USER_COUNT }, (_, user) => signIn(user));
  const tags = PHASE === "seed" ? [] : entityTags(tokens);
  return { tokens, tags, started: Date.now() };
}

// The servers share one table, so any of them can answer any request.
const serverFor = (request) => SERVER_URLS[request % SERVER_URLS.length];

function entityTags(tokens) {
  return http.batch(tokens.map((token, user) => [
    "GET", `${serverFor(user)}/api/boards/${boardId(unchangedBoard(user))}`, null, parameters(token, "entity tag"),
  ])).map((response) => {
    if (response.status !== 200 || !response.headers.Etag) {
      fail(`a board to be held answered ${response.status}, entity tag ${response.headers.Etag}`);
    }
    return response.headers.Etag;
  });
}

// Opens a board that the browser has opened before, as it is or as it was
// before an edit. Either way the browser names the version it holds.
function openBoard(server, user, token, tag) {
  const unchanged = Math.random() < UNCHANGED_SHARE;
  const board = unchanged ? unchangedBoard(user) : editedBoard(user);
  const request = parameters(token, "open board");
  request.headers["If-None-Match"] = unchanged ? tag : 'W/"outdated"';
  const response = http.get(`${server}/api/boards/${boardId(board)}`, request);
  notModified.add(response.status === 304);
}

// Sends one request per board at a time, as creates on one board conflict.
function forEachBoard(tokens, path, body, expected) {
  const requests = [];
  for (let board = 0; board < USER_COUNT * BOARDS_PER_USER; board++) {
    const token = tokens[board % USER_COUNT];
    requests.push(["POST", serverFor(board) + path(board), JSON.stringify(body(board)), parameters(token, "seed")]);
  }
  for (const response of http.batch(requests)) {
    // Not fail(), which would leave the exit status of k6 at 0.
    if (response.status !== expected) exec.test.abort(`seeding answered ${response.status}: ${response.body}`);
  }
}

function seed(tokens) {
  const changes = (board) => `/api/boards/${boardId(board)}/changes`;
  forEachBoard(tokens, () => "/api/boards", (board) => ({
    id: boardId(board), name: `Board ${board}`, description: "Generated for a Benchmark",
  }), 201);
  for (let card = 0; card < CARDS_PER_BOARD; card++) {
    forEachBoard(tokens, changes, (board) => ({
      type: "createCard", boardId: boardId(board), cardId: cardId(board, card),
      name: `Card ${card}`, createdAt: new Date().toISOString(),
    }), 204);
  }
  for (let task = 0; task < CARDS_PER_BOARD * TASKS_PER_CARD; task++) {
    forEachBoard(tokens, changes, (board) => ({
      type: "createTask", boardId: boardId(board), cardId: cardId(board, cardOf(task)),
      taskId: taskId(board, task), name: `Task ${task}`,
    }), 204);
    // Descriptions keep their length from here on, so later steps do not read
    // larger boards than earlier ones.
    forEachBoard(tokens, changes, (board) => updateTask(board, task), 204);
  }
}

export default function ({ tokens, tags }) {
  if (PHASE === "seed") return seed(tokens);

  const server = serverFor(exec.scenario.iterationInTest);
  const user = random(USER_COUNT);
  const token = tokens[user];
  const choice = Math.random();
  if (choice < PROFILE_SHARE) {
    http.get(`${server}/api/me`, parameters(token, "profile"));
  } else if (choice < PROFILE_SHARE + LIST_SHARE) {
    http.get(`${server}/api/boards`, parameters(token, "board list"));
  } else if (choice < PROFILE_SHARE + LIST_SHARE + EDIT_SHARE) {
    const board = editedBoard(user);
    const change = updateTask(board, random(CARDS_PER_BOARD * TASKS_PER_CARD));
    http.post(`${server}/api/boards/${boardId(board)}/changes`, JSON.stringify(change), parameters(token, "edit task"));
  } else {
    openBoard(server, user, token, tags[user]);
  }
}

export function recordProfiles() {
  http.batch(PROFILE_URLS.map((url, server) => [
    "POST", `${url}/captures/${STEP_NAME}/server-${server + 1}?seconds=${PROFILE_SECONDS}`, null, { timeout: "10s" },
  ])).forEach((response, server) => {
    if (response.status !== 202) console.error(`server ${server + 1} records no profiles: ${response.status} ${response.error}`);
  });
}

export function handleSummary(data) {
  if (PHASE === "seed") return {};
  const values = (metric) => data.metrics[metric + measured]?.values ?? {};
  const duration = values("http_req_duration");
  return {
    [__ENV.SUMMARY_FILE]: JSON.stringify({
      rate: RATE,
      servers: SERVER_URLS.length,
      // When the load itself began, after the users signed in.
      started: Math.floor(data.setup_data.started / 1000),
      seconds: STEP_SECONDS,
      requests: values("http_reqs").count ?? 0,
      unsent: values("dropped_iterations").count ?? 0,
      failed_share: values("http_req_failed").rate ?? 0,
      not_modified_share: data.metrics.board_opens_not_modified?.values.rate,
      received_bytes: values("data_received").count,
      p50: duration.med,
      p95: duration["p(95)"],
      p99: duration["p(99)"],
    }),
  };
}
