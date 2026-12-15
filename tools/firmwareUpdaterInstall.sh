#!/usr/bin/env bash
set -euo pipefail

# Podman equivalent of docker-compose.yml. Uses a bridge network with DNS
# disabled; the updater reaches the registry by its container IP address.
#
# Usage:
#   tools/firmwareUpdaterInstall.sh up
#   tools/firmwareUpdaterInstall.sh down [--volumes]
#   tools/firmwareUpdaterInstall.sh logs [registry|firmware-updater]
#   tools/firmwareUpdaterInstall.sh status
# Set FIRMWARE_IMAGE to pin a release instead of using the latest image.

NETWORK_NAME="firmware-net"
REGISTRY_VOLUME="registry-data"
FIRMWARE_VOLUME="firmware-data"
REGISTRY_CONTAINER="oras-registry"
FIRMWARE_CONTAINER="firmware-updater"
REGISTRY_IMAGE="ghcr.io/oras-project/registry:latest"
FIRMWARE_IMAGE="${FIRMWARE_IMAGE:-ghcr.io/openchami/firmware-updater:latest}"

PROJECT_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
CERTS_DIR="${PROJECT_ROOT}/certs"
SECRETS_FILE="${PROJECT_ROOT}/secrets.json"

usage() {
    echo "Usage: $0 [up|down [--volumes]|logs [registry|firmware-updater]|status]" >&2
    exit 1
}

require_command() {
    if ! command -v "$1" >/dev/null 2>&1; then
        echo "error: $1 was not found on PATH" >&2
        exit 1
    fi
}

network_error() {
    echo "error: Podman could not create or inspect network ${NETWORK_NAME}; see its error above." >&2
    echo "If Podman reports missing CNI plugins, install containernetworking-plugins (Fedora/RHEL) or containernetworking-plugins (Debian/Ubuntu)." >&2
    echo "Ensure bridge, portmap, firewall, and tuning are executable in Podman's configured CNI plugin directory (shown in its warning)." >&2
    echo "If they are installed elsewhere, set cni_plugin_dirs in containers.conf to their actual directory, then rerun $0 up." >&2
    exit 1
}

wait_for_registry_health() {
    echo "Waiting for registry to become healthy..."
    for _ in $(seq 1 30); do
        status="$(podman inspect --format '{{.State.Health.Status}}' "$REGISTRY_CONTAINER" 2>/dev/null || echo starting)"
        if [[ "$status" == "healthy" ]]; then
            echo "Registry is healthy."
            return 0
        fi
        sleep 2
    done
    echo "error: registry did not become healthy in time" >&2
    podman logs "$REGISTRY_CONTAINER" || true
    exit 1
}

