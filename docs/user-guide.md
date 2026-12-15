# Sysadmin Guide: JIT Firmware Execution Service

## Overview

The JIT Firmware Execution Service orchestrates firmware updates directly from OCI registries to hardware controllers via the Redfish standard. It operates statelessly, meaning it does not store firmware inventory locally. Instead, it dynamically pulls the required payload from the registry and proxies the byte stream directly to the target hardware controller.

> **API note:** `/firmwareupdatecampaigns` and `/firmwareupdatejobs` also have
> short-name aliases, `/campaigns` and `/jobs`. Both forms are equivalent and
> hit the same handlers; the examples below use the long-form names.

## 1. Prerequisites and ORAS Installation

To stage firmware with custom metadata, the ORAS (OCI Registry As Storage) command-line tool is required. The target environment assumes a Linux operating system and a Quay OCI registry.

Execute the following to install ORAS:

```bash
VERSION="1.1.0"
curl -LO "https://github.com/oras-project/oras/releases/download/v${VERSION}/oras_${VERSION}_linux_amd64.tar.gz"
mkdir -p oras-install
tar -zxf oras_${VERSION}_linux_amd64.tar.gz -C oras-install/
sudo mv oras-install/oras /usr/local/bin/
rm -rf oras_${VERSION}_linux_amd64.tar.gz oras-install/

```

Authenticate to your Quay registry before pushing firmware artifacts:

```bash
oras login quay.io

```

*You will be prompted for your Quay username and password/token.*

## 2. Deploying the Service

The service is distributed as a Docker container. Deploy it by pulling the latest image from the GitHub Container Registry.

```bash
docker run -d \
  -p 8090:8090 \
  --name firmware-updater \
  -e FIRMWARE_UPDATER_REGISTRY_HOST=quay.io/my-org/firmware \
  ghcr.io/openchami/firmware-updater:latest

```

### Podman launcher and release selection

From the repository root, with `certs/registry.crt`, `certs/registry.key`,
`secrets.json`, and `MASTER_KEY` configured, start the bundled registry and
updater with:

```bash
tools/firmwareUpdaterInstall.sh up
```

The launcher defaults to `ghcr.io/openchami/firmware-updater:latest` and always
pulls the updater image before starting its replacement container. If the pull
fails, startup fails rather than silently using a cached image. A GitHub release
archive and the container's `latest` tag are separate artifacts; downloading an
archive does not select the container version.

To select a specific release:

```bash
FIRMWARE_IMAGE=ghcr.io/openchami/firmware-updater:v0.7.1 tools/firmwareUpdaterInstall.sh up
```

Inspect the running container's image name and ID, and its image version label:

```bash
podman inspect --format '{{.ImageName}} {{.Image}}' firmware-updater
podman image inspect --format '{{index .Labels "org.opencontainers.image.version"}}' \
  "$(podman inspect --format '{{.Image}}' firmware-updater)"
```

Run inspection commands as the same user (and with the same `sudo` usage) as
the launcher: rootless and rootful Podman have separate container/image stores.
No volume deletion is needed to refresh the updater image; avoid `down --volumes`
unless you intend to delete the persisted updater and registry data.

**Network Routing Requirement:** The service exposes an HTTP proxy on port `8090` by default. When an update job runs, the service instructs the physical hardware controller to download the firmware directly from this proxy. Therefore, the host running this Docker container must have an IP address (referred to as the `serverProxyAddress`) that is directly routable from the hardware management VLAN. If the hardware cannot reach this IP over port 8090, the update will time out.

### Redfish Timeout Tuning

The Redfish HTTP client timeout defaults to `20s`. Configure it with an environment variable:

```bash
export FIRMWARE_UPDATER_REDFISH_HTTP_TIMEOUT=25
export FIRMWARE_UPDATER_REGISTRY_HOST=quay.io/my-org/firmware
```

Then start the server as usual:

```bash
go run ./cmd/server serve \
  --port 8090 \
  --database-url="file:hpc_test.db?cache=shared&_fk=1" \
  --secrets-file ./secrets.json
```

Use higher values (for example `20-30s`) for slower BMCs or large inventory/action operations.

