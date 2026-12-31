# Staging on Azure Container Apps

A test environment that sleeps when nobody uses it. Not the production setup (that is
`docs/architecture/roadmap.md`, Stage 1).

| Part | What |
| --- | --- |
| App | One Container App, two containers in each replica: `web` (Caddy with the built SPA, proxies `/api`, `/ws`, `/webhooks` to localhost) and `api` (`backend/Dockerfile`, `ENV=prod`, all roles) |
| Scale | 0 to 1 replica. 0 when idle; never more than 1, because realtime fan-out is in-process until Stage 2 |
| Database | Azure Database for PostgreSQL Flexible Server, B1ms, 32 GB, PostgreSQL 17, always on (free for 12 months with an Azure free account). Reachable from Azure services only, TLS verified (`verify-full`). Any other database works through `DATABASE_URL`; for Neon use the **direct** endpoint, since River uses `LISTEN` and the `-pooler` endpoint breaks it |
| Images | GHCR: `auc-api` and `auc-web`, tagged with the commit and `main` |
| Deploy | `.github/workflows/staging.yml`: after a green `ci` run on main, build and push both images, then update the app. GitHub logs in to Azure over OIDC; no Azure secret is stored in GitHub |
| TLS / URL | The Container Apps ingress: `https://auc-staging.<env domain>.azurecontainerapps.io` |

## What to expect

- **First request after idle** takes a few seconds (start and migrations). If the
  previous replica was killed instead of stopped, the first command on an auction can wait up to
  10 s for its lease.
- **Periodic jobs** (Twitch reconcile, cleanups) only run while a replica is up.
- **Twitch webhooks** wake the app. A slow cold start can miss Twitch's deadline; Twitch retries,
  but repeated misses revoke the subscription. For a long channel-points test, open the board
  first: an open WebSocket counts as an active request, which should keep the replica up (to be
  confirmed on the first real test).

## One-time setup

1. **GitHub token for pulling images:** a classic personal access token with only
   `read:packages` ([create one](https://github.com/settings/tokens/new?scopes=read:packages&description=auc-staging-ghcr-pull)).
   Container Apps uses it to pull from GHCR.
2. **Secrets file:** `deploy/staging/.env.staging` (git-ignored) with
   `TWITCH_CLIENT_ID`, `TWITCH_CLIENT_SECRET` and `GHCR_PULL_TOKEN`.
3. **Images:** they are built by the `staging` workflow after every green CI run on main; its
   deploy job is skipped until step 4 has run.
4. **Azure:** install the CLI (`brew install azure-cli`), `az login`, pick the subscription
   (`az account set -s <id>`), then from the repo root:

   ```sh
   AZ_SUBSCRIPTION=<subscription id> deploy/staging/setup.sh
   ```

   It asks before changing anything. It creates the database and generates the database
   password, `ENCRYPTION_KEY` and the EventSub secret, and appends them to
   `deploy/staging/.env.staging` without printing them. Keep that file (and copy
   `ENCRYPTION_KEY` to a password manager): a new key logs everyone out and makes stored Twitch
   tokens unreadable.
5. **Twitch:** add the three redirect URLs the script prints to the Twitch app.

From then on every green push to main deploys. Run the workflow by hand from the Actions tab
(`staging` → Run workflow) to redeploy.

## AI checks (M6)

Set `ANTHROPIC_API_KEY` and/or `OPENAI_API_KEY` for `setup.sh`. The checks stay off until the switch is
on. The admin host is not enabled here yet, so use the command line; the app must be awake (open it
in a browser first):

```sh
run() { az containerapp exec -n auc-staging -g auc-staging --container api --command "/api $1"; }
run "catalog starter"          # about 1,000 well-known titles, no import
run "features set ai on"       # or off; a running server follows within 30 seconds
run "features"                 # show the switches
```

Only the streamer's own test bids until both providers are in the privacy text
([m6-design](../../docs/architecture/m6-design.md)).

## Cost

With nothing running, the app costs nothing; while a replica is up it uses 0.5 vCPU and 1 GiB,
which the monthly Container Apps free allowance covers for light testing. Log Analytics (the
container logs) is billed by volume, which is small at this log level. The database is always
on: free for the first 12 months of an Azure free account, then roughly €15 a month. Before
then, move to a free database (Neon, with `DATABASE_URL`) or delete staging. Check the Azure
pricing pages for the current allowances.

## Remove it

```sh
az group delete -n auc-staging
az ad app delete --id "$(gh variable get AZURE_CLIENT_ID)"
gh variable delete AZURE_CLIENT_ID   # and the other AZURE_* variables
```