cmd_up() {
    if [[ ! -f "${CERTS_DIR}/registry.crt" && ! -f "${CERTS_DIR}/registry.key" ]]; then
        mkdir -p "$CERTS_DIR"
        openssl req -x509 -newkey rsa:4096 -nodes -sha256 -days 365 \
            -keyout "${CERTS_DIR}/registry.key" \
            -out "${CERTS_DIR}/registry.crt"
    fi
    if [[ ! -f "${CERTS_DIR}/registry.crt" || ! -f "${CERTS_DIR}/registry.key" ]]; then
        echo "error: expected TLS cert/key at ${CERTS_DIR}/registry.crt and ${CERTS_DIR}/registry.key" >&2
        exit 1
    fi
    if [[ ! -f "$SECRETS_FILE" ]]; then
        echo "error: expected encrypted secrets store at ${SECRETS_FILE}" >&2
        exit 1
    fi
    if [[ -z "${MASTER_KEY:-}" ]]; then
        echo "error: set MASTER_KEY to the key used to encrypt ${SECRETS_FILE}" >&2
        exit 1
    fi

    if podman network exists "$NETWORK_NAME"; then
        if ! dns_enabled="$(podman network inspect --format '{{.DNSEnabled}}' "$NETWORK_NAME")"; then
            network_error
        fi
        if [[ "$dns_enabled" == "true" ]]; then
            echo "error: network ${NETWORK_NAME} has DNS enabled; remove it and rerun to recreate it with --disable-dns" >&2
            exit 1
        fi
    else
        if ! podman network create --disable-dns "$NETWORK_NAME"; then
            network_error
        fi
    fi

    podman volume exists "$REGISTRY_VOLUME" || podman volume create "$REGISTRY_VOLUME"
    podman volume exists "$FIRMWARE_VOLUME" || podman volume create "$FIRMWARE_VOLUME"

    echo "Starting $REGISTRY_CONTAINER..."
    podman run -d --replace \
        --name "$REGISTRY_CONTAINER" \
        --network "$NETWORK_NAME" \
        --restart unless-stopped \
        -p 5000:5000 \
        -e REGISTRY_STORAGE_FILESYSTEM_ROOTDIRECTORY=/var/lib/registry \
        -e REGISTRY_HTTP_ADDR=:5000 \
        -e REGISTRY_HTTP_TLS_CERTIFICATE=/certs/registry.crt \
        -e REGISTRY_HTTP_TLS_KEY=/certs/registry.key \
        -v "${REGISTRY_VOLUME}:/var/lib/registry" \
        -v "${CERTS_DIR}:/certs:ro" \
        --health-cmd "wget --no-check-certificate -qO- https://localhost:5000/v2/ || exit 1" \
        --health-interval 10s \
        --health-timeout 10s \
        --health-retries 10 \
        "$REGISTRY_IMAGE"

    wait_for_registry_health

    registry_ip="$(podman inspect --format '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$REGISTRY_CONTAINER")"
    if [[ -z "$registry_ip" || "$registry_ip" == "<no value>" ]]; then
        echo "error: could not determine the registry container IP address" >&2
        exit 1
    fi

    echo "Starting $FIRMWARE_CONTAINER from $FIRMWARE_IMAGE..."
    podman run -d --replace --pull=always \
        --name "$FIRMWARE_CONTAINER" \
        --network "$NETWORK_NAME" \
        --restart unless-stopped \
        -p 8090:8090 \
        -e MASTER_KEY="$MASTER_KEY" \
        -e FIRMWARE_UPDATER_PORT=8090 \
        -e FIRMWARE_UPDATER_HOST=0.0.0.0 \
        -e FIRMWARE_UPDATER_REGISTRY_HOST="${registry_ip}:5000/firmware" \
        -e FIRMWARE_UPDATER_REPOSITORY_INSECURE_TLS=true \
        -e FIRMWARE_UPDATER_DEBUG=true \
        -v "${FIRMWARE_VOLUME}:/home/firmware/data" \
        -v "${SECRETS_FILE}:/home/firmware/data/secrets.json:rw,U" \
        "$FIRMWARE_IMAGE"

    echo "Both containers are running."
    podman ps --filter "name=${REGISTRY_CONTAINER}" --filter "name=${FIRMWARE_CONTAINER}"
}

cmd_down() {
    echo "Stopping and removing containers..."
    podman rm -f "$FIRMWARE_CONTAINER" >/dev/null 2>&1 || true
    podman rm -f "$REGISTRY_CONTAINER" >/dev/null 2>&1 || true

    if [[ "${1:-}" == "--volumes" ]]; then
        echo "Removing volumes..."
        podman volume rm "$FIRMWARE_VOLUME" "$REGISTRY_VOLUME" >/dev/null 2>&1 || true
    fi

    echo "Removing network..."
    podman network rm "$NETWORK_NAME" >/dev/null 2>&1 || true
}

cmd_logs() {
    local target="${1:-$FIRMWARE_CONTAINER}"
    case "$target" in
        registry) podman logs -f "$REGISTRY_CONTAINER" ;;
        firmware-updater) podman logs -f "$FIRMWARE_CONTAINER" ;;
        *) echo "error: unknown target '$target' (expected registry or firmware-updater)" >&2; exit 1 ;;
    esac
}

cmd_status() {
    podman ps -a --filter "name=${REGISTRY_CONTAINER}" --filter "name=${FIRMWARE_CONTAINER}"
}

require_command podman

case "${1:-}" in
    up) cmd_up ;;
    down) shift; cmd_down "${1:-}" ;;
    logs) shift; cmd_logs "${1:-}" ;;
    status) cmd_status ;;
    *) usage ;;
esac
