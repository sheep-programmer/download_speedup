#!/usr/bin/env bash
# Convenience wrapper around docker compose for first-time deploys.
# Usage: ./deploy.sh [up|down|restart|logs|status|update]
set -euo pipefail

cd "$(dirname "$0")"

cmd=${1:-up}

ensure_env() {
  if [[ ! -f .env ]]; then
    echo "[deploy] .env not found — copying from .env.example"
    cp .env.example .env
    echo "[deploy] Edit .env to customise limits and allowed domains."
  fi
}

compose() {
  if command -v docker >/dev/null 2>&1 && docker compose version >/dev/null 2>&1; then
    docker compose "$@"
  elif command -v docker-compose >/dev/null 2>&1; then
    docker-compose "$@"
  else
    echo "[deploy] error: neither 'docker compose' nor 'docker-compose' is installed" >&2
    exit 1
  fi
}

case "$cmd" in
  up)
    ensure_env
    compose up -d --build
    compose ps
    echo
    echo "[deploy] running. Try: curl -fsS http://localhost/healthz"
    ;;
  down)
    compose down
    ;;
  restart)
    compose restart
    compose ps
    ;;
  logs)
    compose logs -f --tail=200
    ;;
  status|ps)
    compose ps
    ;;
  update)
    git pull --ff-only
    compose pull
    compose up -d --build
    ;;
  *)
    echo "usage: $0 [up|down|restart|logs|status|update]" >&2
    exit 1
    ;;
esac
