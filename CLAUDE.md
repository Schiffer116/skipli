# E2E testing

Drive the real app against Development, signed in as your own test user
`e2e-<your worktree or Division name>@e2e.dev.skipli.schifferarchitecture.com`
(never the user's own account, never another agent's; the API allows one
sign-in mail per address per minute, so a shared address makes parallel agents
fail). Mail for any address at that domain lands in S3 (`infra/e2e.tf`);
`scripts/e2e-code` reads the code, so never ask the user for one. Each address
is its own user, so its boards are yours alone: delete test boards when done.

1. API (`api/Makefile` reads the pool ids from `terraform -chdir=infra output`,
   so init `infra` with `-backend-config=env/dev.s3.tfbackend` first). Pick
   free ports, other agents run their own:
   `AWS_PROFILE=iamadmin-general PORT=3417 make -C api run`
   It sends invitation emails only with
   `EMAIL_FROM='Skipli Dev <no-reply@schifferarchitecture.com>' APP_URL=http://localhost:4417`
   set too; invite only addresses at the test domain then.
2. UI: `cd ui && pnpm install && pnpm build && API_URL=http://localhost:3417 pnpm preview --port 4417 --strictPort`
3. Browser, with this env on every `chrome-devtools-axi` call (`<name>` as in
   your address, so agents don't share a profile; it is outside `/tmp` so a
   sign-in lasts its 30 days; only Chromium is installed):

   ```sh
   export CHROME_DEVTOOLS_AXI_USER_DATA_DIR=~/.cache/skipli-e2e/<name> \
     CHROME_DEVTOOLS_AXI_SESSION=skipli-e2e-<name> \
     CHROME_DEVTOOLS_AXI_EXECUTABLE_PATH=/usr/bin/chromium
   chrome-devtools-axi open http://localhost:4417
   ```

4. Signed out (page is `/login`): fill the email, `since=$(date +%s)`,
   `press Enter`, then fill `$(scripts/e2e-code "$since" e2e-<name>)` and
   `press Enter`. On a 429 from `/api/auth/send`, wait out the cooldown (a
   minute) instead of retrying.

chrome-devtools-axi quirks:

- `open` on a freshly launched browser fails with "No page is currently
  selected"; `selectpage 2` (the app's tab) fixes it.
- After `fill`, `press Enter` to submit.
- Offline: `emulate --network Offline`; back online: `emulate --network "Fast 4G"`.

`skipli-cli` can drive your test user's boards (`make -C api install-cli`,
`--url http://localhost:3417`; sign in without a terminal with `login <address>`,
`scripts/e2e-code`, `login --code <code>`).

# Reading the log

To find out why something failed or was slow, ask `scripts/query-logs`: `errors`,
`slow`, `id <id>` (such as the `X-Request-Id` of an answer), `board <id>` or
`recent`, each with `--since 2h` and the like. It reads Development, or a local
API's log with `--file api.log` after `make -C api run 2> api.log`.

# The deployed Development site

It is private (see "Private link" in `README.md`): without the link's key the site,
its API and `skipli-cli --env dev` answer 503. That is not an outage. Testing as
above, with a local API and UI, needs no key, so prefer that.

If you must use the deployed site, never print the link or the key, or put them on
a command line, where other programs can read them. With `infra` initialised as in
step 1:

```sh
link=$(AWS_PROFILE=iamadmin-general terraform -chdir=infra output -raw private_link)
export SKIPLI_ACCESS_KEY=${link#*key=}   # all that skipli-cli --env dev needs
curl -H @- https://dev.skipli.schifferarchitecture.com/api/me \
  <<< "Cookie: __Host-private-access=$SKIPLI_ACCESS_KEY"
chrome-devtools-axi run <<EOF             # not open, which prints the address
await page.open("$link")
EOF
```

# Architecture diagram

When a change alters the architecture (`infra/` resources or how they
connect), update `infra/terravision.yml` and regenerate `infra/architecture.png`
with `make -C infra diagram` (plans only, applies nothing) in the same PR.
