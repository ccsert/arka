import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { createServer } from 'node:http';

const assets = JSON.parse(readFileSync(new URL('./nexus-assets.json', import.meta.url), 'utf8'));
const repository = 'legacy-raw';
const nextPage = 'nexus-smoke-page-2';
const api = '/service/rest/v1/';
const contentPath = `/repository/${repository}/`;
const contentType = 'text/plain';

const security = {
  'security/roles': [{ id: 'nx-admin', source: 'default', name: 'Nexus Administrator', privileges: ['nx-all'], roles: [], readOnly: true }],
  'security/users': [{ userId: 'admin', source: 'default', status: 'active', roles: ['nx-admin'], externalRoles: [] }],
  'security/privileges': [{ name: 'nx-all', type: 'wildcard', pattern: '*', readOnly: true }],
  'security/user-sources': [{ id: 'default', name: 'Local' }],
  'security/realms/active': ['NexusAuthenticatingRealm', 'NexusAuthorizingRealm'],
  'security/anonymous': { enabled: false, userId: 'anonymous', realmName: 'NexusAuthorizingRealm' },
  'security/content-selectors': [],
  'routing-rules': [],
};

const server = createServer((req, res) => {
  res.setHeader('Server', 'Nexus/3.76.1-01 (OSS)');
  const origin = `http://${req.headers.host}`;
  const url = new URL(req.url, origin);
  const resource = url.pathname.slice(api.length);
  const repo = { name: repository, format: 'raw', type: 'hosted', url: `${origin}${contentPath}` };

  function json(payload, status = 200) {
    res.writeHead(status, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify(payload));
  }

  if (req.method !== 'GET' && req.method !== 'HEAD') return json({ message: 'Method not allowed' }, 405);

  if (url.pathname.startsWith(contentPath)) {
    const asset = assets.find(({ path }) => url.pathname === contentPath + path);
    if (!asset) return json({ message: 'Asset not found' }, 404);
    res.writeHead(200, { 'Content-Type': contentType, 'Content-Length': Buffer.byteLength(asset.content) });
    return res.end(asset.content);
  }

  if (!url.pathname.startsWith(api)) return json({ message: 'Unknown endpoint' }, 404);
  if (resource === 'status') return res.writeHead(200).end();
  if (resource === 'repositories' || resource === 'repositorySettings') return json([repo]);
  if (resource === `repositories/${repository}`) return json(repo);
  if (resource === `repositories/raw/hosted/${repository}`) {
    return json({ ...repo, online: true, storage: { blobStoreName: 'default', strictContentTypeValidation: true, writePolicy: 'ALLOW' } });
  }
  if (resource === 'assets' || resource === 'components') {
    if (url.searchParams.get('repository') !== repository) return json({ message: 'Repository not found' }, 404);
    const token = url.searchParams.get('continuationToken');
    if (token !== null && token !== nextPage) return json({ message: 'Invalid continuation token' }, 400);
    // Two one-item pages exercise Arka's production inventory continuation loop.
    const index = token === null ? 0 : 1;
    const { path, content } = assets[index];
    const asset = {
      id: Buffer.from(`${repository}:asset-${index}`).toString('base64'),
      path, repository, format: 'raw', contentType, fileSize: Buffer.byteLength(content),
      downloadUrl: `${origin}${contentPath}${path}`,
      lastModified: '2025-01-01T00:00:00.000Z',
      checksum: Object.fromEntries(['sha256', 'sha1', 'md5'].map((algorithm) => [
        algorithm, createHash(algorithm).update(content).digest('hex'),
      ])),
    };
    const component = {
      id: Buffer.from(`${repository}:component-${index}`).toString('base64'),
      repository, format: 'raw', group: 'nexus-smoke', name: path.split('/').at(-1), version: null, assets: [asset],
    };
    return json({ items: [resource === 'assets' ? asset : component], continuationToken: index === 0 ? nextPage : null });
  }
  if (Object.hasOwn(security, resource)) {
    if (resource === 'security/users' && url.searchParams.has('source') && url.searchParams.get('source') !== 'default') {
      return json([]);
    }
    return json(security[resource]);
  }
  return json({ message: 'Unknown endpoint' }, 404);
});

server.listen(0, '127.0.0.1', () => console.log(server.address().port));
