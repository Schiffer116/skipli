// Runs the code of the CloudFront functions as private_access.tftest.hcl plans
// it, so it needs Terraform but no AWS access.
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createRequire } from "node:module";
import { test } from "node:test";

const key = "generated-secret"; // the substitute in private_access.tftest.hcl
const cookie = "__Host-private-access";

const output = execFileSync("terraform", ["test", "-verbose", "-json"], {
  encoding: "utf8",
  maxBuffer: 1 << 28,
});
const functions = {};
for (const line of output.split("\n").filter(Boolean)) {
  const { "@testrun": run, test_plan: plan } = JSON.parse(line);
  for (const { type, name, change } of plan?.resource_changes ?? []) {
    if (type !== "aws_cloudfront_function") continue;
    const load = new Function("require", `${change.after.code}; return handler;`);
    (functions[run] ??= {})[name] = load(createRequire(import.meta.url));
  }
}

const request = (uri, cookies, querystring = {}) => ({
  request: { method: "GET", uri, headers: {}, querystring, cookies },
});
const holding = (value) => ({ [cookie]: { value }, id_token: { value: "t" } });

for (const run of ["public_with_link", "private"]) {
  const { private_access, renew_access } = functions[run];

  test(`${run}: only the right link sets the cookie`, () => {
    const open = (value) =>
      private_access(request("/api/private-link", undefined, { key: { value } }));
    assert.equal(open(key).statusCode, 302);
    assert.equal(open(key).cookies[cookie].value, key);
    assert.equal(open("wrong").statusCode, 503);
    assert.equal(open("wrong").cookies, undefined);
  });

  test(`${run}: the API gets every cookie but this one`, () => {
    const passed = private_access(request("/api/me", holding(key)));
    assert.deepEqual(passed.cookies, { id_token: { value: "t" } });
  });

  test(`${run}: only the right key is renewed`, () => {
    const renew = (cookies, response) =>
      renew_access({ ...request("/sw.js", cookies), response }).cookies;
    assert.equal(renew(holding(key), { cookies: {} })[cookie].value, key);
    assert.equal(renew(holding(key), {})[cookie].value, key);
    assert.deepEqual(renew(holding("replaced"), { cookies: {} }), {});
    assert.deepEqual(renew({}, { cookies: {} }), {});
    assert.deepEqual(renew(undefined, { cookies: {} }), {});
  });
}

test("a public site answers requests without cookies", () => {
  const passed = functions.public_with_link.private_access(request("/api/me"));
  assert.equal(passed.uri, "/api/me");
});

test("a private site refuses requests without the right key", () => {
  const { private_access, redirect_to_index, realtime_path } = functions.private;
  for (const handler of [private_access, redirect_to_index, realtime_path]) {
    for (const cookies of [undefined, {}, holding("wrong")]) {
      assert.equal(handler(request("/api/me", cookies)).statusCode, 503);
    }
    assert.equal(handler(request("/api/me", holding(key))).statusCode, undefined);
  }
});
