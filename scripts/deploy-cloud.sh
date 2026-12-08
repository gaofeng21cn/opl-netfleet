#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"

DEPLOY_HOST="${DEPLOY_HOST:-opl-hub-hk}"
DEPLOY_COMPOSE_DIR="${DEPLOY_COMPOSE_DIR:-/opt/opl-hub}"
DEPLOY_SERVICE="${DEPLOY_SERVICE:-opl-netfleet-cloud}"
DEPLOY_CONTAINER="${DEPLOY_CONTAINER:-opl-hub-opl-netfleet-cloud-1}"
DEPLOY_IMAGE="${DEPLOY_IMAGE:-opl-netfleet-cloud:prod}"
DEPLOY_PORT="${DEPLOY_PORT:-8788}"
DEPLOY_SQLITE_FILE="${DEPLOY_SQLITE_FILE:-/opt/opl-hub/netfleet/data/netfleet.sqlite}"
DEPLOY_PUBLIC_ORIGIN="${DEPLOY_PUBLIC_ORIGIN:-}"

MODE="full"
SKIP_CHECK=0
SKIP_SMOKE=0

while [ "$#" -gt 0 ]; do
  case "$1" in
    --ui-only)
      MODE="ui-only"
      shift
      ;;
    --skip-check)
      SKIP_CHECK=1
      shift
      ;;
    --skip-smoke)
      SKIP_SMOKE=1
      shift
      ;;
    -h|--help)
      cat <<'EOF'
Usage: ./scripts/deploy-cloud.sh [--ui-only] [--skip-check] [--skip-smoke]

Environment overrides:
  DEPLOY_HOST           SSH host alias (default: opl-hub-hk)
  DEPLOY_COMPOSE_DIR    Remote docker compose root (default: /opt/opl-hub)
  DEPLOY_SERVICE        Compose service name (default: opl-netfleet-cloud)
  DEPLOY_CONTAINER      Container name (default: opl-hub-opl-netfleet-cloud-1)
  DEPLOY_IMAGE          Image tag (default: opl-netfleet-cloud:prod)
  DEPLOY_SQLITE_FILE    Host SQLite DB path for pre/post quick_check
  DEPLOY_PUBLIC_ORIGIN  Optional public HTTPS origin for post-deploy probe
EOF
      exit 0
      ;;
    *)
      echo "Unknown option: $1" >&2
      exit 2
      ;;
  esac
done

log() {
  printf '[deploy-cloud] %s\n' "$*"
}

if [ "$SKIP_CHECK" -ne 1 ]; then
  log "Running local build + test gate (./scripts/check-cloud.sh)..."
  "$ROOT_DIR/scripts/check-cloud.sh"
fi

verify_remote_health() {
  ssh "$DEPLOY_HOST" "DEPLOY_CONTAINER='$DEPLOY_CONTAINER' DEPLOY_PORT='$DEPLOY_PORT' DEPLOY_SQLITE_FILE='$DEPLOY_SQLITE_FILE' bash -s" <<'EOF'
set -euo pipefail
dkr() {
  if docker info >/dev/null 2>&1; then
    docker "$@"
  else
    sudo -n docker "$@"
  fi
}

ready=0
for _ in $(seq 1 25); do
  if dkr exec "$DEPLOY_CONTAINER" node -e "
    Promise.all([
      fetch('http://127.0.0.1:${DEPLOY_PORT}/readyz'),
      fetch('http://127.0.0.1:${DEPLOY_PORT}/readyz', { method: 'HEAD' }),
      fetch('http://127.0.0.1:${DEPLOY_PORT}/', { method: 'HEAD' }),
      fetch('http://127.0.0.1:${DEPLOY_PORT}/favicon.svg')
    ]).then(async ([r1, r2, r3, r4]) => {
      const body = await r1.json();
      const svg = await r4.text();
      if (r1.status === 200 && body.status === 'ok' && r2.status === 200 && r3.status === 200 && r4.status === 200 && svg.includes('<svg')) {
        process.exit(0);
      }
      process.exit(1);
    }).catch(() => process.exit(1));
  " >/dev/null 2>&1; then
    ready=1
    break
  fi
  sleep 1
done

if [ "$ready" -ne 1 ]; then
  echo "Remote container readiness probe failed" >&2
  exit 1
fi

oom_adj="$(dkr inspect -f '{{.HostConfig.OomScoreAdj}}' "$DEPLOY_CONTAINER")"
echo "OomScoreAdj=${oom_adj}"

if command -v sqlite3 >/dev/null 2>&1; then
  if [ -r "$DEPLOY_SQLITE_FILE" ]; then
    qc="$(sqlite3 "$DEPLOY_SQLITE_FILE" 'PRAGMA quick_check;')"
    echo "SQLite quick_check=${qc}"
    [ "$qc" = "ok" ]
  elif sudo -n test -f "$DEPLOY_SQLITE_FILE" 2>/dev/null; then
    qc="$(sudo -n sqlite3 "$DEPLOY_SQLITE_FILE" 'PRAGMA quick_check;')"
    echo "SQLite quick_check=${qc}"
    [ "$qc" = "ok" ]
  fi
fi
EOF
}