## 3. Staging Firmware in the OCI Registry

The service discovers firmware from the repository configured in `FIRMWARE_UPDATER_REGISTRY_HOST`.

### Discovery Mode

In Discovery Mode, the service autonomously searches a given OCI repository and resolves the highest matching semantic version for a specified hardware model. For this to function, the firmware binary must be pushed using ORAS with specific OCI annotations and artifact types.

Required parameters when pushing for Discovery Mode:

* **Artifact Type:** `application/vnd.openchami.firmware.bundle.v1+json`
* **Payload Type:** `application/vnd.openchami.firmware.payload.v1`
* **Annotation 1:** `dev.fabrica.hardware.compatible` (The hardware model)
* **Annotation 2:** `org.opencontainers.image.version` (The semantic version)

Semantic version comparison behavior:

* OCI annotation versions remain strict semantic versions.
* Installed Redfish versions are normalized for comparison when possible.
* Two-component versions such as `1.2` are padded to `1.2.0` during comparison.

Push command example:

```bash
oras push quay.io/my-org/firmware:cray-bmc-1.10.2 \
  --artifact-type application/vnd.openchami.firmware.bundle.v1+json \
  --annotation "dev.fabrica.hardware.compatible=x9000" \
  --annotation "org.opencontainers.image.version=1.10.2" \
  NC-1.10.2-22-s.tar.gz:application/vnd.openchami.firmware.payload.v1
```

Explicit OCI references are no longer accepted by jobs or campaigns. All images must carry the firmware artifact type and discovery annotations, including images uploaded with external OCI tools.

## 4. Firmware Image Storage and Search API

The service provides a registry-backed API for managing firmware images. It does not copy image metadata into SQLite. Responses use the Fabrica resource format with `apiVersion`, `kind`, `metadata`, `spec`, and `status`; list and search endpoints return arrays of `FirmwareImage` resources. The complete endpoint reference, metadata mapping, and importer instructions are in [FirmwareImages.md](FirmwareImages.md).

### Configure the registry

Set `FIRMWARE_UPDATER_REGISTRY_HOST` to the complete repository, for example `registry:5000/firmware` or `quay.io/my-org/firmware`. All image operations and job/campaign discovery use this repository exclusively. API callers do not supply a repository or OCI reference; `repository` and `ociReference` inputs are rejected. The `--registry-host` option is no longer supported.

OCI communication uses HTTPS by default. Set `FIRMWARE_UPDATER_REPOSITORY_INSECURE_TLS=true` only when the registry uses a self-signed certificate; this accepts the certificate without changing the connection to HTTP. In Docker Compose, use `registry:5000` from the updater container. From the host, the published registry is `localhost:5000`.

### Store an image

Upload `multipart/form-data` with a JSON `metadata` part and a `file` part:

```bash
curl -sS -X POST http://127.0.0.1:8090/firmwareimages/ \
  -F 'metadata={"tag":"3.0.1","version":"3.0.1","targets":["iLO 5"],"models":["ProLiant DL325 Gen10"],"softwareIds":["ilo5"],"versionString":"3.0.1 (vendor)","manufacturer":"hpe","deviceType":"nodeBMC","tags":["production"]};type=application/json' \
  -F 'file=@./dummy-firmware.bin;type=application/octet-stream'
```

`tag`, `version`, `targets`, and the file are required. Do not include a repository. The upload creates an OCI firmware bundle manifest and stores the filename on the payload layer. The public metadata fields are `targets`, `models`, `softwareIds`, and `versionString`; the legacy OCI compatibility annotation remains internal so existing discovery continues to work.

### List and search images

```bash
curl -sS 'http://127.0.0.1:8090/firmwareimages/' | jq
curl -sS 'http://localhost:8090/firmwareimages/search?softwareId=ilo5&target=iLO%205' | jq
```

Search filters use AND semantics. Supported filters are `manufacturer`, `deviceType`, `model`, `target`, `softwareId`, `version`, `versionString`, `tag`, and `filename`. Use `latest=true` to return only the highest valid semantic `version` after applying the other filters:

```bash
curl -sS 'http://localhost:8090/firmwareimages/search?softwareId=ilo5&latest=true' | jq
```

