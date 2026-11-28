#!/usr/bin/env bash
set -euo pipefail

tag=${REQUESTED_VERSION:-}
publish=false
if [[ $GITHUB_EVENT_NAME == push || "${DRY_RUN:-true}" == false ]]; then
  publish=true
  if [[ $GITHUB_REF_TYPE != tag || ( -n $tag && $tag != "$GITHUB_REF_NAME" ) ]]; then
    echo 'To publish, run the workflow on an existing version tag matching the version input.' >&2
    exit 1
  fi
fi
if [[ -z $tag ]]; then
  if [[ $GITHUB_REF_TYPE == tag ]]; then
    tag=$GITHUB_REF_NAME
  else
    tag=v0.0.0-dryrun
  fi
fi

version_pattern='^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-([0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*))?$'
if [[ ! $tag =~ $version_pattern || ${#tag} -gt 129 ]]; then
  printf 'Invalid version tag for GitHub Releases, OCI and Helm: %s\n' "$tag" >&2
  exit 1
fi
is_prerelease=false
if [[ $tag == *-* ]]; then
  is_prerelease=true
  IFS=. read -r -a identifiers <<< "${tag#*-}"
  for identifier in "${identifiers[@]}"; do
    if [[ $identifier =~ ^0[0-9]+$ ]]; then
      printf 'Numeric prerelease identifiers cannot have leading zeroes: %s\n' "$tag" >&2
      exit 1
    fi
  done
fi

version=${tag#v}
commit=$(git rev-parse HEAD)
test "$commit" = "$(git rev-parse "$GITHUB_SHA^{commit}")"
# The commit timestamp gives retries and all platforms the same build metadata.
created=$(TZ=UTC git show -s --format=%cd --date=iso-strict-local HEAD)
version_ldflags=$(make --no-print-directory version-ldflags VERSION="$version" COMMIT="$commit" BUILD_DATE="$created")
registry="ghcr.io/${GITHUB_REPOSITORY_OWNER,,}"
{
  echo "tag=$tag"
  echo "version=$version"
  echo "commit=$commit"
  echo "created=$created"
  echo "publish=$publish"
  echo "is_prerelease=$is_prerelease"
  echo "ldflags=-s -w -buildid=$tag/$commit/$created $version_ldflags"
  echo "image=$registry/arka"
  echo "scanner=$registry/arka-scanner"
  echo "chart=$registry/charts/arka"
} >> "$GITHUB_OUTPUT"
