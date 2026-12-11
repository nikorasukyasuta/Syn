#!/usr/bin/env bash
# ==============================================================================
# scripts/ops/grant_all_level4.sh
#
# One-off script to grant all current 18+ Verified human members in the Discord
# server the points needed (600 points) and assign them the Level 4
# ("Level 4 — The Inner Circle") and stacked Level 1–3 roles.
# ==============================================================================

set -Eeuo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_DIR="$(cd -- "${SCRIPT_DIR}/../.." && pwd)"
cd "$PROJECT_DIR"

if [[ -f .env ]]; then
	set -a
	# shellcheck disable=SC1091
	source .env
	set +a
fi

echo "================================================================================"
echo " 👑 Running Kink Utopia One-Off Level 4 Bootstrap (600 Points + Level 1–4 Roles)"
echo "================================================================================"

ONEOFF_BIN="${PROJECT_DIR}/config/.grant_level4_oneoff"
cleanup() {
	rm -f "$ONEOFF_BIN"
}
trap cleanup EXIT

echo "🔨 Building one-off Level 4 bootstrap binary..."
if command -v go >/dev/null 2>&1; then
	CGO_ENABLED=0 go build -ldflags="-w -s" -o "$ONEOFF_BIN" ./cmd/grant_level4/main.go
elif command -v docker >/dev/null 2>&1; then
	docker run --rm \
		-v "${PROJECT_DIR}:/workspace" \
		-w /workspace \
		golang:1.25-alpine \
		sh -c "CGO_ENABLED=0 go build -ldflags='-w -s' -o /workspace/config/.grant_level4_oneoff ./cmd/grant_level4/main.go"
else
	echo "❌ Error: Neither 'go' nor 'docker' was found on PATH." >&2
	exit 1
fi
chmod +x "$ONEOFF_BIN"

# If syn_app is running in Docker (which bridges both external_net and db_internal_net),
# execute the one-off binary inside syn_app's namespace and remove it on exit.
if command -v docker >/dev/null 2>&1 && docker ps --format '{{.Names}}' 2>/dev/null | grep -qx 'syn_app'; then
	echo "🚀 Executing one-off Level 4 bootstrap inside syn_app network namespace..."
	docker exec syn_app /app/config/.grant_level4_oneoff "$@"
else
	echo "🚀 Executing one-off Level 4 bootstrap on host..."
	"$ONEOFF_BIN" "$@"
fi