Use `&` between query parameters, not a second `?`. For example, `?version=2.1.0-59&softwareId=sc:*:*:*` applies both filters.

### Import an image catalog

The repository includes `tools/upload_images_to_registry.py` for importing `images.json`. It maps the catalog's `target`, `models`, `softwareIds`, `firmwareVersion`, and `semanticFirmwareVersion` fields to the API. Payloads are resolved by the filename in each `s3URL`.

```bash
python tools/upload_images_to_registry.py \
  --images images.json \
  --payload-dir firmware
```

If a payload is absent, the importer creates a zero-byte placeholder with the `s3URL` filename and uploads it. Use `--dry-run` to review the catalog without creating files or calling the API. Use `--continue-on-error` to process all entries after an error.

### Delete an image

```bash
curl -i -X DELETE 'http://127.0.0.1:8090/firmwareimages/?tag=3.0.1'
```

Deletion returns `204 No Content` for a unique manifest. If multiple tags point to the same digest, it returns `409 Conflict` unless `force=true` is explicitly supplied. Registry garbage collection is not triggered by the service.

## 5. Executing Firmware Updates

Updates are triggered by submitting a JSON payload to the service API to create a `FirmwareUpdateJob` resource.

### Targeting Hardware Components

The job specification requires you to identify the hardware component receiving the update. The primary method is to use the `component` field.

When you provide a simple string in the `component` field, the service connects to the target hardware, reads its Firmware Inventory, and automatically discovers the correct Redfish routing URIs by matching your string against the hardware's internal component names or descriptions.

Common `component` values include:

* `"BMC"`
* `"BIOS"`
* `"Chassis"`

*(Advanced) Manual Target Override:* If auto-discovery fails due to non-standard hardware naming conventions, you can omit the `component` field and supply a `targets` array containing the explicit Redfish OData URIs (e.g., `["/redfish/v1/UpdateService/FirmwareInventory/CustomNodeBIOS"]`).

### Credential Resolution

`secretID` is optional on both jobs and campaign targets. When it is omitted the
service selects a stored secret by walking an ordered chain and stopping at the
first rule that produces a secret ID:

| # | Rule | `status.credentialSource` | Input |
| --- | --- | --- | --- |
| 1 | Explicit | `explicit` | `spec.secretID` / `spec.targets[].secretID` |
| 2 | Binding | `binding` | a matching entry in `spec.credentials.bindings` |
| 3 | Node name | `node-name` | a secret stored under the node's `targetAddress` |
| 4 | Spec default | `spec-default` | `spec.credentials.default` |
| 5 | Server default | `server-default` | `--default-secret-id` |

Two rules are strict by design:

* If no rule produces a secret, the job fails immediately with an error naming
  the node and the rules that were attempted.
* If a rule names a secret that is not in the store, the job fails rather than
  falling through to the next rule. A typo can never select the wrong login.

The outcome is recorded on the job as `status.resolvedSecretID` and
`status.credentialSource`. Neither field contains credential material.

The service reloads its configured secrets file when a new campaign or job
initially starts. Secrets added after server startup are therefore available to
new work, provided the file path and `MASTER_KEY` match the server's settings.

**Per-node secrets.** The simplest fleet layout stores one secret per node,
named after the node, and omits `secretID` from every payload:

```bash
go run ./cmd/secret-cli \
  --secret-id 10.10.10.50 \
  --username root \
  --password initial0 \
  --store-path ./secrets.json
```

**The optional `credentials` section.** Use it when node names and secret IDs do
not line up. Bindings are evaluated in declaration order and the first match
wins, except that an exact node-name match always beats a glob match. Matching
is case-insensitive; patterns support `*`, `?`, and `[...]`.

```json
"credentials": {
  "bindings": [
    { "nodes": ["10.10.10.50"], "secretID": "lab-bmc" },
    { "nodes": ["10.10.10.*", "10.10.11.*"], "secretID": "x9000-bmc" }
  ],
  "default": "fallback-bmc"
}
```

A campaign's `credentials` section is inherited by every child job it creates,
so child jobs resolve exactly as the campaign would.

