#!/usr/bin/env bash
set -euo pipefail

repo_root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
verify="$repo_root/scripts/verify-release-offline.sh"
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
assets="$scratch/release assets"
mkdir "$scratch/bin" "$assets" "$scratch/image"
export PATH="$scratch/bin:$PATH"
export TEST_RELEASE_IDENTITY='https://github.com/ccsert/arka/.github/workflows/release.yml@refs/tags/v1.0.0-rc.1'
export TEST_RELEASE_ISSUER=https://token.actions.githubusercontent.com
export TEST_IMAGE_DIGEST=sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa

# Verify real local signature bytes; the test double enforces the Cosign CLI
# trust/identity contract without needing a Fulcio, Rekor, TUF or registry service.
cat > "$scratch/bin/cosign" <<'COSIGN'
#!/usr/bin/env bash
set -euo pipefail
operation=$1
shift
offline='' root='' identity='' issuer='' bundle='' local_image=false output=''
while [[ $# -gt 0 ]]; do
    case $1 in
        --offline=true) offline=$1; shift ;;
        --trusted-root) root=$2; shift 2 ;;
        --certificate-identity-regexp) identity=$2; shift 2 ;;
        --certificate-oidc-issuer) issuer=$2; shift 2 ;;
        --bundle) bundle=$2; shift 2 ;;
        --local-image) local_image=true; shift ;;
        --output=json) output=$1; shift ;;
        --) shift; break ;;
        *) exit 90 ;;
    esac
done
[[ $# == 1 && -n $offline && -s $root ]]
[[ $TEST_RELEASE_IDENTITY =~ $identity && $issuer == "$TEST_RELEASE_ISSUER" ]]
case $operation in
    verify-blob) openssl dgst -sha256 -verify <(jq -er .testPublicKey "$root") -signature "$bundle" "$1" ;;
    verify)
        [[ -n $output ]]
        if [[ $local_image == true ]]; then
            [[ -f $1/index.json ]]
        else
            [[ $1 == mirror.example.invalid/arka:relocated ]]
        fi
        jq -nc --arg digest "$TEST_IMAGE_DIGEST" '[{critical:{image:{"docker-manifest-digest":$digest}}}]'
        ;;
    *) exit 91 ;;
esac
COSIGN
chmod +x "$scratch/bin/cosign"

openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out "$scratch/private.pem"
openssl pkey -in "$scratch/private.pem" -pubout > "$scratch/public.pem"
root="$scratch/independent-root.json"
jq -n --rawfile key "$scratch/public.pem" '{testPublicKey:$key}' > "$root"
cp "$root" "$assets/sigstore-trusted-root.json"
archive=arkactl-v1.0.0-rc.1-linux-amd64.tar.gz
printf 'original archive\n' > "$assets/$archive"
printf '{}' > "$scratch/image/index.json"
printf '{"imageLayoutVersion":"1.0.0"}' > "$scratch/image/oci-layout"
(
    cd "$assets"
    root_sum=$(shasum -a 256 sigstore-trusted-root.json | cut -d ' ' -f 1)
    jq -n --arg root_sum "$root_sum" --arg server "$TEST_IMAGE_DIGEST" '
        {trustedRoot:{file:"sigstore-trusted-root.json",sha256:$root_sum},sha256sumsBundle:"SHA256SUMS.txt.bundle",
         serverImageDigest:$server,scannerImageDigest:("sha256:" + ("b" * 64))}
    ' > release-manifest.json
    shasum -a 256 "$archive" release-manifest.json sigstore-trusted-root.json > SHA256SUMS.txt
    openssl dgst -sha256 -sign "$scratch/private.pem" -out SHA256SUMS.txt.bundle SHA256SUMS.txt
)
args=(--dir "$assets" --trusted-root "$root")
expect_failure() {
    local label=$1 error=$2
    shift 2
    if "$verify" "${args[@]}" "$@" > "$scratch/verify.log" 2>&1; then
        printf 'Verification accepted %s\n' "$label" >&2
        exit 1
    fi
    if ! grep -Fq "$error" "$scratch/verify.log"; then
        cat "$scratch/verify.log" >&2
        exit 1
    fi
    printf 'PASS: %s rejected\n' "$label"
}

"$verify" "${args[@]}"
printf 'PASS: authentic checksum signature, manifest and archive\n'
cp "$assets/$archive" "$scratch/archive"
printf 'tampered\n' >> "$assets/$archive"
expect_failure 'tampered archive' "SHA-256 mismatch for $archive"
mv "$scratch/archive" "$assets/$archive"

cp "$assets/SHA256SUMS.txt" "$scratch/checksums"
printf '\ntampered\n' >> "$assets/SHA256SUMS.txt"
expect_failure 'tampered checksums' 'invalid checksum signature'
mv "$scratch/checksums" "$assets/SHA256SUMS.txt"
expect_failure 'wrong identity' 'invalid checksum signature' --identity-regexp '^https://wrong\.invalid/'
expect_failure 'wrong OIDC issuer' 'invalid checksum signature' --oidc-issuer https://wrong.invalid
mv "$assets/SHA256SUMS.txt.bundle" "$scratch/bundle"
expect_failure 'missing bundle' 'missing SHA256SUMS.txt.bundle'
mv "$scratch/bundle" "$assets/SHA256SUMS.txt.bundle"

mv "$assets/release-manifest.json" "$scratch/manifest.json"
mv "$assets/$archive" "$scratch/archive"
"$verify" "${args[@]}" --manifest "$scratch/manifest.json" --image "$scratch/image"
mv "$scratch/manifest.json" "$assets/release-manifest.json"
mv "$scratch/archive" "$assets/$archive"
"$verify" "${args[@]}" --image mirror.example.invalid/arka:relocated
TEST_IMAGE_DIGEST=sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc \
    expect_failure 'signed image from a different release' 'verified image digest is absent' --image "$scratch/image"
"$verify" "${args[@]}" --image irrelevant --skip-image-verify
printf 'PASS: registry, local OCI layout and asset-only verification paths\n'