if [ "$MODE" = "ui-only" ]; then
  log "Deploying frontend static bundle (--ui-only) to ${DEPLOY_HOST}:${DEPLOY_CONTAINER}..."
  chmod -R a+rX "$ROOT_DIR/cloud/web"
  tar -C "$ROOT_DIR/cloud/web" -czf - . | ssh "$DEPLOY_HOST" "
    set -euo pipefail
    dkr() { if docker info >/dev/null 2>&1; then docker \"\$@\"; else sudo -n docker \"\$@\"; fi; }
    dkr exec -u root '$DEPLOY_CONTAINER' sh -c 'rm -rf /app/web.next && mkdir -p /app/web.next'
    dkr exec -i -u root '$DEPLOY_CONTAINER' tar -xzf - -C /app/web.next
    dkr exec -u root '$DEPLOY_CONTAINER' sh -c 'chmod -R a+rX /app/web.next && rm -rf /app/web.prev && mv /app/web /app/web.prev && mv /app/web.next /app/web && rm -rf /app/web.prev'
  "
  verify_remote_health
else
  log "Building zero-runtime-dependency linux/amd64 image (${DEPLOY_IMAGE}) locally..."
  docker build --platform linux/amd64 -t "$DEPLOY_IMAGE" "$ROOT_DIR/cloud"

  if [ "$SKIP_SMOKE" -ne 1 ]; then
    log "Running local container smoke test..."
    node "$ROOT_DIR/cloud/tests/container-smoke.mjs" "$DEPLOY_IMAGE"
  fi

  ROLLBACK_IMAGE="${DEPLOY_IMAGE%:*}:rollback"
  log "Checking remote pre-flight & tagging rollback image (${ROLLBACK_IMAGE}) on ${DEPLOY_HOST}..."
  ssh "$DEPLOY_HOST" "
    set -euo pipefail
    dkr() { if docker info >/dev/null 2>&1; then docker \"\$@\"; else sudo -n docker \"\$@\"; fi; }
    if command -v sqlite3 >/dev/null 2>&1; then
      if [ -r '$DEPLOY_SQLITE_FILE' ]; then
        qc=\$(sqlite3 '$DEPLOY_SQLITE_FILE' 'PRAGMA quick_check;')
        [ \"\$qc\" = 'ok' ]
      elif sudo -n test -f '$DEPLOY_SQLITE_FILE' 2>/dev/null; then
        qc=\$(sudo -n sqlite3 '$DEPLOY_SQLITE_FILE' 'PRAGMA quick_check;')
        [ \"\$qc\" = 'ok' ]
      fi
    fi
    if dkr image inspect '$DEPLOY_IMAGE' >/dev/null 2>&1; then
      dkr tag '$DEPLOY_IMAGE' '$ROLLBACK_IMAGE'
    fi
  "

  log "Streaming compressed image to ${DEPLOY_HOST} (no remote npm/vite build)..."
  docker save "$DEPLOY_IMAGE" | gzip -1 | ssh "$DEPLOY_HOST" '
    set -euo pipefail
    if docker info >/dev/null 2>&1; then
      gunzip | docker load
    else
      gunzip | sudo -n docker load
    fi
  '

  log "Rolling out ${DEPLOY_SERVICE} via docker compose..."
  ssh "$DEPLOY_HOST" "
    set -euo pipefail
    cd '$DEPLOY_COMPOSE_DIR'
    if docker info >/dev/null 2>&1; then
      docker compose up -d '$DEPLOY_SERVICE'
    else
      sudo -n docker compose up -d '$DEPLOY_SERVICE'
    fi
  "

  if ! verify_remote_health; then
    log "ERROR: Post-deploy verification failed! Rolling back to ${ROLLBACK_IMAGE}..."
    ssh "$DEPLOY_HOST" "
      set -euo pipefail
      dkr() { if docker info >/dev/null 2>&1; then docker \"\$@\"; else sudo -n docker \"\$@\"; fi; }
      if dkr image inspect '$ROLLBACK_IMAGE' >/dev/null 2>&1; then
        dkr tag '$ROLLBACK_IMAGE' '$DEPLOY_IMAGE'
        cd '$DEPLOY_COMPOSE_DIR' && dkr compose up -d '$DEPLOY_SERVICE'
      fi
    "
    exit 1
  fi
fi

if [ -n "$DEPLOY_PUBLIC_ORIGIN" ]; then
  log "Verifying public HTTPS origin ${DEPLOY_PUBLIC_ORIGIN}..."
  curl -fsSI --retry 5 --retry-delay 1 --retry-connrefused "${DEPLOY_PUBLIC_ORIGIN}/readyz" >/dev/null
  curl -fsSI --retry 5 --retry-delay 1 --retry-connrefused "${DEPLOY_PUBLIC_ORIGIN}/" >/dev/null
  curl -fsS --retry 5 --retry-delay 1 --retry-connrefused "${DEPLOY_PUBLIC_ORIGIN}/favicon.svg" | grep -q '<svg'
fi

log "Deployment completed and verified."
