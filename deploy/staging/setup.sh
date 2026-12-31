#!/usr/bin/env bash
# One-time setup of the staging environment on Azure (deploy/staging/README.md). Creates the
# resource group, an Azure Database for PostgreSQL Flexible Server, the Container Apps
# environment and the app (web + api containers, scale 0..1), an Entra app that GitHub Actions
# logs in as (OIDC, no stored Azure secret), and sets the repository variables the staging
# workflow reads.
#
# Run it after `az login`; it never picks a subscription for you. Re-running it updates the
# app's configuration and secrets and keeps the rest.
#
# Settings come from the environment or from deploy/staging/.env.staging (git-ignored), which
# the script reads first. Values it generates are appended to that file (mode 600) and never
# printed, so re-runs reuse them:
#   AZ_SUBSCRIPTION        required: the subscription id to use (checked against `az account show`)
#   TWITCH_CLIENT_ID, TWITCH_CLIENT_SECRET   required
#   GHCR_PULL_TOKEN        required: GitHub classic token with only read:packages
#   DATABASE_URL           optional: an existing database (sslmode=verify-full; for Neon the
#                          direct endpoint, not -pooler, since River uses LISTEN). Without it the
#                          script creates the Flexible Server and writes DATABASE_URL.
#   ENCRYPTION_KEY         generated if missing. Keep it: changing it logs everyone out and makes
#                          stored Twitch tokens unreadable.
#   TWITCH_EVENTSUB_SECRET generated if missing
#   ANTHROPIC_API_KEY, OPENAI_API_KEY   optional: AI checks (M6). Leave one out and a re-run
#                          removes it from the app.
#   CATALOG_CONTACT_URL    optional: where Wikimedia can reach you (http(s) or mailto: URL). Needed
#                          to import titles from Wikidata (M6); nothing imports by itself.
#   LOCATION (germanywestcentral), PG_LOCATION (switzerlandnorth), RG (auc-staging),
#   APP (auc-staging), IMAGE_TAG (main)
#   ASSUME_YES=1           skip the confirmation prompt
set -euo pipefail

cd "$(dirname "$0")/../.."
ENV_FILE=deploy/staging/.env.staging
if [ -f "$ENV_FILE" ]; then
  set -a
  # shellcheck disable=SC1090
  . "$ENV_FILE"
  set +a
fi
touch "$ENV_FILE"
chmod 600 "$ENV_FILE"
# remember NAME VALUE: append a generated value to the env file (never printed).
remember() {
  local q="'"
  printf "%s='%s'\n" "$1" "${2//$q/$q\\$q$q}" >>"$ENV_FILE"
}

