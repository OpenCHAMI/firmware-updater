#!/usr/bin/env python3
"""Upload firmware payloads described by images.json through the firmwareimages API.

Payload files are resolved from --payload-dir using the filename from an image
record's s3URL. When a payload is absent, the script creates and uploads a
zero-byte placeholder with that filename. The script does not fetch S3 objects.
"""

from __future__ import annotations

import argparse
import json
import mimetypes
import sys
import uuid
from pathlib import Path, PurePosixPath
from typing import Any
from urllib.error import HTTPError, URLError
from urllib.request import Request, urlopen


def parse_args() -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--images", type=Path, default=Path("images.json"), help="Path to images.json (default: images.json)")
    parser.add_argument("--payload-dir", type=Path, required=True, help="Directory containing payload files named by each s3URL basename")
    parser.add_argument("--api-url", default="http://127.0.0.1:8080", help="Firmware updater API base URL")
    parser.add_argument("--tag-template", default="{imageID}", help="OCI tag template using image fields (default: {imageID})")
    parser.add_argument("--timeout", type=float, default=120.0, help="HTTP timeout in seconds (default: 120)")
    parser.add_argument("--dry-run", action="store_true", help="Validate and display uploads without sending requests")
    parser.add_argument("--continue-on-error", action="store_true", help="Upload remaining images after an error")
    return parser.parse_args()


def payload_path(image: dict[str, Any], payload_dir: Path, create_dummy: bool) -> tuple[Path, bool]:
    source = str(image.get("s3URL", "")).strip()
    filename = PurePosixPath(source).name
    if not filename:
        raise ValueError("s3URL has no payload filename")
    path = payload_dir / filename
    if path.is_file():
        return path, False
    if path.exists():
        raise ValueError(f"payload path is not a file: {path}")
    if create_dummy:
        path.parent.mkdir(parents=True, exist_ok=True)
        path.touch(exist_ok=False)
    return path, True


def metadata_for(image: dict[str, Any], tag_template: str) -> dict[str, Any]:
    image_id = str(image.get("imageID", "")).strip()
    version = str(image.get("semanticFirmwareVersion", "")).strip()
    target = str(image.get("target", "")).strip()
    if not image_id or not version or not target:
        raise ValueError("imageID, semanticFirmwareVersion, and target are required")

    try:
        tag = tag_template.format(**image).strip()
    except KeyError as error:
        raise ValueError(f"tag template references missing field {error.args[0]!r}") from error
    if not tag:
        raise ValueError("tag template produced an empty tag")

    return {
        "tag": tag,
        "version": version,
        "targets": [target],
        "models": string_list(image.get("models")),
        "softwareIds": string_list(image.get("softwareIds")),
        "versionString": str(image.get("firmwareVersion", "")).strip(),
        "manufacturer": str(image.get("manufacturer", "")).strip(),
        "deviceType": str(image.get("deviceType", "")).strip(),
        "tags": string_list(image.get("tags")),
    }


def string_list(value: Any) -> list[str]:
    if not isinstance(value, list):
        return []
    return [str(item).strip() for item in value if str(item).strip()]


def multipart_body(metadata: dict[str, Any], payload: Path) -> tuple[bytes, str]:
    boundary = f"----firmware-updater-{uuid.uuid4().hex}"
    content_type = mimetypes.guess_type(payload.name)[0] or "application/octet-stream"
    body = bytearray()

    def add_text(value: str) -> None:
        body.extend(value.encode("utf-8"))

    add_text(f"--{boundary}\r\n")
    add_text('Content-Disposition: form-data; name="metadata"\r\n')
    add_text("Content-Type: application/json\r\n\r\n")
    add_text(json.dumps(metadata, separators=(",", ":")))
    add_text("\r\n")
    add_text(f"--{boundary}\r\n")
    add_text(f'Content-Disposition: form-data; name="file"; filename="{payload.name}"\r\n')
    add_text(f"Content-Type: {content_type}\r\n\r\n")
    body.extend(payload.read_bytes())
    add_text("\r\n")
    add_text(f"--{boundary}--\r\n")
    return bytes(body), boundary


def upload(api_url: str, metadata: dict[str, Any], payload: Path, timeout: float) -> None:
    body, boundary = multipart_body(metadata, payload)
    request = Request(
        api_url.rstrip("/") + "/firmwareimages/",
        data=body,
        method="POST",
        headers={"Content-Type": f"multipart/form-data; boundary={boundary}"},
    )
    try:
        with urlopen(request, timeout=timeout) as response:
            if response.status != 201:
                raise RuntimeError(f"unexpected HTTP status {response.status}: {response.read().decode(errors='replace')}")
    except HTTPError as error:
        body = error.read().decode(errors="replace").strip()
        message = f"HTTP {error.code}"
        if body:
            message += f": {body}"
        raise RuntimeError(message) from error


def main() -> int:
    args = parse_args()
    try:
        document = json.loads(args.images.read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError) as error:
        print(f"error: cannot read {args.images}: {error}", file=sys.stderr)
        return 2

    images = document.get("images")
    if not isinstance(images, list):
        print("error: images.json must contain an images array", file=sys.stderr)
        return 2

    failures = 0
    for index, image in enumerate(images, start=1):
        if not isinstance(image, dict):
            print(f"[{index}] error: image entry is not an object", file=sys.stderr)
            failures += 1
            if not args.continue_on_error:
                break
            continue
        try:
            metadata = metadata_for(image, args.tag_template)
            payload, created_dummy = payload_path(image, args.payload_dir, create_dummy=not args.dry_run)
            label = f"{metadata['tag']} ({payload.name})"
            if args.dry_run:
                suffix = " [would create dummy payload]" if created_dummy else ""
                print(f"[dry-run] {label}{suffix}")
            else:
                upload(args.api_url, metadata, payload, args.timeout)
                suffix = " [dummy payload]" if created_dummy else ""
                print(f"uploaded {label}{suffix}")
        except (FileNotFoundError, ValueError, HTTPError, URLError, OSError, RuntimeError) as error:
            print(f"[{index}] error: {error}", file=sys.stderr)
            failures += 1
            if not args.continue_on_error:
                break

    if failures:
        print(f"completed with {failures} failure(s)", file=sys.stderr)
        return 1
    print(f"completed {len(images)} image upload(s)")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