**Fleet-wide default.** Start the server with `--default-secret-id` (or
`FIRMWARE_UPDATER_DEFAULT_SECRET_ID`) to supply a last-resort credential. If the
named secret is missing at startup the server logs a warning and continues, so
the secret can be added later.

### Example 1: Discovery Mode Update (Auto-Targeting BMC)

With `FIRMWARE_UPDATER_REGISTRY_HOST=quay.io/my-org/firmware`, this payload instructs the service to discover the highest semantic version matching the `x9000` hardware model in that repository and apply it. The service will automatically scan the hardware at `10.10.10.50` to find the URI for the "BMC" component.

```bash
curl -sS -X POST http://127.0.0.1:8090/firmwareupdatejobs/ \
  -H 'Content-Type: application/json' \
  -d '{
    "metadata": {
      "name": "update-bmc-node1"
    },
    "spec": {
      "targetAddress": "10.10.10.50",
      "secretID": "x9000-bmc",
      "serverProxyAddress": "10.254.1.20",
      "component": "BMC",
      "discovery": {
        "hardwareModel": "x9000",
        "version": "latest"
      }
    }
  }'

```

### Example 2: Discover a Specific Version (Auto-Targeting BIOS)

This payload discovers semantic version `2.1.0` in the configured repository using the firmware compatibility annotations, then automatically discovers the routing URI for the "BIOS" component.

```bash
curl -sS -X POST http://127.0.0.1:8090/firmwareupdatejobs/ \
  -H 'Content-Type: application/json' \
  -d '{
    "metadata": {
      "name": "update-bios-node1"
    },
    "spec": {
      "targetAddress": "10.10.10.50",
      "secretID": "x9000-bmc",
      "serverProxyAddress": "10.254.1.20",
      "discovery": {"hardwareModel": "x9000", "version": "2.1.0"},
      "component": "BIOS"
    }
  }'

```

## 6. Monitoring and Validation

When a job is successfully created, the POST command will return a JSON object containing a `uid` (e.g., `firmwareupdatejob-8eab5b0e`).

To check the progress, execute a GET request against that UID:

```bash
curl -sS http://127.0.0.1:8090/firmwareupdatejobs/firmwareupdatejob-8eab5b0e

```

The output will display a `status` block indicating the `jobState`. The states progress from `Pending` to `Resolving`, and then to either `InProgress`, `Completed`, or `Failed`. If a job fails, the exact network or Redfish error returned by the target hardware will be recorded in the `errorDetail` field.

Each job, including a campaign child job, operates on exactly one firmware endpoint. Supply a single entry in `spec.targets`, or use `spec.component` to discover one endpoint. Multiple explicit targets are rejected, and discovery that matches multiple endpoints fails rather than updating all of them.

Before dispatching an update, the updater reads the firmware endpoint's `Version` and saves it in `status.currentVersion` as the original version. The expected version is saved in `status.updateVersion`, using the artifact's `dev.fabrica.firmware.versionString` annotation when present, otherwise `org.opencontainers.image.version`. An artifact without an expected version, or an endpoint without a readable original version, fails before dispatch. Dry runs do not perform this verification.

A completed Redfish task alone does not complete the job. The endpoint's firmware version must change from `status.currentVersion` to the expected version string. An unchanged version remains pending; a change to any other version fails immediately, with the endpoint, original, observed, and expected versions in `status.errorDetail`. Version strings are compared exactly after trimming whitespace, including vendor prefixes and build identifiers.

Verification must finish within 30 minutes of starting dispatch by default. Set the server environment variable `FIRMWARE_UPDATER_TIMEOUT` to a positive number of seconds to override this duration; for example, `FIRMWARE_UPDATER_TIMEOUT=3600` allows one hour. Unset, empty, invalid, nonpositive, or overflowing values use the default. This setting is separate from the per-request Redfish HTTP timeout.

If the version remains unchanged, is missing, or cannot be read before that deadline, the job becomes `Failed` with a timeout in `status.errorDetail`. The original version, expected version, and expiration timestamp in `status.timeout` are persisted so retries and server restarts do not reset verification. Changing the environment variable does not change an existing saved timeout. Explicit Redfish task and inventory failures also fail the job.

