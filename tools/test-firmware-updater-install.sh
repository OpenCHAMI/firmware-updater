#!/usr/bin/env bash
set -euo pipefail

PROJECT_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
TEST_ROOT="$(mktemp -d)"
trap 'rm -rf "$TEST_ROOT"' EXIT

mkdir -p "$TEST_ROOT/tools" "$TEST_ROOT/certs" "$TEST_ROOT/bin"
cp "$PROJECT_ROOT/tools/firmwareUpdaterInstall.sh" "$TEST_ROOT/tools/"
touch "$TEST_ROOT/certs/registry.crt" "$TEST_ROOT/certs/registry.key" "$TEST_ROOT/secrets.json"

cat > "$TEST_ROOT/bin/podman" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$*" >> "$PODMAN_CALLS"
case "$1 $2" in
    "network inspect") echo false ;;
    "inspect --format")
        case "$3" in
            *Health.Status*) echo healthy ;;
            *IPAddress*) echo 192.0.2.10 ;;
        esac
        ;;
    "run -d")
        if [[ "$*" == *"--name firmware-updater "* ]]; then
            [[ "$*" == *"--replace --pull=always "* ]]
            [[ "$*" == *"-v firmware-data:/home/firmware/data "* ]]
            [[ "$*" == *"/secrets.json:/home/firmware/data/secrets.json:rw,U "* ]]
            [[ "${@: -1}" == "$EXPECTED_IMAGE" ]]
            if [[ "${FAIL_PULL:-false}" == true ]]; then
                echo "error: simulated image pull failure" >&2
                exit 125
            fi
        fi
        ;;
esac
EOF
chmod +x "$TEST_ROOT/bin/podman"
export PATH="$TEST_ROOT/bin:$PATH"
export MASTER_KEY=test-key
export PODMAN_CALLS="$TEST_ROOT/podman-calls"
unset FIRMWARE_IMAGE

export EXPECTED_IMAGE=ghcr.io/openchami/firmware-updater:latest
bash "$TEST_ROOT/tools/firmwareUpdaterInstall.sh" up > "$TEST_ROOT/output"
grep -q 'Both containers are running.' "$TEST_ROOT/output"
grep -q 'run -d --replace --pull=always --name firmware-updater' "$PODMAN_CALLS"

export FIRMWARE_IMAGE=ghcr.io/openchami/firmware-updater:v0.7.1
export EXPECTED_IMAGE="$FIRMWARE_IMAGE"
bash "$TEST_ROOT/tools/firmwareUpdaterInstall.sh" up > "$TEST_ROOT/output"
grep -q "Starting firmware-updater from $FIRMWARE_IMAGE" "$TEST_ROOT/output"

export FAIL_PULL=true
if bash "$TEST_ROOT/tools/firmwareUpdaterInstall.sh" up > "$TEST_ROOT/output" 2>&1; then
    echo "error: launcher succeeded despite an image pull failure" >&2
    exit 1
fi
grep -q 'simulated image pull failure' "$TEST_ROOT/output"
if grep -q 'Both containers are running.' "$TEST_ROOT/output"; then
    echo "error: launcher reported success after an image pull failure" >&2
    exit 1
fi

echo "Podman launcher tests passed."
