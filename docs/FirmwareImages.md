# Firmware Images

This guide describes how to store, inspect, search, import, and delete firmware images through the firmware-updater API.

## Overview

Firmware images are stored in an OCI registry. The firmware-updater does not maintain a second firmware-image database in SQLite. Each uploaded image is an OCI image manifest with artifact type:

```text
application/vnd.openchami.firmware.bundle.v1+json
```

The API is available under `/firmwareimages`.

| Method | Endpoint | Description |
|---|---|---|
| `POST` | `/firmwareimages/` | Upload a firmware payload and metadata. |
| `GET` | `/firmwareimages/` | List images in the configured repository. |
| `GET` | `/firmwareimages/search?...` | Search image metadata. |
| `GET` | `/firmwareimages/image?tag=...` | Get one image's metadata. |
| `DELETE` | `/firmwareimages/?tag=...&force=false` | Delete an image manifest. |

Individual image responses use the standard Fabrica resource shape, and list/search responses return an array of these resources:

```json
{
  "apiVersion": "hardware.fabrica.dev/v1",
  "kind": "FirmwareImage",
  "metadata": {
    "name": "registry:5000/firmware:3.0.1",
    "uid": "sha256:...",
    "createdAt": "2026-08-26T12:00:00Z",
    "updatedAt": "2026-08-26T12:00:00Z"
  },
  "spec": {
    "repository": "registry:5000/firmware",
    "tag": "3.0.1",
    "version": "3.0.1",
    "filename": "dummy-firmware.bin",
    "targets": ["iLO 5"],
    "models": ["ProLiant DL325 Gen10"],
    "softwareIds": ["ilo5"],
    "versionString": "3.0.1 (vendor)",
    "manufacturer": "hpe",
    "deviceType": "nodeBMC",
    "tags": ["production"]
  },
  "status": {
    "digest": "sha256:...",
    "sizeBytes": 0
  }
}
```

## Registry Configuration

Configure the complete OCI repository for all operations before starting the service:

```bash
export FIRMWARE_UPDATER_REGISTRY_HOST=registry.example.com/firmware
go run ./cmd/server serve \
  --port 8090 \
  --database-url="file:hpc.db?cache=shared&_fk=1" \
  --secrets-file ./secrets.json
```

For a registry with a non-default port:

```bash
export FIRMWARE_UPDATER_REGISTRY_HOST=registry.example.com:5000/firmware
```

`FIRMWARE_UPDATER_REGISTRY_HOST` must include the host, optional port, and complete repository path, without a scheme, tag, or digest. API callers do not supply a repository: uploads, list, search, get, delete, and job/campaign discovery all use exactly this repository. The registry catalog and component subrepositories are not searched. Responses include the configured repository as informational metadata.

The `repository` query parameter and upload metadata field, `spec.discovery.repository`, and `spec.ociReference` are no longer accepted. Jobs and campaigns always discover images using annotations. Migrate existing requests and stored jobs/campaigns before retrying them. The former `--registry-host` option is no longer supported.

Campaigns default to automatic inventory discovery when `spec.discovery` and `spec.component` are omitted. An explicit `"discovery": {}` is equivalent. Component-specific campaigns still require discovery hardware model and version.

### Docker Compose

Inside the Docker Compose network, configure the updater to contact the registry service:

```text
FIRMWARE_UPDATER_REGISTRY_HOST=registry:5000/firmware
```

If running the updater directly on the host machine, use the published port:

```text
FIRMWARE_UPDATER_REGISTRY_HOST=localhost:5000/firmware
```

`localhost` inside the firmware-updater container refers to that container itself, not the registry container.

OCI connections use HTTPS by default. Set the following only when the registry uses a self-signed certificate:

```bash
export FIRMWARE_UPDATER_REPOSITORY_INSECURE_TLS=true
```

This setting keeps HTTPS but disables certificate verification. It does not switch OCI communication to HTTP. The Compose test registry already uses TLS and sets this option for the updater service.

Registry credentials are supplied with:

```bash
export FIRMWARE_UPDATER_QUAY_USERNAME="username"
export FIRMWARE_UPDATER_QUAY_PASSWORD="password-or-token"
```

Credentials are used for outbound OCI requests and are not stored in firmware image metadata.

## Create an Image

### Request format

`POST /firmwareimages/` requires `multipart/form-data` with two parts:

- `metadata`: JSON object containing the image metadata.
- `file`: the firmware binary.

Required metadata fields:

- `tag`: OCI tag to assign to the manifest.
- `version`: semantic version used by resolver discovery and latest-version search.
- `targets`: one or more target component names. This is the public replacement for `compatibleHardware`.
- `file`: non-empty filename supplied by the multipart file part.

Optional metadata fields:

- `models`: hardware platform model names.
- `softwareIds`: firmware software identifiers or patterns.
- `versionString`: vendor-provided human-readable version string.
- `manufacturer`: hardware manufacturer.
- `deviceType`: device category.
- `tags`: free-form image tags.

### Example upload

```bash
curl -sS -X POST http://localhost:8080/firmwareimages/ \
  -F 'metadata={"tag":"3.0.1","version":"3.0.1","targets":["iLO 5"],"models":["ProLiant DL325 Gen10"],"softwareIds":["ilo5"],"versionString":"3.0.1 (vendor)","manufacturer":"hpe","deviceType":"nodeBMC","tags":["production"]};type=application/json' \
  -F 'file=@./dummy-firmware.bin;type=application/octet-stream'
```

A successful upload returns `201 Created` with a Fabrica `FirmwareImage` resource:

```json
{
  "apiVersion": "hardware.fabrica.dev/v1",
  "kind": "FirmwareImage",
  "metadata": {"name": "registry:5000/firmware:3.0.1", "uid": "sha256:..."},
  "spec": {"repository": "registry:5000/firmware", "tag": "3.0.1", "version": "3.0.1", "targets": ["iLO 5"]},
  "status": {"digest": "sha256:...", "sizeBytes": 0}
}
```

The filename is stored on the first OCI payload layer as `org.opencontainers.image.title`. The API reads the payload into memory before pushing it; the HTTP handler limits uploads to 2 GiB.

## OCI Metadata

The API maps public metadata to OCI annotations as follows:

| Public field | OCI annotation | Notes |
|---|---|---|
| `version` | `org.opencontainers.image.version` | Must be a valid semantic version for discovery. |
| `targets` | `dev.fabrica.hardware.compatible` | Comma-separated for compatibility with the existing resolver. |
| `models` | `dev.fabrica.firmware.models` | Comma-separated. |
| `softwareIds` | `dev.fabrica.firmware.softwareIds` | Comma-separated. |
| `versionString` | `dev.fabrica.firmware.versionString` | Preserves the vendor string. |
| `manufacturer` | `dev.fabrica.hardware.manufacturer` | Exact-match search field. |
| `deviceType` | `dev.fabrica.hardware.deviceType` | Exact-match search field. |
| `tags` | `dev.fabrica.firmware.tags` | Comma-separated free-form values. |
| file filename | `org.opencontainers.image.title` on the layer | Identifies the payload file. |

The first layer must contain the firmware payload. Existing discovery requires the expected artifact type, at least one layer, a valid semantic version annotation, and a compatible target annotation.

## List Images

List every firmware image in the configured repository:

```bash
curl -sS "http://localhost:8080/firmwareimages/" | jq
```

All operations use `FIRMWARE_UPDATER_REGISTRY_HOST`. Non-firmware manifests are skipped. List and search return `[]` when the repository has no firmware images, including when it has not yet been created in the registry.

## Search Images

Search accepts these query parameters and returns an array of Fabrica `FirmwareImage` resources:

| Parameter | Matches | Comparison |
|---|---|---|
| `manufacturer` | `manufacturer` | Case-insensitive exact match. |
| `deviceType` | `deviceType` | Case-insensitive exact match. |
| `version` | semantic `version` | Case-insensitive exact match. |
| `model` | Any value in `models` | Case-insensitive substring match. |
| `target` | Any value in `targets` | Case-insensitive substring match. |
| `softwareId` | Any value in `softwareIds` | Case-insensitive substring match. |
| `versionString` | `versionString` | Case-insensitive substring match. |
| `tag` | Any free-form value in `tags` | Case-insensitive substring match. |
| `filename` | payload filename | Case-insensitive substring match. |

Multiple search parameters use AND semantics. Use `&` between parameters, not a second `?`:

```bash
curl -sS "http://localhost:8080/firmwareimages/search?version=2.1.0-59&softwareId=sc:*:*:*" | jq
```

A search must contain at least one supported filter unless `latest=true` is supplied. Unknown query parameters are ignored by the HTTP handler.

### Latest matching image

Set `latest=true` to return only the image with the highest valid semantic `version` after all other filters are applied. It can be used by itself to find the newest valid image in a repository:

```bash
curl -sS "http://localhost:8080/firmwareimages/search?softwareId=sc:*:*:*&latest=true" | jq
```

Invalid semantic versions are excluded from latest selection. If multiple images have the same version, the OCI tag provides a deterministic tie-breaker. The response remains a list envelope, with zero or one item.

## Get One Image

Select an image by its tag in the configured repository:

```bash
curl -sS "http://localhost:8080/firmwareimages/image?tag=3.0.1" | jq
```

The endpoint returns `404 Not Found` when the tag is absent or does not identify a firmware bundle.

## Delete an Image

Delete a uniquely tagged image:

```bash
curl -i -X DELETE "http://localhost:8080/firmwareimages/?tag=3.0.1"
```

A successful deletion returns `204 No Content`. OCI deletion occurs by manifest digest. If another tag points to the same digest, the API returns `409 Conflict` and leaves the manifest unchanged:

```bash
curl -i -X DELETE "http://localhost:8080/firmwareimages/?tag=3.0.1&force=false"
```

To explicitly delete a shared manifest and all tags pointing to it:

```bash
curl -i -X DELETE "http://localhost:8080/firmwareimages/?tag=3.0.1&force=true"
```

Registry blob garbage collection is managed by the registry and is not triggered by this API.

## Import `images.json`

The repository includes [upload_images_to_registry.py](../tools/upload_images_to_registry.py) for importing the catalog in `images.json`.

The importer maps:

| `images.json` field | API field |
|---|---|
| `semanticFirmwareVersion` | `version` |
| `target` | `targets` as a one-item array |
| `models` | `models` |
| `softwareIds` | `softwareIds` |
| `firmwareVersion` | `versionString` |
| `manufacturer` | `manufacturer` |
| `deviceType` | `deviceType` |
| `tags` | `tags` |
| `imageID` | default OCI tag |
| filename from `s3URL` | multipart file filename |

Run it from the repository root:

```bash
python tools/upload_images_to_registry.py \
  --images images.json \
  --payload-dir firmware
```

The importer expects payloads in `--payload-dir` named after the basename of each `s3URL`. If a file is missing, it creates a zero-byte placeholder with that filename and uploads it. It does not download from S3.

Preview the operation without creating files or making API requests:

```bash
python tools/upload_images_to_registry.py \
  --images images.json \
  --payload-dir firmware \
  --dry-run
```

Use `--continue-on-error` to process every catalog entry after an individual error. The importer does not accept a repository argument; uploads use the server configuration.

## HTTP Statuses

| Status | Meaning |
|---|---|
| `201` | Image uploaded. |
| `204` | Image manifest deleted. |
| `400` | Invalid metadata, repository, query parameter, or request. |
| `404` | Repository/tag/image was not found. |
| `409` | Delete was blocked because the manifest is shared by another tag. |
| `503` | Registry connectivity or upstream registry failure. |

## Troubleshooting

### `at least one search filter is required`

Use a supported filter, or add `latest=true`:

```text
/search?softwareId=sc:*:*:*&latest=true
```

Make sure multiple parameters are separated with `&`.

### `repository is configured by FIRMWARE_UPDATER_REGISTRY_HOST`

Remove `repository` from query parameters and upload metadata. Set `FIRMWARE_UPDATER_REGISTRY_HOST=registry:5000/firmware` on the server.

### Connection refused on `localhost:5000`

When the updater runs in Docker Compose, set `FIRMWARE_UPDATER_REGISTRY_HOST=registry:5000/firmware`. `localhost` resolves inside the updater container and does not refer to the registry service. API requests omit the repository entirely.

### TLS or certificate errors

Use a certificate trusted by the updater in normal operation. For the Compose self-signed test certificate, set `FIRMWARE_UPDATER_REPOSITORY_INSECURE_TLS=true`. This keeps HTTPS while bypassing certificate verification.

### Container networking issue

WARN[0000] Error validating CNI config file /etc/cni/net.d/firmware-net.conflist: [failed to find plugin "bridge" in path [/usr/lib/cni] failed to find plugin "portmap" in path [/usr/lib/cni] failed to find plugin "firewall" in path [/usr/lib/cni] failed to find plugin "tuning" in path [/usr/lib/cni]]
Error: unable to find network with name or ID firmware-net: network not found

Check /etc/containers/containers.conf, edit or create file:

[network]
cni_plugin_dirs = ["/usr/libexec/cni", "/opt/cni/bin", "/usr/lib/cni"]

