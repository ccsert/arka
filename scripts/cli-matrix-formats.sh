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
