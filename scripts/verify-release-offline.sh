#!/usr/bin/env bash
set -euo pipefail

usage() {
    cat <<'USAGE'
Usage: verify-release-offline.sh --dir DIR --trusted-root FILE [options]
  --trusted-root FILE     Public Sigstore trusted root authenticated out of band
  --manifest FILE         Release manifest (default: DIR/release-manifest.json)
  --identity-regexp RE    Expected certificate identity (default: Arka release workflow tags)
  --oidc-issuer URL       Expected issuer (default: GitHub Actions OIDC)
  --image REF_OR_DIR      Relocated registry reference or local layout from cosign save
  --skip-image-verify     Verify only the downloaded assets
An image directory needs no network. An image reference contacts its registry.
USAGE
}

fail() { printf 'Offline release verification failed: %s\n' "$*" >&2; exit 1; }

dir='' trusted_root='' manifest='' image=''
identity='^https://github\.com/ccsert/arka/\.github/workflows/release\.yml@refs/tags/v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z][0-9A-Za-z.-]*)?$'
issuer=https://token.actions.githubusercontent.com
skip_image=false
while [[ $# -gt 0 ]]; do
    case $1 in
        --dir|--trusted-root|--manifest|--identity-regexp|--oidc-issuer|--image)
            [[ $# -ge 2 && -n $2 && $2 != --* ]] || fail "$1 requires a value"
            case $1 in
                --dir) dir=$2 ;;
                --trusted-root) trusted_root=$2 ;;
                --manifest) manifest=$2 ;;
                --identity-regexp) identity=$2 ;;
                --oidc-issuer) issuer=$2 ;;
                --image) image=$2 ;;
            esac
            shift 2 ;;
        --skip-image-verify) skip_image=true; shift ;;
        --help|-h) usage; exit 0 ;;
        *) fail "unknown option $1" ;;
    esac
done

[[ -n $dir && -d $dir ]] || fail 'set --dir to a release asset directory'
[[ -n $trusted_root && -s $trusted_root && -f $trusted_root ]] ||
    fail 'set --trusted-root to a trusted Sigstore root file'
for command_name in cosign jq; do
    command -v "$command_name" >/dev/null || fail "$command_name is required"
done
if command -v sha256sum >/dev/null; then
    hash_command=(sha256sum)
elif command -v shasum >/dev/null; then
    hash_command=(shasum -a 256)
else
    fail 'sha256sum or shasum is required'
fi
hash_file() {
    local result
    result=$("${hash_command[@]}" < "$1") || return 1
    printf '%s\n' "${result%% *}"
}

dir=$(cd "$dir" && pwd)
manifest=${manifest:-"$dir/release-manifest.json"}
checksums="$dir/SHA256SUMS.txt"
bundle="$dir/SHA256SUMS.txt.bundle"
[[ -f $checksums && -s $checksums ]] || fail 'missing SHA256SUMS.txt'
[[ -f $bundle && -s $bundle ]] || fail 'missing SHA256SUMS.txt.bundle'
[[ -f $manifest && -s $manifest ]] || fail "missing release manifest $manifest"

trust=(--offline=true --trusted-root "$trusted_root"
    --certificate-identity-regexp "$identity" --certificate-oidc-issuer "$issuer")
cosign verify-blob "${trust[@]}" --bundle "$bundle" -- "$checksums" ||
    fail 'invalid checksum signature, signer identity, OIDC issuer or trust root'

record='^([0-9a-f]{64})[[:blank:]][ *]([A-Za-z0-9][A-Za-z0-9._+-]*)$'
manifest_verified=false
verified=0
while IFS= read -r line || [[ -n $line ]]; do
    [[ $line =~ $record ]] || fail "invalid checksum record: $line"
    expected=${BASH_REMATCH[1]}
    name=${BASH_REMATCH[2]}
    file="$dir/$name"
    if [[ $name == release-manifest.json ]]; then
        file=$manifest
        manifest_verified=true
    elif [[ ! -e $file && ! -L $file ]]; then
        continue  # Download only the archives you need.
    fi
    [[ -f $file ]] || fail "not a regular file: $file"
    actual=$(hash_file "$file") || fail "cannot hash $file"
    [[ $expected == "$actual" ]] || fail "SHA-256 mismatch for $name"
    printf '%s: OK\n' "$name"
    verified=$((verified + 1))
done < "$checksums"
[[ $manifest_verified == true ]] || fail 'release-manifest.json is missing from the signed checksum list'

release_root=$(jq -er '
    select(.trustedRoot.file == "sigstore-trusted-root.json" and .sha256sumsBundle == "SHA256SUMS.txt.bundle") |
    .trustedRoot.sha256 | select(type == "string" and test("^[0-9a-f]{64}$"))
' "$manifest") || fail 'invalid offline verification metadata in release-manifest.json'
[[ $(hash_file "$trusted_root") == "$release_root" ]] ||
    fail 'trusted-root SHA-256 differs from the signed release manifest'

if [[ -n $image && $skip_image == false ]]; then
    image_args=(--output=json)
    if [[ -d $image ]]; then
        [[ -f $image/oci-layout && -f $image/index.json ]] || fail "invalid local OCI layout: $image"
        image_args+=(--local-image)
    else
        registry=${image%%/*}
        [[ $image == */* && ( $registry == localhost || $registry == *.* || $registry == *:* ) ]] ||
            fail 'expected an existing OCI layout or a fully qualified registry image reference'
    fi
    # The registry or the layout can contain other signed releases. Require a
    # verified digest for one of the two image indexes bound to this release.
    server=$(jq -er '.serverImageDigest | select(type == "string" and test("^sha256:[0-9a-f]{64}$"))' "$manifest") ||
        fail 'invalid server image digest in release-manifest.json'
    scanner=$(jq -er '.scannerImageDigest | select(type == "string" and test("^sha256:[0-9a-f]{64}$"))' "$manifest") ||
        fail 'invalid Scanner image digest in release-manifest.json'
    signatures=$(cosign verify "${trust[@]}" "${image_args[@]}" -- "$image") ||
        fail "invalid image signature: $image"
    jq -e --arg server "$server" --arg scanner "$scanner" \
        'any(.[]; .critical.image["docker-manifest-digest"] == $server or .critical.image["docker-manifest-digest"] == $scanner)' \
        <<< "$signatures" >/dev/null || fail "verified image digest is absent from the signed release manifest: $image"
    printf '%s: image signature and release digest OK\n' "$image"
fi
printf 'Verified %s checksummed release files.\n' "$verified"
