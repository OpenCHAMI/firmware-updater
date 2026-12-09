# Firmware Updater

> **API note:** `/firmwareupdatecampaigns` and `/firmwareupdatejobs` also have
> short-name aliases, `/campaigns` and `/jobs`. Both forms are equivalent and
> hit the same handlers; the examples below use the long-form names.

> **Firmware image API:** The service can upload, list, search, inspect, and
> delete firmware images stored in an OCI registry. See the [Firmware Images
> guide](docs/FirmwareImages.md) for the complete API and importer workflow.

## TL;DR: Copy/Paste Runbook

Use this if you just want the shortest path to run a full-cabinet universal campaign and to see the user workflow.

### 1) Set key and write BMC credentials

```bash
export MASTER_KEY="$(openssl rand -hex 32)"

go run ./cmd/secret-cli \
  --secret-id x9000-bmc \
  --username root \
  --password initial0 \
  --store-path ./secrets.json
```

### 2) Start server

```bash
export FIRMWARE_UPDATER_REDFISH_HTTP_TIMEOUT=20
export FIRMWARE_UPDATER_REGISTRY_HOST=127.0.0.1:5000/firmware

go run ./cmd/server serve \
  --port 8090 \
  --database-url="file:hpc_test.db?cache=shared&_fk=1" \
  --secrets-file ./secrets.json
```

Alternative (published container image with Podman):

```bash
podman run --replace \
  --network host \
  --name firmware-updater \
  -v "$(pwd)/secrets.json:/secrets.json:rw" \
  -e MASTER_KEY="${MASTER_KEY}" \
  -e FIRMWARE_UPDATER_REDFISH_HTTP_TIMEOUT=20 \
  -e FIRMWARE_UPDATER_REGISTRY_HOST=127.0.0.1:5000/firmware \
  ghcr.io/openchami/firmware-updater:v0.6.2 \
  serve --port 8090 --secrets-file /secrets.json --database-url="file:hpc.db?cache=shared&_fk=1"
```

Note: if you want SQLite data to persist across container replacement, use a host bind mount and point `--database-url` to that mounted path.

### 3) Device Profiles

The server loads profile YAML files from `./device-profiles` at startup by default.

Verify loaded profiles:

```bash
curl -sS http://127.0.0.1:8090/deviceprofiles/ | jq
```

Reload profiles after editing files in `device-profiles/`:

```bash
curl -sS -X POST http://127.0.0.1:8090/deviceprofiles/reload | jq
```

### 4) Push firmware artifacts with required ORAS metadata

```bash
oras push 127.0.0.1:5000/firmware:bmc-99.99.99 \
  --plain-http \
  --artifact-type application/vnd.openchami.firmware.bundle.v1+json \
  --annotation "dev.fabrica.hardware.compatible=x9000" \
  --annotation "org.opencontainers.image.version=99.99.99" \
  dummy_firmware:application/vnd.openchami.firmware.payload.v1

oras push 127.0.0.1:5000/firmware:fpga0-99.99.99 \
  --plain-http \
  --artifact-type application/vnd.openchami.firmware.bundle.v1+json \
  --annotation "dev.fabrica.hardware.compatible=FPGA0" \
  --annotation "org.opencontainers.image.version=99.99.99" \
  dummy_firmware:application/vnd.openchami.firmware.payload.v1

oras push 127.0.0.1:5000/firmware:video-3.0.0 \
  --plain-http \
  --artifact-type application/vnd.openchami.firmware.bundle.v1+json \
  --annotation "org.opencontainers.image.version=3.0.0" \
  --annotation "dev.fabrica.hardware.compatible=Embedded Video Controller,102b0538159000e4" \
  ./dummy-video.bin:application/octet-stream
```

### 5) Submit universal campaign

