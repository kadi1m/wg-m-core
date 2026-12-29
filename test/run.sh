#!/usr/bin/env bash
# Runs everything: unit tests, then the end-to-end parts, several at once.
#   bash test/run.sh            all
#   bash test/run.sh access     only that end-to-end part
cd "$(dirname "$0")/.." || exit 1
export MSYS_NO_PATHCONV=1
[ $# -gt 0 ] || { go vet ./... && go test ./...; } || exit 1
docker build -q -t wg-m-core:e2e . >/dev/null || exit 1
docker build -q --build-arg VERSION=v9.9.9 -t wg-m-core:e2e-next . >/dev/null || exit 1
docker build -q -t wg-m-core-e2e-client -f test/Dockerfile.client test >/dev/null || exit 1
docker build -q -t wg-m-core-e2e-machine -f test/Dockerfile.machine test >/dev/null || exit 1
# Six at a time: each part runs several machines.
if printf '%s\n' ${@:-access products rules trust lifecycle published install prompts join rejoin update} |
  xargs -P 6 -I{} sh -c 'out=$(bash test/{}.sh 2>&1); rc=$?; echo "$out"; exit $rc'; then
  echo "ALL PASSED"
else
  echo "SOME FAILED"
  exit 1
fi
