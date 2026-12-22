#!/bin/sh
set -eu

url="${OPENSEARCH_DASHBOARDS_URL:-http://opensearch-dashboards:5601}"
file="/init/dashboards.ndjson"

until curl -sf "$url/api/status" >/dev/null; do
  sleep 2
done

attempt=1
while [ "$attempt" -le 30 ]; do
  response=$(curl -sS -X POST \
    -H 'osd-xsrf: true' \
    -F "file=@${file}" \
    "${url}/api/saved_objects/_import?overwrite=true" || true)
  echo "$response"
  if echo "$response" | grep -q '"success":true'; then
    exit 0
  fi
  attempt=$((attempt + 1))
  sleep 3
done

echo "failed to import OpenSearch Dashboards saved objects" >&2
exit 1