```bash
curl -sS -X POST http://127.0.0.1:8090/firmwareupdatecampaigns \
  -H 'Content-Type: application/json' \
  -d '{
    "metadata": {
      "name": "live-cray-auto-cabinet"
    },
    "spec": {
      "serverProxyAddress": "10.254.1.20",
      "dryrun": false,
      "targets": [
        {
          "targetAddress": "x9000c3s7b1",
          "secretID": "x9000-bmc"
        },
        {
          "targetAddress": "x3000c0s21b0",
          "secretID": "x9000-bmc"
        }
      ],
      "discovery": {}
    }
  }'
```

### 6) Watch campaign and jobs

```bash
curl -sS http://127.0.0.1:8090/firmwareupdatecampaigns/ | jq
curl -sS http://127.0.0.1:8090/firmwareupdatejobs/ | jq
```

If you need details, jump to:
- [Design profiles](#3-device-profiles)
- [ORAS rules](#1-how-to-push-images-correctly-with-oras)
- [How OCI paths are derived](#2-how-to-identify-required-oci-paths)
- [How target Redfish paths are derived](#3-how-to-identify-required-redfish-target-paths)
- [Credentials model](#4-how-credentials-work)
- [Registry authentication](#5-how-to-configure-registry-authentication)
- [Troubleshooting](#9-troubleshooting-quick-reference)

## Current Validated State (2026-07-09)

Validated scenarios:
- Single BMC updating multiple device targets.
- Multi-target campaign with mixed hardware, where one BMC had multiple firmware components and those component jobs executed sequentially.

What was validated:
- Campaign creation and child job fan-out.
- Universal discovery creating multiple jobs from Redfish inventory.
- ORAS annotations being used to discover compatible artifacts.
- Sequential execution per target address (no concurrent active child jobs for the same target in one campaign).
- Failure handling and error propagation into `status.errorDetail`.

Observed result from latest run:
- Campaign produced 3 child jobs total.
- All 3 failed intentionally due to dummy payloads or Redfish rejection.
- This behavior was expected for this test.

## Device Profiles

The firmware updater now supports device profiles that define hardware characteristics and compatibility rules for firmware updates. Device profiles are YAML-based configuration files that allow you to specify how different hardware models should be identified and matched during the firmware discovery and update process. Profiles can be loaded from the `device-profiles/` directory and enable more flexible hardware matching across diverse infrastructure environments. For detailed information about device profile structure, configuration options, and best practices, see [DeviceProfile.md](docs/DeviceProfile.md).

## Firmware Image Storage and Search

The firmware image API manages firmware bundles in an OCI registry. It supports upload, listing, metadata lookup, search, and deletion. See the [comprehensive Firmware Images guide](docs/FirmwareImages.md) for request formats and examples.

The API is available under `/firmwareimages`. Responses use the Fabrica resource format (`apiVersion`, `kind`, `metadata`, `spec`, and `status`); list and search endpoints return arrays of `FirmwareImage` resources:

```text
POST   /firmwareimages/                                      Upload a multipart firmware image
GET    /firmwareimages/                                      List images
GET    /firmwareimages/search?softwareId=...&latest=true      Search and select the newest match
GET    /firmwareimages/image?tag=...                          Read one image
DELETE /firmwareimages/?tag=...                              Delete an image
```

Set `FIRMWARE_UPDATER_REGISTRY_HOST` to the complete repository (`registry:5000/firmware` in Docker Compose, or `localhost:5000/firmware` when the updater runs on the host). All image operations and job/campaign discovery use exactly that repository. Do not supply `repository` or `ociReference` in API inputs; these fields are rejected. OCI connections use HTTPS; set `FIRMWARE_UPDATER_REPOSITORY_INSECURE_TLS=true` only for a self-signed certificate.

## What `FirmwareUpdateCampaign` Supports

`FirmwareUpdateCampaign` supports two discovery modes:

1. Component discovery mode:
- Set `spec.discovery.hardwareModel`, `spec.discovery.version`, and `spec.component`.

2. Universal cabinet discovery mode:
- Omit `spec.discovery` and `spec.component` (or supply `"discovery": {}`).
- Controller discovers firmware inventory members for each target and evaluates each component independently.

Validation rules enforced by API type validation:
- `spec.serverProxyAddress` is required.
- `spec.targets[]` is required; each entry must include `targetAddress`. `secretID` is optional (see [How Credentials Work](#4-how-credentials-work)).
- `spec.credentials` is optional; each binding must have a non-empty `secretID` and at least one valid node pattern.
- `spec.discovery` is optional and defaults to automatic inventory discovery when `spec.component` is omitted. `spec.ociReference` and `spec.discovery.repository` are no longer accepted.
- If campaign uses `spec.discovery` with `spec.component`, then `spec.discovery.hardwareModel` and `spec.discovery.version` are required.
- `spec.dryrun` is optional and defaults to `false` when omitted.

## 1. How To Push Images Correctly With ORAS

The resolver only considers manifests that satisfy all of these:
- `artifactType` is exactly `application/vnd.openchami.firmware.bundle.v1+json`.
- The manifest has at least one layer.
- `org.opencontainers.image.version` is present and parseable as semver (supports optional leading `v`).
- Compatibility annotation matches (rules below).

Compatibility annotation key:
- `dev.fabrica.hardware.compatible`

Version annotation key:
- `org.opencontainers.image.version`

Recommended payload layer media type used in examples:
- `application/vnd.openchami.firmware.payload.v1`

### Validated ORAS pushes from latest run

```bash
oras push 127.0.0.1:5000/firmware:bmc-99.99.99 \
  --plain-http \
  --artifact-type application/vnd.openchami.firmware.bundle.v1+json \
  --annotation "dev.fabrica.hardware.compatible=x9000" \
  --annotation "org.opencontainers.image.version=99.99.99" \
  dummy_firmware:application/vnd.openchami.firmware.payload.v1

oras push 127.0.0.1:5000/firmware:fpga0-99.99.99 \
  --plain-http \
  --artifact-type application/vnd.openchami.firmware.bundle.v1+json \
  --annotation "dev.fabrica.hardware.compatible=FPGA0" \
  --annotation "org.opencontainers.image.version=99.99.99" \
  dummy_firmware:application/vnd.openchami.firmware.payload.v1

oras push 127.0.0.1:5000/firmware:video-3.0.0 \
  --plain-http \
  --artifact-type application/vnd.openchami.firmware.bundle.v1+json \
  --annotation "org.opencontainers.image.version=3.0.0" \
  --annotation "dev.fabrica.hardware.compatible=Embedded Video Controller,102b0538159000e4" \
  ./dummy-video.bin:application/octet-stream
```

### Compatibility matching behavior

- Matching is token-based and case-insensitive.
- The compatibility annotation can be comma/semicolon/newline separated.
- Universal discovery compares annotation tokens against many hardware hints extracted from Redfish member details (`Id`, `Name`, `Description`, `Model`, `SKU`, `PartNumber`, `SoftwareId`, `@odata.id`, related items, and target address).

## 2. Configuring the OCI Repository

Set `FIRMWARE_UPDATER_REGISTRY_HOST=registry:5000/firmware` on the server.
Both discovery modes inspect manifests only in that repository; the controller
does not search component subrepositories or enumerate the registry catalog.
Store all component images there under distinct tags and use their compatibility,
model, and software-ID annotations for selection. A missing compatible image is
reported as a component failure.

## 3. How To Identify Required Redfish Target Paths

A firmware update eventually needs `spec.targets` in each child `FirmwareUpdateJob` (Redfish inventory member URIs).

How these are set:

1. Component mode (job or non-universal campaign child):
- If `spec.component` is set and `spec.targets` is empty, controller queries:
  - `GET https://<target>/redfish/v1/UpdateService/FirmwareInventory`
- For each member, it fetches member detail and matches component string (case-insensitive substring) against `Id`, `Name`, or `Description`.
- Matching `@odata.id` values become `spec.targets`.

2. Universal campaign mode:
- Controller discovers inventory members directly and creates child jobs with exactly one target URI per discovered component (`spec.targets = [componentURI]`).

3. Manual override:
- You may set `spec.targets` directly in a `FirmwareUpdateJob` if auto-discovery is not suitable.

### Practical way to discover paths yourself

```bash
curl -sk -u <user>:<pass> https://<bmc>/redfish/v1/UpdateService/FirmwareInventory | jq
```

Then inspect each member URI and details:

```bash
curl -sk -u <user>:<pass> https://<bmc>/redfish/v1/UpdateService/FirmwareInventory/<member> | jq
```

## 4. How Credentials Work

Credentials are stored in the encrypted secret store and selected per node by an
ordered resolution chain. The first rule that produces a secret ID wins:

| # | Rule | Source value in `status.credentialSource` | Input |
| --- | --- | --- | --- |
| 1 | Explicit | `explicit` | `spec.secretID` (job) or `spec.targets[].secretID` (campaign) |
| 2 | Binding | `binding` | a matching entry in `spec.credentials.bindings` |
| 3 | Node name | `node-name` | a secret stored under the node's `targetAddress` |
| 4 | Spec default | `spec-default` | `spec.credentials.default` |
| 5 | Server default | `server-default` | `--default-secret-id` / `FIRMWARE_UPDATER_DEFAULT_SECRET_ID` |

If no rule produces a secret the job fails immediately with an error naming the
node and the rules that were attempted. A secret ID that *is* named but is not
present in the store is also a hard failure — resolution never silently falls
through to a different credential, so a typo can never pick the wrong BMC login.

The server reloads the configured secrets file when a new campaign or job
initially starts, so credentials added after server startup are available to
new work without restarting the server. Keep the file path and `MASTER_KEY`
consistent with the server configuration.

The selected secret ID and the rule that selected it are recorded on the job in
`status.resolvedSecretID` and `status.credentialSource`. Neither field contains
credential material.

### Node-name convention

The simplest fleet setup is to store one secret per node, named after the node:

```bash
go run ./cmd/secret-cli \
  --secret-id x9000c3s7b1 \
  --username root \
  --password initial0 \
  --store-path ./secrets.json
```

Jobs and campaigns can then omit `secretID` entirely.

### Optional `credentials` section

Use `spec.credentials` when node names and secret IDs do not line up. Bindings
are evaluated in declaration order and the first match wins, except that an
exact node-name match always beats a glob match. Node matching is
case-insensitive and glob patterns use `*`, `?`, and `[...]`.

```json
{
  "spec": {
    "serverProxyAddress": "10.254.1.20",
    "credentials": {
      "bindings": [
        { "nodes": ["x9000c3s7b1"], "secretID": "lab-bmc" },
        { "nodes": ["x9000*", "x3000*"], "secretID": "x9000-bmc" }
      ],
      "default": "fallback-bmc"
    },
    "targets": [
      { "targetAddress": "x9000c3s7b1" },
      { "targetAddress": "x9000c3s7b2" },
      { "targetAddress": "one-off-node", "secretID": "special-bmc" }
    ],
    "discovery": {}
  }
}
```

A campaign's `credentials` section is inherited by every child job it creates.

### Fleet-wide default

Start the server with a fallback secret used when nothing else resolves:

```bash
go run ./cmd/server serve \
  --secrets-file ./secrets.json \
  --default-secret-id fleet-bmc
```

A default that is missing from the store logs a warning at startup rather than
failing the server, so the secret can be added later.

Requirements:
- `MASTER_KEY` must be set and must be a 64-char hex string (32 bytes decoded; AES-256).
- Server must be started with a secrets file path that exists.
- The same `MASTER_KEY` must be used to write and read secrets.

Write credentials:

```bash
export MASTER_KEY="$(openssl rand -hex 32)"
go run ./cmd/secret-cli \
  --secret-id x9000-bmc \
  --username root \
  --password initial0 \
  --store-path ./secrets.json
```

Start server:

```bash
export FIRMWARE_UPDATER_REGISTRY_HOST=127.0.0.1:5000/firmware
go run ./cmd/server serve \
  --port 8090 \
  --database-url="file:hpc_test.db?cache=shared&_fk=1" \
  --secrets-file ./secrets.json
```

Alternative (published container image with Podman):

```bash
podman run --replace \
  --network host \
  --name firmware-updater \
  -v "$(pwd)/secrets.json:/secrets.json:rw" \
  -e MASTER_KEY="${MASTER_KEY}" \
  -e FIRMWARE_UPDATER_REGISTRY_HOST=127.0.0.1:5000/firmware \
  ghcr.io/openchami/firmware-updater:v0.6.2 \
  serve --port 8090 --secrets-file /secrets.json --database-url="file:hpc.db?cache=shared&_fk=1"
```

Note: if you want SQLite data to persist across container replacement, use a host bind mount and point `--database-url` to that mounted path.

### 4.1 Migrating from Ansible Vault

If you currently manage BMC credentials using Ansible Vault, you can automate the migration of those credentials into the `secrets.json` format required by the firmware updater. 

This process requires an Ansible Vault YAML file containing a list of credentials. Save this file as `vaulted_secrets.yml` in the `tools/` directory, formatted as follows:
```yaml
bmc_credentials:
  - id: "x9000-bmc"
    username: "root"
    password: "initial0"

```

You can extract these secrets using either an Ansible Playbook or a bash script.

#### Option A: Ansible Playbook

Run an Ansible Playbook that iterates through the vaulted list and executes `secret-cli` locally.

1. Save the following playbook as `migrate_secrets.yml` (or locate it in the `scripts/`):

```yaml
- name: Migrate Ansible Vault secrets to Magellan secrets.json
  hosts: localhost
  connection: local
  gather_facts: false
  vars_files:
    - vaulted_secrets.yml

  tasks:
    - name: Ensure MASTER_KEY is set in the environment
      ansible.builtin.fail:
        msg: "MASTER_KEY environment variable is missing or invalid length. Must be 64 characters."
      when: lookup('env', 'MASTER_KEY') | length != 64

    - name: Run secret-cli for each credential
      ansible.builtin.command:
        argv:
          - go
          - run
          - ./cmd/secret-cli
          - --secret-id
          - "{{ item.id }}"
          - --username
          - "{{ item.username }}"
          - --password
          - "{{ item.password }}"
          - --store-path
          - ./secrets.json
        chdir: "{{ playbook_dir }}/.."
      environment:
        MASTER_KEY: "{{ lookup('env', 'MASTER_KEY') }}"
      loop: "{{ bmc_credentials }}"
```

2. Execute the playbook, providing your vault password when prompted:

```bash
export MASTER_KEY="$(openssl rand -hex 32)"
ansible-playbook --ask-vault-pass migrate_secrets.yml

```

#### Option B: Bash Script (using yq)

Alternatively, use `ansible-vault view` to stream the decrypted YAML to standard output and parse it with `yq`:

```bash
#!/bin/bash
set -euo pipefail

if [[ ${#MASTER_KEY} -ne 64 ]]; then
    echo "Error: MASTER_KEY environment variable must be a 64-character hex string."
    exit 1
fi

ansible-vault view vaulted_secrets.yml | yq e '.bmc_credentials[] | .id + " " + .username + " " + .password' - | \
while read -r id username password; do
    go run ./cmd/secret-cli \
        --secret-id "$id" \
        --username "$username" \
        --password "$password" \
        --store-path "./secrets.json"
done
```

Notes:
- Registry auth is optional; see [section 5](#5-how-to-configure-registry-authentication) for details.
- Secret value content is JSON containing non-empty `username` and `password`.

## 5. How To Configure Registry Authentication

If your OCI registry requires authentication (e.g. Quay.io or a private registry with basic auth), set the following environment variables before starting the server:

```bash
export FIRMWARE_UPDATER_QUAY_USERNAME=<your-username>
export FIRMWARE_UPDATER_QUAY_PASSWORD=<your-password>
```

Then start the server as normal:

```bash
go run ./cmd/server serve \
  --port 8090 \
  --database-url="file:hpc_test.db?cache=shared&_fk=1" \
  --secrets-file ./secrets.json
```

Notes:
- If either variable is empty or unset, all registry access falls back to anonymous (unauthenticated).
- These credentials are global for all outbound OCI registry requests made by this service instance (tag discovery, manifest fetches, blob streaming).
- Credentials are runtime in-memory configuration only and are never persisted to API resources or the secrets file.
- Avoid embedding credentials in shell history in production; prefer exporting from a secrets manager or sourcing from a file.

Redfish HTTP timeout configuration:
- Default Redfish client timeout is 20 seconds.
- Override via env: `FIRMWARE_UPDATER_REDFISH_HTTP_TIMEOUT=<seconds>`.
- Use a higher value (for example 20-30 seconds) for slower BMCs or larger inventory/action operations.

## 6. How To Update A Full Cabinet (Universal Campaign)

Use a single campaign with:
- Omit `spec.discovery` (or set it to `{}`); the repository comes from `FIRMWARE_UPDATER_REGISTRY_HOST`.
- Multiple entries in `spec.targets`.
- No `spec.component` and no `spec.ociReference`.

### Validated campaign submission from latest run

```bash
curl -sS -X POST http://127.0.0.1:8090/firmwareupdatecampaigns \
   -H 'Content-Type: application/json' \
   -d '{
     "metadata": {
       "name": "live-cray-auto-cabinet"
     },
     "spec": {
       "serverProxyAddress": "10.254.1.20",
       "dryrun": false,
       "targets": [
         {
           "targetAddress": "x9000c3s7b1",
           "secretID": "x9000-bmc"
         },
         {
           "targetAddress": "x3000c0s21b0",
           "secretID": "x9000-bmc"
         }
       ],
       "discovery": {}
     }
   }'
```

### Verify campaign and child jobs

```bash
curl -sS http://127.0.0.1:8090/firmwareupdatecampaigns/ | jq
curl -sS http://127.0.0.1:8090/firmwareupdatejobs/ | jq
```

Expected behavior from validated run:
- One campaign expanded into three child jobs.
- Two jobs were for the same target (`x9000c3s7b1`) and ran sequentially because campaign reconciliation allows only one active child per target at a time.

## Dry Run Mode

Use dry run to execute normal reconcile preparation without sending the Redfish update command to the device.

Behavior:
- `dryrun` is supported on both `FirmwareUpdateCampaign.spec` and `FirmwareUpdateJob.spec`.
- If omitted, `dryrun` defaults to `false`.
- For campaigns, `spec.dryrun` is propagated to all child `FirmwareUpdateJob` resources.
- With `dryrun=true`, job reconciliation still resolves OCI payloads, loads secrets, matches device profiles, discovers targets, and builds the exact Redfish payload.
- The outbound Redfish POST is skipped.
- The job is marked `Completed` when pre-dispatch steps succeed.
- `status.message` is populated with the device URI and the payload that would have been sent.

Example dry-run campaign:

```bash
curl -sS -X POST http://127.0.0.1:8090/firmwareupdatecampaigns \
  -H 'Content-Type: application/json' \
  -d '{
    "metadata": {
      "name": "dryrun-campaign"
    },
    "spec": {
      "serverProxyAddress": "10.254.1.20",
      "dryrun": true,
      "targets": [
        {
          "targetAddress": "x9000c3s7b1",
          "secretID": "x9000-bmc"
        }
      ],
      "discovery": {}
    }
  }'
```

Example dry-run job:

```bash
curl -sS -X POST http://127.0.0.1:8090/firmwareupdatejobs \
  -H 'Content-Type: application/json' \
  -d '{
    "metadata": {
      "name": "dryrun-job"
    },
    "spec": {
      "targetAddress": "x9000c3s7b1",
      "secretID": "x9000-bmc",
      "serverProxyAddress": "10.254.1.20",
      "discovery": {"hardwareModel": "x9000", "version": "99.99.99"},
      "component": "BMC",
      "dryrun": true
    }
  }'
```

To inspect dry-run output details:

```bash
curl -sS http://127.0.0.1:8090/firmwareupdatejobs/ | jq
```

Look for:
- `status.jobState = "Completed"`
- `status.message` containing:
  - the Redfish update URI
  - the JSON payload that would have been posted

## 7. State Model And What To Watch

Campaign states:
- `Pending`
- `InProgress`
- `Completed`
- `Failed`
- `CompletedWithErrors`

Campaign summary:
- `status.summary.total`
- `status.summary.completed`
- `status.summary.failed`
- `status.summary.pending`

Child visibility:
- `status.childJobs[]` includes `targetAddress`, `jobUID`, `jobState`, and `errorDetail`.

Job states:
- `Pending` -> `Resolving` -> `InProgress` -> terminal (`Completed` or `Failed`)

## 8. Essential Operational Notes

1. Proxy address/port behavior
- The update payload URI sent to Redfish is built as `http://<serverProxyAddress>:8090/firmware-proxy/layer/<digest>`.
- This currently uses port `8090` in reconciler logic.
- Ensure BMCs can route to that IP:port.

2. TLS behavior
- Redfish calls use HTTPS with TLS verification disabled (`InsecureSkipVerify`).

3. Retry behavior
- Key network/discovery operations use exponential backoff retries (up to 4 attempts).

4. Version comparison
- OCI annotation versions are strict semver.
- Installed Redfish version may include extended text; reconciler extracts semver substring when possible.
- Two-component versions like `1.2` are normalized to `1.2.0` for comparison.
- If installed version cannot be normalized, resolver treats newest compatible candidate as update-available.

5. Repository structure strategy
- In universal mode, create component-specific repos under a base path to control update eligibility by component.
- Missing repos (404) are effectively treated as “no update candidate here”.

## 9. Troubleshooting Quick Reference

- Error: entrypoint cannot execute `bash` / `No such file or directory`
  - Cause: `docker-entrypoint.sh` has Windows CRLF line endings, so Linux interprets the shebang's command as `bash\r`.
  - Fix: save `docker-entrypoint.sh` with LF line endings, rebuild the container image, and redeploy using the rebuilt image. Restarting the old image alone will not fix it. The repository's `.gitattributes` enforces LF for shell scripts on checkout.

- Error: `spec.discovery.hardwareModel must be provided when spec.component is set`
  - Cause: campaign used component discovery mode without full discovery fields.
  - Fix: include `hardwareModel` and `version`, or switch to universal mode.

- Error: `spec.secretID is required` or secret decode/load failures
  - Cause: missing/invalid secret mapping or invalid secret JSON payload.
  - Fix: rewrite secret with `secret-cli` and ensure same `MASTER_KEY`.

- Error: `http status 400: Redfish returned 400 Bad Request`
  - Cause: target rejected request/payload.
  - Fix: validate payload format expected by that component and Redfish endpoint behavior.

- Error: `Required 'version' file was missing from firmware archive.`
  - Cause: payload accepted far enough for inventory/task response to report archive-content issue.
  - Fix: package firmware payload with required internal files for that target.

- No child jobs for a component in universal mode
  - Cause: no compatible manifest, no semver-valid version annotation, or repository path mismatch.
  - Fix: verify `FIRMWARE_UPDATER_REGISTRY_HOST` contains the complete repository and check image annotations.

## 10. Minimal End-To-End Checklist

1. Export valid `MASTER_KEY`.
2. Write target credentials via `secret-cli`.
3. Start server with `--secrets-file` and reachable `--port`.
4. Push firmware bundles with required ORAS artifact type and annotations.
5. Submit campaign (component or universal mode).
6. Watch campaign and job status endpoints until terminal states.
7. Inspect `errorDetail` fields for actionable failures.
