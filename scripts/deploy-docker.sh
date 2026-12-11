#!/usr/bin/env bash
# Deploy de la API al host docker de Synappta (back-dev.synappta.cloud).
#
# Uso:  bash scripts/deploy-docker.sh [rama]
#       TARGET=root@179.236.65.62 bash scripts/deploy-docker.sh develop
#
# Qué hace (idempotente):
#   1. Entra por SSH al host y descubre el working_dir del servicio "api" en
#      docker compose (por labels del contenedor; fallback: busca el compose).
#   2. git fetch + checkout <rama> + pull --ff-only (nunca toca el .env).
#   3. docker compose up -d --build y espera /healthz con 200.
#
# Requiere una llave SSH autorizada en el host (~/.ssh/synapta_deploy).
# El deploy viejo con binario suelto (deploy-sslip.sh) quedó obsoleto.
set -euo pipefail

BRANCH="${1:-develop}"
TARGET="${TARGET:-root@179.236.65.62}"
SSH_KEY="${SSH_KEY:-$HOME/.ssh/synapta_deploy}"
HEALTH="${HEALTH_URL:-https://back-dev.synappta.cloud/healthz}"
SSH_OPTS=(-o BatchMode=yes -o StrictHostKeyChecking=accept-new -o ConnectTimeout=10 -i "$SSH_KEY")

echo "==> Deploy de la API (rama $BRANCH) a $TARGET"
ssh "${SSH_OPTS[@]}" "$TARGET" bash -s -- "$BRANCH" <<'REMOTE'
set -euo pipefail
BRANCH="$1"

DIR=""
while IFS='|' read -r svc dir; do
  [ "$svc" = "api" ] && [ -n "$dir" ] && { DIR="$dir"; break; }
done < <(
  docker ps -aq 2>/dev/null | while read -r id; do
    docker inspect --format '{{index .Config.Labels "com.docker.compose.service"}}|{{index .Config.Labels "com.docker.compose.project.working_dir"}}' "$id" 2>/dev/null || true
  done | sort -u
)

if [ -z "$DIR" ]; then
  for f in $(find /root /opt /srv /home -maxdepth 4 -name docker-compose.yml 2>/dev/null); do
    if grep -qE "^  api:" "$f"; then DIR="$(dirname "$f")"; break; fi
  done
fi

[ -n "$DIR" ] || { echo "no encontre el repo del servicio 'api' en el host" >&2; exit 1; }
echo "==> repo en el host: $DIR"

cd "$DIR"
if [ -d .git ]; then
  echo "==> git: $(git remote get-url origin) @ $(git rev-parse --abbrev-ref HEAD)"
  git fetch --prune origin
  git checkout "$BRANCH"
  git pull --ff-only
  echo "==> HEAD: $(git log -1 --format='%h %s')"
else
  echo "AVISO: $DIR no es un repo git; solo se reconstruye la imagen" >&2
fi

echo "==> docker compose up -d --build"
docker compose up -d --build
docker compose ps
REMOTE

echo "==> Esperando health en $HEALTH"
for i in $(seq 1 30); do
  CODE=$(curl -s -o /dev/null -w '%{http_code}' --max-time 8 "$HEALTH" || true)
  if [ "$CODE" = "200" ]; then
    echo "OK $HEALTH -> 200"
    printf 'readyz: '; curl -s --max-time 8 "${HEALTH%/healthz}/readyz"; echo
    exit 0
  fi
  sleep 3
done

echo "el health $HEALTH no respondio 200 en 90s — revisar: docker compose logs --tail=80" >&2
exit 1