## 7. Bulk Cabinet Campaigns

`FirmwareUpdateCampaign` is the bulk orchestration resource for cabinet-wide updates. It captures the shared payload settings once and fans the update out to each target listed in `spec.targets`.

Campaigns support two submission patterns:

1. Component discovery mode: `spec.discovery` (hardware model and version) plus `spec.component`.
2. Universal cabinet discovery mode (default): omit `spec.discovery` and `spec.component`. An explicit `spec.discovery: {}` also works.

Both use only the repository in `FIRMWARE_UPDATER_REGISTRY_HOST`. Explicit OCI input and per-request repository selection are no longer supported.

### Example Campaign Submission

This payload creates a campaign that will spawn one child job for each listed BMC. Each child job receives the same shared payload settings, its own `targetAddress`, and the campaign's `credentials` section. `secretID` is shown here for clarity but may be omitted when the credential resolves by node name, by a `credentials` binding, or from a default.

```bash
curl -sS -X POST http://127.0.0.1:8090/firmwareupdatecampaigns/ \
  -H 'Content-Type: application/json' \
  -d '{
    "metadata": {
      "name": "x9000-cabinet-01"
    },
    "spec": {
      "serverProxyAddress": "10.254.1.20",
      "component": "BMC",
      "discovery": {"hardwareModel": "x9000", "version": "1.10.2"},
      "targets": [
        {
          "targetAddress": "10.10.10.50",
          "secretID": "x9000-bmc"
        },
        {
          "targetAddress": "10.10.10.51",
          "secretID": "x9000-bmc"
        }
      ]
    }
  }'
```

The server returns the campaign resource immediately. Reconciliation then creates individual `FirmwareUpdateJob` children and updates the parent campaign status with aggregate counts and a per-target job list.

### Universal Cabinet Discovery Example

Use this when a cabinet may contain different firmware-bearing components and you want the service to decide which ones actually need an update:

```bash
curl -sS -X POST http://127.0.0.1:8090/firmwareupdatecampaigns/ \
  -H 'Content-Type: application/json' \
  -d '{
    "metadata": {
      "name": "x9000-universal-campaign"
    },
    "spec": {
      "serverProxyAddress": "10.254.1.20",
      "discovery": {},
      "targets": [
        {
          "targetAddress": "10.10.10.50",
          "secretID": "x9000-bmc"
        }
      ]
    }
  }'
```

In this mode the campaign reads Redfish firmware inventory and matches each component against manifests in the one configured repository. It does not derive component subrepository paths. Images are selected using target/model/software-ID annotations; components already at the requested vendor version are recorded as completed without dispatch.

### Example Campaign Status Check

```bash
curl -sS http://127.0.0.1:8090/firmwareupdatecampaigns/campaign-1a2b3c4d
```

The `status.summary` object contains the total number of child jobs and how many are `completed`, `failed`, or still `pending`. In universal mode this can be larger than the number of input targets because one BMC can expand into multiple component-specific jobs. The `status.childJobs` array shows the linked job UID, target address, and current state for each child job.

The campaign-wide `status.errors` field is an array of error strings, omitted when empty. Each exact error message is recorded only once and retained across reconciliations. Credential and other target discovery errors do not stop the campaign: the affected target is recorded as a failed child job, while the remaining targets continue. A target that fails discovery is not retried within that campaign. Child job failures also contribute to `status.errors`. Failed targets count toward `status.summary.failed`, so a campaign with successful and failed jobs finishes as `CompletedWithErrors` (or `Failed` if every job fails).

Missing credentials or a missing device profile fail only the affected node. During Redfish discovery, a `404` for a profile probe or inventory member allows discovery to continue looking for a match. A timeout or other communication failure is instead reported as an issue communicating with the node; it is not treated as a missing profile, component, or firmware image. The unserviceable node is skipped and other nodes continue.

Campaign state transitions are:

* `Pending` when no child jobs exist yet.
* `InProgress` while any child job is still pending or active.
* `Completed` when every child job succeeds.
* `Failed` when every child job fails.
* `CompletedWithErrors` when the batch finishes with a mix of successful and failed child jobs.