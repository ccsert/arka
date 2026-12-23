#!/usr/bin/env bash
# Registered format names used by the full matrix and the path selector.
# shellcheck disable=SC2034
core=maven,npm,pypi,oci
# shellcheck disable=SC2034
wave2=go,cargo,helm,nuget,rubygems,apt,rpm,conan,alpine,composer,pub,ohpm
# shellcheck disable=SC2034
wave3=raw,ansible,cocoapods,conda,cran,gitlfs,hex,huggingface,swift,terraform

matrix_validate_formats() {
  local allowed=$1 selection=$2 format seen=,
  local -a requested
  [[ $selection && $selection != *, ]] || return 1
  IFS=, read -ra requested <<<"$selection"
  for format in "${requested[@]}"; do
    [[ $format && ,$allowed, == *",$format,"* && $seen != *",$format,"* ]] || return 1
    seen+="$format,"
  done
}

matrix_cached_tool_image() {
  local image expected version
  local -a args
  case "$1" in
    helm) expected=v3.19.0; args=(version --template '{{.Version}}') ;;
    conan) expected='Conan version 2.22.2'; args=(--version) ;;
    *) return 1 ;;
  esac
  image=$(docker image inspect -f '{{.Id}}' "${ARKA_MATRIX_CLIENT_IMAGE:-arka-cli-matrix:local}" 2>/dev/null) || return 1
  version=$(docker run --rm --pull never --network none --entrypoint "$1" "$image" "${args[@]}") || return 1
  [[ $version == "$expected" ]] || return 1
  printf '%s\n' "$image"
}
