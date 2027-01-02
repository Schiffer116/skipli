# Skipli

![Watch the demo](demo.gif)

A real-time board management tool: teams share boards of cards and tasks and
see each other's changes as they happen.

- Boards, cards and tasks, with drag and drop to reorder and move them
- Live updates and presence avatars over WebSockets
- Sharing a board by email invitation
- Passwordless sign-in with a one-time code sent by email
- Offline use: the app is installable, and edits made offline are sent on
  reconnect
- `skipli-cli`, to read and change boards from a terminal or from files

## Repository

| Directory    | Contents                                                   |
| ------------ | ---------------------------------------------------------- |
| `ui/`        | Web app: React, TypeScript, Tailwind CSS, Vite             |
| `api/`       | API and `skipli-cli`: Go                                   |
| `infra/`     | AWS infrastructure: Terraform                              |
| `benchmark/` | Benchmark of the API on servers: scripts, results, report  |
| `scripts/`   | Helpers for end-to-end testing, and for reading the log    |

## Architecture

![AWS architecture](infra/architecture.png)

CloudFront serves the app from S3 and sends `/api/*` to an API Gateway HTTP
API and `/api/ws` to an API Gateway WebSocket API. One Lambda function, built
from `api/cmd/skipli`, serves both. Data is in one DynamoDB table; accounts
are in a Cognito user pool, which sends its emails through SES.

On API Gateway a WebSocket belongs to one board, so the app opens one for each. A
server of our own (see Server Deployment) names the board in each message, by which
the app knows that it can join and leave further boards on the WebSocket it has.

