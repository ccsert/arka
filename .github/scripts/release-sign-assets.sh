#!/usr/bin/env bash
set -euo pipefail

cd "$1"
sha256sum --check --strict SHA256SUMS.txt
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
export TUF_ROOT="$scratch/tuf"
cosign initialize
root=sigstore-trusted-root.json
bundle=SHA256SUMS.txt.bundle
cp "$TUF_ROOT/tuf-repo-cdn.sigstore.dev/targets/trusted_root.json" "$root"
jq -e '
  .mediaType == "application/vnd.dev.sigstore.trustedroot+json;version=0.1" and
  (.certificateAuthorities | type == "array" and length > 0) and
  (.tlogs | type == "array" and length > 0) and
  (.ctlogs | type == "array" and length > 0)
' "$root" >/dev/null
root_sha=$(sha256sum "$root" | cut -d ' ' -f 1)
identity_regexp="^$(printf '%s' "$CERTIFICATE_IDENTITY" | sed 's/[][\\.^$*+?(){}|]/\\&/g')\$"
jq --arg root "$root" --arg root_sha "$root_sha" --arg bundle "$bundle" \
  --arg identity "$identity_regexp" --arg issuer "$CERTIFICATE_ISSUER" '
  . + {trustedRoot: {file: $root, sha256: $root_sha}, sha256sumsBundle: $bundle,
       certificateIdentityRegexp: $identity, certificateOidcIssuer: $issuer}
' release-manifest.json > "$scratch/release-manifest.json"
cp "$scratch/release-manifest.json" release-manifest.json
sha256sum -- *.tar.gz *.zip *.tgz release-manifest.json "$root" > SHA256SUMS.txt
sha256sum --check --strict SHA256SUMS.txt

for kind in server scanner; do
  reference=$(jq -er --arg kind "$kind" '.images[$kind] | .repository + "@" + .digest' release-manifest.json)
  cosign sign --yes --trusted-root "$root" "$reference"
done
chart=$(jq -er '.chart | .reference + "@" + .digest' release-manifest.json)
cosign sign --yes --trusted-root "$root" "${chart#oci://}"
cosign sign-blob --yes --trusted-root "$root" --bundle "$bundle" SHA256SUMS.txt
# Export the detached signature and certificate from the same signing event.
jq -er '.messageSignature.signature | select(type == "string" and length > 0)' "$bundle" > SHA256SUMS.txt.sig
jq -er '(.verificationMaterial.certificate.rawBytes // .verificationMaterial.x509CertificateChain.certificates[0].rawBytes) |
  select(type == "string" and length > 0)' "$bundle" |
  openssl base64 -d -A | openssl x509 -inform DER -out SHA256SUMS.txt.pem