: "${AZ_SUBSCRIPTION:?set AZ_SUBSCRIPTION to the subscription id to deploy into}"
: "${TWITCH_CLIENT_ID:?}" "${TWITCH_CLIENT_SECRET:?}" "${GHCR_PULL_TOKEN:?}"
LOCATION=${LOCATION:-germanywestcentral}
# New subscriptions often may not create PostgreSQL in every region (Germany West Central and
# West Europe refused ours: "location is restricted"). Zurich is the nearest that allowed it.
# Check a region with: az postgres flexible-server list-skus -l <region> --query '[0].reason'
PG_LOCATION=${PG_LOCATION:-switzerlandnorth}
RG=${RG:-auc-staging}
APP=${APP:-auc-staging}
ENV_NAME=${ENV_NAME:-auc-staging-env}
IMAGE_TAG=${IMAGE_TAG:-main}
REPO=$(gh repo view --json nameWithOwner -q .nameWithOwner)
OWNER=${REPO%%/*}
GHCR_USER=${GHCR_USER:-$OWNER}

if [ -n "${DATABASE_URL:-}" ]; then
  case "$DATABASE_URL" in
    *-pooler.*) echo "DATABASE_URL is Neon's pooled endpoint; use the direct one (River needs LISTEN)" >&2; exit 1 ;;
  esac
  case "$DATABASE_URL" in
    *sslmode=verify-full*) ;;
    *) echo "DATABASE_URL must use sslmode=verify-full (the server refuses anything else with ENV=prod)" >&2; exit 1 ;;
  esac
fi

current=$(az account show --query id -o tsv)
if [ "$current" != "$AZ_SUBSCRIPTION" ]; then
  echo "az is on subscription $current, not $AZ_SUBSCRIPTION. Run: az account set -s $AZ_SUBSCRIPTION" >&2
  exit 1
fi
echo "Subscription: $(az account show --query '[name, id]' -o tsv | paste -sd' ' -)"
echo "Tenant:       $(az account show --query tenantId -o tsv)"
if [ "${ASSUME_YES:-}" != "1" ]; then
  read -r -p "Create or update staging in this subscription? [y/N] " ok
  [ "$ok" = "y" ] || exit 1
fi

if [ -z "${ENCRYPTION_KEY:-}" ]; then
  ENCRYPTION_KEY=$(cd backend && CGO_ENABLED=0 go run ./cmd/api keygen 2>/dev/null)
  remember ENCRYPTION_KEY "$ENCRYPTION_KEY"
  echo "New ENCRYPTION_KEY saved to $ENV_FILE; copy it to a password manager too."
fi
if [ -z "${TWITCH_EVENTSUB_SECRET:-}" ]; then
  TWITCH_EVENTSUB_SECRET=$(openssl rand -hex 32)
  remember TWITCH_EVENTSUB_SECRET "$TWITCH_EVENTSUB_SECRET"
fi

az extension add --name containerapp --upgrade --only-show-errors
az provider register -n Microsoft.App --wait -o none
az provider register -n Microsoft.OperationalInsights --wait -o none
az provider register -n Microsoft.DBforPostgreSQL --wait -o none

az group create -n "$RG" -l "$LOCATION" -o none

# Database: Azure Database for PostgreSQL Flexible Server, the smallest burstable size (B1ms,
# 32 GB), which the Azure free account covers for 12 months. Public access limited to Azure
# services (0.0.0.0): Container Apps on the consumption plan has no fixed outbound address.
# TLS is required by the server and verified by the app (verify-full).
if [ -z "${DATABASE_URL:-}" ]; then
  PG_SERVER=$(az postgres flexible-server list -g "$RG" --query '[0].name' -o tsv)
  if [ -z "$PG_SERVER" ]; then
    PG_SERVER="$APP-pg-$(openssl rand -hex 3)" # the name is a global DNS name
    PG_PASSWORD=$(openssl rand -base64 48 | tr -dc 'A-Za-z0-9' | cut -c1-40)
    echo "Creating PostgreSQL server $PG_SERVER (takes several minutes)…"
    az postgres flexible-server create -g "$RG" -n "$PG_SERVER" -l "$PG_LOCATION" \
      --tier Burstable --sku-name Standard_B1ms --storage-size 32 --version 17 \
      --zonal-resiliency Disabled --backup-retention 7 \
      --admin-user aucadmin --admin-password "$PG_PASSWORD" \
      --public-access 0.0.0.0 --yes -o none --only-show-errors
  else
    # Exists from an earlier run whose URL was not saved: set a new password.
    PG_PASSWORD=$(openssl rand -base64 48 | tr -dc 'A-Za-z0-9' | cut -c1-40)
    az postgres flexible-server update -g "$RG" -n "$PG_SERVER" --admin-password "$PG_PASSWORD" -o none
  fi
  az postgres flexible-server db show -g "$RG" -s "$PG_SERVER" -n auc -o none 2>/dev/null ||
    az postgres flexible-server db create -g "$RG" -s "$PG_SERVER" -n auc -o none
  PG_HOST=$(az postgres flexible-server show -g "$RG" -n "$PG_SERVER" --query fullyQualifiedDomainName -o tsv)
  DATABASE_URL="postgres://aucadmin:$PG_PASSWORD@$PG_HOST:5432/auc?sslmode=verify-full"
  remember DATABASE_URL "$DATABASE_URL"
  echo "Database $PG_HOST ready; DATABASE_URL saved to $ENV_FILE."
fi

if ! az containerapp env show -n "$ENV_NAME" -g "$RG" -o none 2>/dev/null; then
  # Consumption only; creates a Log Analytics workspace for the container logs.
  az containerapp env create -n "$ENV_NAME" -g "$RG" -l "$LOCATION" -o none
fi
ENV_ID=$(az containerapp env show -n "$ENV_NAME" -g "$RG" --query id -o tsv)
DOMAIN=$(az containerapp env show -n "$ENV_NAME" -g "$RG" --query properties.defaultDomain -o tsv)
FQDN="$APP.$DOMAIN"
BASE_URL="https://$FQDN"

# The app definition holds secret values: write it to a private temp file and delete it after.
spec=$(mktemp)
trap 'rm -f "$spec"' EXIT
chmod 600 "$spec"
sq() { local q="'"; printf "'%s'" "${1//$q/$q$q}"; } # YAML single-quoted scalar
# Azure refuses empty secrets, so the optional keys are added only when set.
ai_secrets="" ai_env=""
for name in ANTHROPIC_API_KEY OPENAI_API_KEY; do
  if [ -n "${!name:-}" ]; then
    ref=$(printf %s "$name" | tr 'A-Z_' 'a-z-')
    ai_secrets+=$'\n'"      - name: $ref"$'\n'"        value: $(sq "${!name}")"
    ai_env+=$'\n'"          - { name: $name, secretRef: $ref }"
  fi
done
cat >"$spec" <<YAML
location: $LOCATION
name: $APP
type: Microsoft.App/containerApps
properties:
  managedEnvironmentId: $ENV_ID
  configuration:
    activeRevisionsMode: Single
    ingress:
      external: true
      targetPort: 8000
      transport: auto
      allowInsecure: false
    registries:
      - server: ghcr.io
        username: $GHCR_USER
        passwordSecretRef: ghcr-token
    secrets:
      - name: ghcr-token
        value: $(sq "$GHCR_PULL_TOKEN")
      - name: database-url
        value: $(sq "$DATABASE_URL")
      - name: encryption-key
        value: $(sq "$ENCRYPTION_KEY")
      - name: twitch-client-secret
        value: $(sq "$TWITCH_CLIENT_SECRET")
      - name: twitch-eventsub-secret
        value: $(sq "$TWITCH_EVENTSUB_SECRET")$ai_secrets
  template:
    # SHUTDOWN_TIMEOUT 30 s + DRAIN_DELAY 3 s must fit before the platform kills the replica.
    terminationGracePeriodSeconds: 45
    containers:
      - name: web
        image: ghcr.io/$OWNER/auc-web:$IMAGE_TAG
        resources: { cpu: 0.25, memory: 0.5Gi }
      - name: api
        image: ghcr.io/$OWNER/auc-api:$IMAGE_TAG
        resources: { cpu: 0.25, memory: 0.5Gi }
        env:
          - { name: ENV, value: prod }
          - { name: ROLES, value: "api,worker,ingest" }
          - { name: HTTP_ADDR, value: ":8080" }
          - { name: PUBLIC_BASE_URL, value: "$BASE_URL" }
          # Caddy in the same replica is the only trusted proxy and writes one address here.
          - { name: TRUSTED_PROXY_CIDRS, value: "127.0.0.1/32" }
          - { name: CLIENT_IP_HEADER, value: X-Client-IP }
          # B1ms allows about 50 connections; migrations open their own small pool on start.
          - { name: DB_MAX_CONNS, value: "15" }
          - { name: DATABASE_URL, secretRef: database-url }
          - { name: ENCRYPTION_KEY, secretRef: encryption-key }
          - { name: TWITCH_CLIENT_ID, value: "$TWITCH_CLIENT_ID" }
          - { name: TWITCH_CLIENT_SECRET, secretRef: twitch-client-secret }
          - { name: TWITCH_EVENTSUB_SECRET, secretRef: twitch-eventsub-secret }
          # Every user is Pro until billing (M9, m5-design PD5-5); prod refuses to start without it.
          - { name: PLAN_DEFAULT, value: pro }
          # Empty = titles cannot be imported from Wikidata (M6).
          - { name: CATALOG_CONTACT_URL, value: $(sq "${CATALOG_CONTACT_URL:-}") }$ai_env
        probes:
          - type: Startup
            httpGet: { path: /healthz, port: 8080 }
            periodSeconds: 2
            failureThreshold: 30
          - type: Readiness
            httpGet: { path: /readyz, port: 8080 }
            periodSeconds: 5
    scale:
      # Sleeps when idle; at most one replica, because realtime fan-out is in-process until
      # Stage 2 (Valkey).
      minReplicas: 0
      maxReplicas: 1
YAML

if az containerapp show -n "$APP" -g "$RG" -o none 2>/dev/null; then
  az containerapp update -n "$APP" -g "$RG" --yaml "$spec" -o none
else
  az containerapp create -n "$APP" -g "$RG" --yaml "$spec" -o none
fi
echo "Container App: $BASE_URL"

# GitHub Actions → Azure over OIDC: an Entra app trusted for workflow runs on main, allowed to
# change this resource group only.
SP_NAME="$APP-github-deploy"
CLIENT_ID=$(az ad app list --display-name "$SP_NAME" --query '[0].appId' -o tsv)
if [ -z "$CLIENT_ID" ]; then
  CLIENT_ID=$(az ad app create --display-name "$SP_NAME" --query appId -o tsv)
  az ad sp create --id "$CLIENT_ID" -o none
fi
# GitHub's OIDC subject comes in two forms: repo:owner/name:… and, for repositories using
# immutable ids (ours, seen 2026-12-09), repo:owner@<owner id>/name@<repo id>:…. Trust both.
OWNER_ID=$(gh api "repos/$REPO" --jq .owner.id)
REPO_ID=$(gh api "repos/$REPO" --jq .id)
add_subject() { # name subject
  if ! az ad app federated-credential list --id "$CLIENT_ID" --query "[?name=='$1']" -o tsv | grep -q .; then
    az ad app federated-credential create --id "$CLIENT_ID" -o none --parameters "{
      \"name\": \"$1\",
      \"issuer\": \"https://token.actions.githubusercontent.com\",
      \"subject\": \"$2\",
      \"audiences\": [\"api://AzureADTokenExchange\"]
    }"
  fi
}
add_subject github-main "repo:${REPO}:ref:refs/heads/main"
add_subject github-main-ids "repo:${OWNER}@${OWNER_ID}/${REPO#*/}@${REPO_ID}:ref:refs/heads/main"
SCOPE="/subscriptions/$AZ_SUBSCRIPTION/resourceGroups/$RG"
if [ -z "$(az role assignment list --assignee "$CLIENT_ID" --role Contributor --scope "$SCOPE" --query '[0].id' -o tsv)" ]; then
  # A new service principal takes a moment to reach every Entra replica.
  for i in 1 2 3 4 5 6; do
    az role assignment create --assignee "$CLIENT_ID" --role Contributor --scope "$SCOPE" -o none && break
    [ "$i" = 6 ] && exit 1
    sleep 10
  done
fi

gh variable set AZURE_CLIENT_ID --body "$CLIENT_ID"
gh variable set AZURE_TENANT_ID --body "$(az account show --query tenantId -o tsv)"
gh variable set AZURE_SUBSCRIPTION_ID --body "$AZ_SUBSCRIPTION"
gh variable set AZURE_RESOURCE_GROUP --body "$RG"
gh variable set AZURE_CONTAINER_APP --body "$APP"

cat <<EOF

Done. Add these to the Twitch app (dev.twitch.tv/console/apps) as OAuth redirect URLs:
  $BASE_URL/api/v1/auth/twitch/callback
  $BASE_URL/api/v1/integrations/twitch/callback
  $BASE_URL/api/v1/moderators/twitch/callback
Then open $BASE_URL (the first request after idle takes a few seconds).
EOF
