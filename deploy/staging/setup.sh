#!/usr/bin/env bash
# One-time setup of the staging environment on Azure Container Apps (deploy/staging/README.md).
# Creates the resource group, the Container Apps environment and the app (web + api containers,
# scale 0..1), an Entra app that GitHub Actions logs in as (OIDC, no stored Azure secret), and
# sets the repository variables the staging workflow reads.
#
# Run it yourself after `az login`; it never picks a subscription for you. Re-running it updates
# the app's configuration and secrets and keeps the rest.
#
# Required environment:
#   AZ_SUBSCRIPTION        the subscription id to use (checked against `az account show`)
#   DATABASE_URL           Neon *direct* connection string (not -pooler; River uses LISTEN),
#                          with sslmode=verify-full
#   TWITCH_CLIENT_ID, TWITCH_CLIENT_SECRET
#   GHCR_PULL_TOKEN        GitHub classic token with only read:packages, for pulling the images
# Optional:
#   ENCRYPTION_KEY         default: a new one (keep it; changing it logs everyone out and makes
#                          stored Twitch tokens unreadable)
#   TWITCH_EVENTSUB_SECRET default: a new random one
#   LOCATION (germanywestcentral), RG (auc-staging), APP (auc-staging), IMAGE_TAG (main)
set -euo pipefail

: "${AZ_SUBSCRIPTION:?set AZ_SUBSCRIPTION to the subscription id to deploy into}"
: "${DATABASE_URL:?set DATABASE_URL (Neon direct endpoint, sslmode=verify-full)}"
: "${TWITCH_CLIENT_ID:?}" "${TWITCH_CLIENT_SECRET:?}" "${GHCR_PULL_TOKEN:?}"
LOCATION=${LOCATION:-germanywestcentral}
RG=${RG:-auc-staging}
APP=${APP:-auc-staging}
ENV_NAME=${ENV_NAME:-auc-staging-env}
IMAGE_TAG=${IMAGE_TAG:-main}
REPO=$(gh repo view --json nameWithOwner -q .nameWithOwner)
OWNER=${REPO%%/*}
GHCR_USER=${GHCR_USER:-$OWNER}

case "$DATABASE_URL" in
  *-pooler.*) echo "DATABASE_URL is Neon's pooled endpoint; use the direct one (River needs LISTEN)" >&2; exit 1 ;;
esac
case "$DATABASE_URL" in
  *sslmode=verify-full*) ;;
  *) echo "DATABASE_URL must use sslmode=verify-full (the server refuses anything else with ENV=prod)" >&2; exit 1 ;;
esac

current=$(az account show --query id -o tsv)
if [ "$current" != "$AZ_SUBSCRIPTION" ]; then
  echo "az is on subscription $current, not $AZ_SUBSCRIPTION. Run: az account set -s $AZ_SUBSCRIPTION" >&2
  exit 1
fi
echo "Subscription: $(az account show --query '[name, id]' -o tsv | paste -sd' ' -)"
echo "Tenant:       $(az account show --query tenantId -o tsv)"
read -r -p "Create or update staging in this subscription? [y/N] " ok
[ "$ok" = "y" ] || exit 1

if [ -z "${ENCRYPTION_KEY:-}" ]; then
  ENCRYPTION_KEY=$(cd "$(dirname "$0")/../../backend" && CGO_ENABLED=0 go run ./cmd/api keygen 2>/dev/null)
  echo "New ENCRYPTION_KEY generated. Save it somewhere safe (a password manager):"
  echo "  $ENCRYPTION_KEY"
fi
TWITCH_EVENTSUB_SECRET=${TWITCH_EVENTSUB_SECRET:-$(openssl rand -hex 32)}

az extension add --name containerapp --upgrade --only-show-errors
az provider register -n Microsoft.App --wait -o none
az provider register -n Microsoft.OperationalInsights --wait -o none

az group create -n "$RG" -l "$LOCATION" -o none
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
        value: $(sq "$TWITCH_EVENTSUB_SECRET")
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
          - { name: DATABASE_URL, secretRef: database-url }
          - { name: ENCRYPTION_KEY, secretRef: encryption-key }
          - { name: TWITCH_CLIENT_ID, value: "$TWITCH_CLIENT_ID" }
          - { name: TWITCH_CLIENT_SECRET, secretRef: twitch-client-secret }
          - { name: TWITCH_EVENTSUB_SECRET, secretRef: twitch-eventsub-secret }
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
if ! az ad app federated-credential list --id "$CLIENT_ID" --query "[?name=='github-main']" -o tsv | grep -q .; then
  az ad app federated-credential create --id "$CLIENT_ID" -o none --parameters "{
    \"name\": \"github-main\",
    \"issuer\": \"https://token.actions.githubusercontent.com\",
    \"subject\": \"repo:$REPO:ref:refs/heads/main\",
    \"audiences\": [\"api://AzureADTokenExchange\"]
  }"
fi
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
