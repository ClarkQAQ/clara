#!/usr/bin/env bash
set -euo pipefail

: "${PUBLISH_URL:?}" "${PUBLISH_OWNER:?}" "${PUBLISH_TOKEN:?}" "${VERSION:?}"
source scripts/release/code-assets.sh "$1"

registry="${PUBLISH_URL%/}/api/packages/$PUBLISH_OWNER/generic/clara-code/$VERSION"
auth="Authorization: token $PUBLISH_TOKEN"
for asset in "${assets[@]}"; do
  url="$registry/$asset"
  status="$(curl --silent --show-error --retry 3 --output /dev/null --write-out '%{http_code}' \
    --header "$auth" --header 'Content-Type: application/octet-stream' --upload-file "$asset" "$url")"
  case "$status" in
    201) echo "Published $asset" ;;
    409)
      curl --fail --silent --show-error --location --header "$auth" "$url" | cmp - "$asset"
      echo "Already published $asset"
      ;;
    *)
      echo "Upload failed for $asset (HTTP $status)" >&2
      exit 1
      ;;
  esac
done