The diagram is rendered by [TerraVision](https://github.com/patrickchugh/terravision)
from a plan of Development (needs AWS access, Graphviz and `uv`). Labels and
arrows are curated in `infra/terravision.yml`, and `infra/diagram.gvpr` lays it
out left to right, one column per tier. To regenerate it:

```bash
make -C infra diagram
```

## Environments

| Environment | Branch   | Domain                                | AWS region       |
| ----------- | -------- | ------------------------------------- | ---------------- |
| Development | `dev`    | `dev.skipli.schifferarchitecture.com` | `ap-southeast-7` |
| Production  | `master` | `skipli.schifferarchitecture.com`     | `ap-southeast-1` |

Each environment is its own AWS account. Settings per environment are in
`infra/env/<env>.tfvars`, and the Terraform state is in the bucket named in
`infra/env/<env>.s3.tfbackend`.

### Private link

An environment with `public_access = false` answers only devices that have
opened its private link once. Anything else gets a 503, "This site is private",
or "Something went wrong" in the installed app, which keeps its boards and
waiting changes until the link is opened again. The link sets a cookie for 400
days, which each load of the app renews. `infra/private_access.tf` describes how
it works. Development is private; Production is public and has no link.

The link is a password shared by all devices. Terraform generates it. Read it with
Terraform initialised for Development (see [Running locally](#running-locally))
and credentials for its account:

```bash
terraform -chdir=infra output -raw private_link                # to open on this computer
terraform -chdir=infra output -raw private_link |
  nix run nixpkgs#qrencode -- -t ANSIUTF8                      # to scan with a phone
```

On a phone, open it in the browser that the app was installed from. Don't send it
through a messaging app: many fetch a link to preview it.

`skipli-cli --env dev` and scripts send the link's key instead. `.envrc` is
ignored by git:

```bash
link=$(terraform -chdir=infra output -raw private_link)
export SKIPLI_ACCESS_KEY=${link#*key=}
curl -H @- https://dev.skipli.schifferarchitecture.com/api/me \
  <<< "Cookie: __Host-private-access=$SKIPLI_ACCESS_KEY"
```

To replace the link, raise `private_link_version` in `infra/env/dev.tfvars` and
deploy. Every device then needs the new one.

To make Development public again, set `public_access = true` there and deploy. If
that takes too long, apply the same from a checkout of `dev`, with Terraform
initialised for Development, and change the file afterwards, as the next deploy
makes it private again:

```bash
make -C api build
terraform -chdir=infra apply -var-file=env/dev.tfvars -var public_access=true
```

Don't make Production private as it is deployed now: the plan that
`deploy.yaml` uploads would hold the secrets, and anyone signed in to GitHub can
download it.

## Running locally

The API runs as an ordinary server and uses Development's table and user pool.
It needs an AWS profile allowed to assume the API's role (see
`local_dev_principals` in `infra/env/dev.tfvars`); `api/Makefile` uses the
profile `lambda-role` unless `AWS_PROFILE` is set.

1. Initialise Terraform for Development, so `api/Makefile` can read the user
   pool's ids from its outputs:

   ```bash
   terraform -chdir=infra init -backend-config=env/dev.s3.tfbackend
   ```

2. Start the API (port 3000, override with `PORT`):

   ```bash
   make -C api run
   ```

3. Start the app, which proxies `/api` to the API (override with `API_URL`):

   ```bash
   cd ui && pnpm install && pnpm dev
   ```

`CLAUDE.md` describes how agents test end to end against Development.

### Log

The API writes one line for each request: the route, status, duration, the ids of
the person, board, change and request, and how long AWS took with how many calls
and retries. WebSockets, broadcasts and the start have lines of their own. On a
terminal it is text, otherwise JSON. It never holds email addresses, names, texts
or tokens: log an error with `requestlog.Error` or `requestlog.Warn`, which write
its kind and not its text. A test sends marked values to every route and fails if
one appears.

- `ERROR`: a person was failed by us, such as any 5xx.
- `WARN`: it went on, but not as meant, such as a call that AWS refused at first.
- `INFO`: the normal record, also of a refusal (4xx).

`LOG_LEVEL` is `info` by default, and `debug` on a terminal. `REQUEST_LOG_SHARE`,
such as `0.001`, logs only that share of the successful requests, for a server
under full load. Slow requests (from 1 s), refusals, warnings and errors are always
logged.

## Tests

```bash
make -C api test vet
cd ui && pnpm lint && pnpm test && pnpm build
terraform -chdir=infra test
terraform -chdir=infra/bootstrap test
cd infra && node --test tests/cloudfront_functions.test.mjs
node --test scripts/query-logs.test.mjs
```

## Reading the log

`scripts/query-logs` reads the API's log from CloudWatch, which keeps it for 30
days. It needs `aws`, `jq` and credentials that may read it:

```bash
scripts/query-logs errors --since 1d      # errors and warnings, grouped
scripts/query-logs slow                   # the slowest requests, and AWS's share
scripts/query-logs id <id>                # one request, change, person or connection
scripts/query-logs board <id> --since 2h
scripts/query-logs recent                 # the last 10 minutes
```

It reads Development's last hour unless `--env prod` or `--since` say otherwise.
Each answer of the API has its request's id in the header `X-Request-Id`. A local
log is read with `--file`, if it was written to a file, as it is text on a terminal:

```bash
make -C api run 2> api.log
scripts/query-logs errors --file api.log
```

Without arguments it describes all its options.

## Benchmark

`benchmark/run_benchmark.sh` measures how many requests per second the API
sustains on a number of small servers (terms in `GLOSSARY.md`, latest findings
in `benchmark/capacity_report.md`). It creates a separate, temporary environment
from `infra/benchmark` in the Development account, which costs money while it
runs, and destroys it afterwards. It shows the plan and the expected cost and
asks before it creates anything, and needs `aws`, `terraform`, `go` and `jq`:

```bash
# Capacity of 1, 2 and 4 servers, to see whether it grows evenly (about 55 minutes)
AWS_PROFILE=<profile> benchmark/run_benchmark.sh --servers 1,2,4 \
  -var table_warm_read_units=24000

# 26 servers at 10,000 requests per second for 5 minutes
AWS_PROFILE=<profile> benchmark/run_benchmark.sh --servers 26 --spot \
  --rate 10000 -var table_warm_read_units=40000
```

Servers have one core (`c7g.medium`), and larger ones are refused: the Benchmark
is about more servers, not bigger ones. The load generator sends requests to
them in turn, without a load balancer. The other settings are in
`infra/benchmark/variables.tf`:

- `--spot` uses cheaper Spot servers, which AWS may reclaim. The run is then
  reported as invalid. The load generator is always On-Demand.
- The table bills per request, up to `table_maximum_read_units` and
  `table_maximum_write_units` per second. A new table serves 12,000 reads and
  4,000 writes per second at once, about 4,500 requests per second if they
  spread evenly over its partitions, and fewer if not. For a higher rate from
  the start, set `table_warm_read_units`, which is charged once. Without it, the
  table may limit 4 servers before their processors do.

If it reports `NOT DESTROYED`, run the command it prints.

### Profiles

In the last 20 seconds of every load step (`profile_seconds`, 0 turns it off),
each server records processor, heap, mutex and blocking profiles and counts its
goroutines. The files stay on the server until the load is over. The report
lists the top functions of each step, and the files are beside it, ignored by
git as they are large and show how the API was built. Open one, or compare two:

```bash
cd benchmark/results/<time>/profiles
go tool pprof -http=: step-03-servers-1-rate-800/server-1-processor.pprof
go tool pprof -http=: -diff_base step-01-servers-1-rate-200/server-1-heap.pprof \
  step-03-servers-1-rate-800/server-1-heap.pprof
```

The heap profile counts allocations since the server started; the others cover
only those 20 seconds. The API serves profiles only when `PROFILE_ADDRESS` is
set, on that port instead of its own, and never on Lambda. In the Benchmark only
the load generator can reach the port.

### Compare two versions on this machine

`benchmark/compare_revisions.sh` measures the API before and after a change on
one core, in about four minutes and without AWS. It needs Linux with systemd:

```bash
benchmark/compare_revisions.sh origin/dev .   # a change; the same one twice shows the noise
benchmark/compare_revisions.sh origin/dev     # how much each assumption about the traffic matters
benchmark/compare_results.sh                  # list the saved results
benchmark/compare_results.sh <before> <after> # compare two of them, and warn of what became worse
benchmark/run_alone.sh <command>              # any other measurement, once no other one runs
```

The traffic is assumed, as there are no figures of how Skipli is used. Every
assumption is in `api/internal/workload/settings.json` with its reason. Results
are saved in `~/.local/state/skipli/measurements`; findings are in
`benchmark/optimization_log.md`. Each script describes its settings at the top.

## CLI

`skipli-cli` reads and changes boards from a terminal, mostly so agents can
work on them. Install it with `make -C api install-cli`, sign in with
`skipli-cli login <email>` (Production; `--env dev` for Development), and run
`skipli-cli help` for the commands. Boards, cards and tasks are named by id
(any unique prefix works); `--json` prints JSON.

A board can also live in a file (`skipli-board/1`, JSON, stable for git). A
board argument with a `/` or ending in `.json` is a file, and every board
command works on it offline, with no sign-in: `skipli-cli new-board --file
army.skipli.json Army`, then `skipli-cli add-card army.skipli.json Backlog`.
`export <board> [file]` and `import <file>` move a board between a file and
your account; `boards <dir>` lists the board files in a directory. Changes
lock `<file>.lock`, which stays beside the file: gitignore it.

## CI/CD

`.github/workflows/ci.yaml` runs on every push to a feature branch and on every
pull request into `dev` or `master`: UI lint, tests and build; API `gofmt`,
`vet`, tests and build; and `terraform fmt`, `validate` and `test`. `make cicd` runs it
locally with [act](https://github.com/nektos/act).

`.github/workflows/deploy.yaml` deploys on push:

- **`dev`** deploys to Development: `terraform apply`, then the UI is uploaded
  to S3.
- **`master`** plans Production, shows the plan in the run's summary, and
  applies exactly that plan once a reviewer approves the `production`
  environment. Pull requests into `master` must come from `dev`.

GitHub Actions signs in to AWS with OIDC, so no AWS keys are stored in GitHub. It
gets one of these roles, which can do only what a deploy needs:

| Role | Who gets it | What it may do |
| --- | --- | --- |
| `GithubPlanRole` (Production) | jobs on `master` | read the settings that Terraform compares, and its state |
| `GithubApplyRole` (Production) | jobs that a reviewer approved | change what `infra/` contains, and upload the UI |
| `GithubApplyRole` (Development) | jobs of the `development` environment | the same, and the E2E mail |

- **No way to more rights.** The apply role can create and change only the roles
  that `infra/` names, and only with the permissions boundary
  `SkipliRoleBoundary`, which limits them to what the API needs. It cannot change
  itself, the boundary or anything else of `infra/bootstrap`.
- **The table and the user pool cannot be deleted** by it. Replacing one of them
  needs your own credentials, and `prevent_destroy` removed first. What is in them
  is not protected: a deploy can turn off the table's backups, change when items
  expire, and deploy code that deletes items.
- **DNS.** The zone is in the Development account. A plan reads it as
  `SkipliDnsRead`; an apply writes as `SkipliDnsDevelopment` or
  `SkipliDnsProduction`, each limited to its environment's own names. The zone's
  own name and `_dmarc` are out of reach for both.

#### Give the deploy a new right

A new kind of resource in `infra/`, or a new name, needs its rights first, or the
deploy fails with `AccessDenied`:

1. In `infra/bootstrap/deploy_permissions.tf`, add what Terraform reads to `read`
   and what it creates, changes and deletes to `apply`. Name the resource, or
   require the tag `Project`. For a log group that is one more ARN. For a server
   it is its EC2 actions, limited by tag and region.
2. If the app itself calls something new, add that to `role_boundary.tf` too. A
   new role goes into `managed_role_arns`, and a service other than Lambda that
   runs as it into `iam:PassedToService`.
3. Have somebody with administrator credentials apply `infra/bootstrap` (below),
   before the change to `infra/` is merged. For Production, before its release.

### Switch the board decoder

Opening a board decodes DynamoDB's answer with the API's own decoder. If it goes
wrong, the AWS SDK's can take its place without a build: it is slower, but the
answers are the same. `BOARD_DECODER` chooses, `direct` (default) or `sdk`. Any
other value stops the API at start, so on the public site it would be down.

**At once**, for one environment. The command replaces all of the function's
variables, so the present ones are read first and kept. It needs `jq` and
credentials for the environment's account:

```bash
export AWS_PROFILE=<profile> AWS_REGION=<region of the environment>
aws lambda get-function-configuration --function-name SkipliAPI \
  --query Environment --output json > environment.json
jq '.Variables.BOARD_DECODER = "sdk"' environment.json > environment_sdk.json
aws lambda update-function-configuration --function-name SkipliAPI \
  --environment file://environment_sdk.json \
  --query LastUpdateStatus --output text   # without it, every variable is printed
aws lambda wait function-updated-v2 --function-name SkipliAPI
```

`environment.json` takes it back: pass that file to the same command. The next
deploy undoes the change as well. In an environment with `public_access = false`
both files hold a secret, `ORIGIN_SECRET`: delete them afterwards.

**To stay**, set it in `infra/env/dev.tfvars` or `infra/env/prod.tfvars`, and
deploy (see [CI/CD](#cicd)):

```hcl
board_decoder = "sdk"
```

**Which one runs** is in the log, in one line whenever a copy of the API starts:

```bash
aws logs filter-log-events --log-group-name /aws/lambda/SkipliAPI \
  --filter-pattern '{ $.msg = "started" }' --start-time "$(date -d '15 minutes ago' +%s000)" \
  --query 'events[].message' --output text
```

Copies start with the first requests after a change. On a server, set the variable
and restart it: `BOARD_DECODER=sdk make -C api run`.

### Keep boards in a server's memory

A server can keep the boards that people open, so that it doesn't read the table
each time. This is off everywhere, and can't be switched on for the Lambda.

| Variable | Values |
|---|---|
| `BOARD_MEMORY` | `off` (default), `check` or `on` |
| `BOARD_MEMORY_LIMIT` | how many MiB of boards to keep, 350 by default. The ones unused the longest go first |

`check` keeps the boards too, but answers from the table and logs where the two
differ (`differs from the table`). It shows whether the memory can be trusted, and may
run with Development's table: `BOARD_MEMORY=check make -C api run`. What somebody else
writes there is logged as a difference as well. It is for Development and tests, not for
a busy server: an open costs twice the read units, as it reads consistently, and people
who open the same board wait for each other, as do its edits.

**With `on` the server has to be the only one that writes to its table.** If a Lambda or
another server writes too, people are shown old boards. So never switch it on with
Development's table, as `make -C api run` uses it: only with a table of its own, such
as the stand-in of `benchmark/compare_revisions.sh`.

With `on` the server also takes from memory who may open a WebSocket or see who is
present, and people's names, which it keeps apart from the boards (up to 32 MiB).

An edit is still saved in the table before the app is told so. What is kept is only
a copy, and is dropped whenever it is in doubt (`api/internal/boardmemory`). The
copies are kept behind a small interface, `copystore.Store`, whose only
implementation is a map in the process. An external cache such as Valkey could take
its place, but that is more than a setting: several servers would need something
instead of the rule of the one writer, and a way to pass live updates to each other.
It would also cost a round trip for each open, and its own price.

### Bootstrap

`infra/bootstrap` creates what the pipeline needs, once per account: the state
bucket and its policy, the GitHub OIDC provider, the deploy roles and the
permissions boundary, the repository's GitHub environment and variables, and, in
Development, the DNS roles and the `master` branch rules. Apply it with
administrator credentials for the account and a GitHub token that can administer
the repository:

```bash
cd infra/bootstrap
export AWS_PROFILE=<profile> TF_VAR_github_token=$(gh auth token)
terraform init -reconfigure -backend-config=env/dev.s3.tfbackend
terraform apply -var-file=env/dev.tfvars
```

Development also needs `production_administrator_arns`: who applies `infra/` of
Production by hand, as both environments' DNS roles are in Development.

For a new account, add `-var state_bucket_policy_exists=false`. Apply Development
first, as it has the DNS roles of both.

## Screenshots

![workspace](workspace.png)
![board](board.png)
