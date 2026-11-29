#!/usr/bin/env bash

start_registry() {
  registry_id=$(docker run --rm --detach --publish 127.0.0.1::5000 registry:3.0.0)
  registry_address=$(docker port "$registry_id" 5000/tcp)
  curl --fail --silent --show-error --retry 15 --retry-connrefused \
    --retry-delay 1 --max-time 2 "http://$registry_address/v2/" >/dev/null
}

stop_registry() {
  if [[ -n ${registry_id:-} ]]; then
    docker rm -fv "$registry_id" >/dev/null
  fi
}
