# Docker and OCI images

In the Console, create the OCI Hosted repository `images-hosted`. Set the `images-cache` Proxy upstream to the OCI Distribution service root, such as `https://registry.example.org`. Arka adds `v2/<image>/manifests/…` and `v2/<image>/blobs/…`. For a private upstream, configure Basic or Bearer credentials as the upstream requires. Verify manifest and layer downloads with a cold cache. Create the `images-public` Group and add Hosted before Proxy.

Sign in to Docker using the externally reachable hostname and any non-default port. The first path segment of an image reference is the Arka repository, followed by an image name that can include a namespace. Docker uses the standard `/v2/` path. Arka also serves `/repository/<repo>/v2/…`. Set `ARKA_BASE_URL` to the externally reachable root URL. Arka uses it for the `/v2/token` Bearer challenge and upload Location headers.

```bash
REGISTRY=packages.example.org
printf '%s\n' "$ARKA_TOKEN" | docker login "$REGISTRY" -u "$ARKA_USER" --password-stdin
# A local image my-app:1.0.0 is already available.
docker tag my-app:1.0.0 "$REGISTRY/images-hosted/team/my-app:1.0.0"
docker push "$REGISTRY/images-hosted/team/my-app:1.0.0"
docker pull "$REGISTRY/images-public/team/my-app:1.0.0"
```

Grant the CI token’s owner `write` on Hosted, which includes read access. Grant Group consumers `read` on Group and its relevant members. To pin content in CI, use crane to read the manifest digest and pull by that digest.

```bash
ref="$REGISTRY/images-public/team/my-app"
digest=$(crane digest "$ref:1.0.0")
crane pull "$ref@$digest" image.tar
```

If login works but push returns 403, check that the target is writable Hosted, the image starts with the correct repository name, and the account has permission. If the client reaches an internal address, check the challenge `realm`, chunked-upload `Location`, and `ARKA_BASE_URL`. Reverse proxies must forward `/v2/`, including `/v2/token`, and support large request bodies. Use `crane --insecure` for local plain HTTP testing only. The production example uses HTTPS.
