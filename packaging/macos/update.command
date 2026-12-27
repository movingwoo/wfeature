#!/bin/sh
set -e
cd "$(dirname "$0")"
result=0
./wfeature-server -update "$@" || result=$?
if [ -t 0 ]; then
    printf "\nPress Enter to close this window. "
    read -r reply || true
fi
exit "$result"
