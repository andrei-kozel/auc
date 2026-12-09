# Staging on Azure Container Apps

A test environment that sleeps when nobody uses it. Not the production setup (that is
`docs/architecture/roadmap.md`, Stage 1).

| Part | What |
| --- | --- |
| App | One Container App, two containers in each replica: `web` (Caddy with the built SPA, proxies `/api`, `/ws`, `/webhooks` to localhost) and `api` (`backend/Dockerfile`, `ENV=prod`, all roles) |
| Scale | 0 to 1 replica. 0 when idle; never more than 1, because realtime fan-out is in-process until Stage 2 |
| Database | Neon free tier, **direct** endpoint (River uses `LISTEN`, which the `-pooler` endpoint breaks) |
| Images | GHCR: `auc-api` and `auc-web`, tagged with the commit and `main` |
| Deploy | `.github/workflows/staging.yml`: after a green `ci` run on main, build and push both images, then update the app. GitHub logs in to Azure over OIDC; no Azure secret is stored in GitHub |
| TLS / URL | The Container Apps ingress: `https://auc-staging.<env domain>.azurecontainerapps.io` |

## What to expect

- **First request after idle** takes a few seconds (start, migrations, Neon waking up). If the
  previous replica was killed instead of stopped, the first command on an auction can wait up to
  10 s for its lease.
- **Periodic jobs** (Twitch reconcile, cleanups) only run while a replica is up.
- **Twitch webhooks** wake the app. A slow cold start can miss Twitch's deadline; Twitch retries,
  but repeated misses revoke the subscription. For a long channel-points test, open the board
  first: an open WebSocket counts as an active request, which should keep the replica up (to be
  confirmed on the first real test).

## One-time setup

1. **Neon:** create a project in an EU region close to Frankfurt (AWS `eu-central-1`). Copy the
   connection string of the **direct** endpoint (not `-pooler`) and change `sslmode=require` to
   `sslmode=verify-full`.
2. **GitHub token for pulling images:** a classic personal access token with only
   `read:packages`. Container Apps uses it to pull from GHCR.
3. **Images:** merge this to main. After CI, the `staging` workflow builds and pushes both
   images; its deploy job is skipped until step 4 has run.
4. **Azure:** install the CLI (`brew install azure-cli`), `az login`, and pick the subscription
   to use (`az account set -s <id>`). Then, from the repo root:

   ```sh
   AZ_SUBSCRIPTION=<subscription id> \
   DATABASE_URL='postgres://…neon.tech/neondb?sslmode=verify-full&channel_binding=require' \
   TWITCH_CLIENT_ID=… TWITCH_CLIENT_SECRET=… \
   GHCR_PULL_TOKEN=ghp_… \
   deploy/staging/setup.sh
   ```

   It asks before changing anything and prints a new `ENCRYPTION_KEY`: keep it (a password
   manager). Pass it as `ENCRYPTION_KEY=…` when re-running the script, or everyone is logged out
   and stored Twitch tokens become unreadable.
5. **Twitch:** add the three redirect URLs the script prints to the Twitch app.

From then on every green push to main deploys. Run the workflow by hand from the Actions tab
(`staging` → Run workflow) to redeploy.

## Cost

With nothing running, the app costs nothing; while a replica is up it uses 0.5 vCPU and 1 GiB,
which the monthly Container Apps free allowance covers for light testing. Log Analytics (the
container logs) is billed by volume, which is small at this log level. Neon free has no cost.
Check the Azure pricing pages for the current allowances.

## Remove it

```sh
az group delete -n auc-staging
az ad app delete --id "$(gh variable get AZURE_CLIENT_ID)"
gh variable delete AZURE_CLIENT_ID   # and the other AZURE_* variables
```
