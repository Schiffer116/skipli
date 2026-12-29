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
| `benchmark/` | Benchmark of the API on a server: scripts, results, report |
| `scripts/`   | Helpers for end-to-end testing against Development         |

## Architecture

![AWS architecture](infra/architecture.png)

CloudFront serves the app from S3 and sends `/api/*` to an API Gateway HTTP
API and `/api/ws` to an API Gateway WebSocket API. One Lambda function, built
from `api/cmd/skipli`, serves both. Data is in one DynamoDB table; accounts
are in a Cognito user pool, which sends its emails through SES.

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

## Tests

```bash
make -C api test vet
cd ui && pnpm lint && pnpm test && pnpm build
```

## Benchmark

`benchmark/run_benchmark.sh` measures how many requests per second the API
sustains on one server (terms in `GLOSSARY.md`, latest findings in
`benchmark/capacity_report.md`). It creates a separate, temporary environment
from `infra/benchmark` in the Development account, which costs money while it
runs, and destroys it afterwards. It takes about 20 minutes, shows the plan and
asks before it creates anything, and needs `aws`, `terraform`, `go` and `jq`:

```bash
AWS_PROFILE=<profile> benchmark/run_benchmark.sh
```

If it reports `NOT DESTROYED`, run the command it prints.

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
`vet`, tests and build; and `terraform fmt` and `validate`. `make cicd` runs it
locally with [act](https://github.com/nektos/act).

`.github/workflows/deploy.yaml` deploys on push:

- **`dev`** deploys to Development: `terraform apply`, then the UI is uploaded
  to S3.
- **`master`** plans Production, shows the plan in the run's summary, and
  applies exactly that plan once a reviewer approves the `production`
  environment. Pull requests into `master` must come from `dev`.

GitHub Actions signs in to AWS with OIDC, so no AWS keys are stored in GitHub.

### Bootstrap

`infra/bootstrap` creates what the pipeline needs, once per account: the state
bucket, the GitHub OIDC provider and deploy role, the repository's GitHub
environment and variables, and, in Development, the role that manages DNS
records and the `master` branch rules. Apply it with AWS credentials for the
account and a GitHub token that can administer the repository:

```bash
cd infra/bootstrap
terraform init -backend-config=env/dev.s3.tfbackend
terraform apply -var-file=env/dev.tfvars -var github_token=<token>
```

## Screenshots

![workspace](workspace.png)
![board](board.png)
