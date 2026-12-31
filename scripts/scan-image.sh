#!/usr/bin/env bash
set -euo pipefail
scanner=ghcr.io/aquasecurity/trivy:0.77.0@sha256:6c905f47039ccead7e05e9c452b9a880e02d5a410d7eb6b70fa71fd9f7f54a36
docker run --rm --volume "$1:/image.tar:ro" "$scanner" image \
  --input /image.tar --scanners vuln --format json --no-progress |
  python3 "$(dirname -- "${BASH_SOURCE[0]}")/image-scan.py" "$2"
if [[ "$2" == release ]]; then
  docker run --rm --volume "$1:/image.tar:ro" "$scanner" image \
    --input /image.tar --format spdx-json --no-progress > "$(dirname "$1")/image.spdx.json"
fi
