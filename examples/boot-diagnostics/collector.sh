#!/usr/bin/env bash

# Keep collecting logs and preserve the debug pod when screenshot capture fails.
bash /scripts/run.sh
result=$?
bash /scripts/collect-console-logs.sh
logs_result=$?
if [ "$logs_result" -ne 0 ]; then
  result=$logs_result
fi
printf '%s\n' "$result" > /work/exit-code
if [ "$result" -eq 0 ]; then
  echo "Screenshot and console log collection succeeded; sleeping for debug."
else
  echo "ERROR: diagnostics collection failed (exit $result); sleeping for debug. Check collector logs and /work/proxy.log." >&2
fi
exec sleep infinity
