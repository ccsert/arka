import { createHash } from 'node:crypto';
import { createServer } from 'node:http';

const token = process.env.ARKA_E2E_FIXTURE_SCANNER_TOKEN;
if (!token) throw new Error('A scanner fixture token is required');

const toolchain = {
  syftVersion: 'console-e2e-syft',
  grypeVersion: 'console-e2e-grype',
  dbVersion: 'console-e2e-license-db',
  dbSchema: '6',
  dbBuiltAt: new Date().toISOString(),
  dbReady: true,
};

function send(response, code, body) {
  response.writeHead(code, { 'Content-Type': 'application/json' });
  response.end(JSON.stringify(body));
}

const server = createServer(async (request, response) => {
  if (request.headers.authorization !== `Bearer ${token}`) return send(response, 401, {});
  if (request.url === '/internal/status' && request.method === 'GET') {
    return send(response, 200, { ...toolchain, ready: true, diskReady: true });
  }
  if (request.url !== '/internal/scan' || request.method !== 'POST') return send(response, 404, {});

  try {
    const chunks = [];
    for await (const chunk of request) chunks.push(chunk);
    const bytes = Buffer.concat(chunks);
    const sha256 = createHash('sha256').update(bytes).digest('hex');
    const inputName = request.headers['x-arka-scan-filename'];
    if (sha256 !== request.headers['x-arka-scan-sha256'] || typeof inputName !== 'string') {
      return send(response, 400, { message: 'Scanner evidence digest or profile mismatch' });
    }
    const { components } = JSON.parse(bytes.toString('utf8'));
    const cycloneDx = { bomFormat: 'CycloneDX', specVersion: '1.6', version: 1,
      components: components.map(({ name, version, purl, license }) => ({
        name, version, purl, type: 'library', licenses: [{ expression: license }],
      })) };
    const spdx = { spdxVersion: 'SPDX-2.3', SPDXID: 'SPDXRef-DOCUMENT', name: 'Arka Console fixture',
      packages: components.map(({ name, version, purl, license }, index) => ({
        SPDXID: `SPDXRef-Package-${index}`, name, versionInfo: version, licenseConcluded: license,
        licenseDeclared: license, externalRefs: [{ referenceType: 'purl', referenceLocator: purl }],
      })) };
    return send(response, 200, { ...toolchain, sha256, profile: `v1:${inputName}`, cycloneDx, spdx, findings: [] });
  } catch {
    return send(response, 422, { message: 'Invalid license fixture artifact' });
  }
});

server.listen(0, '127.0.0.1', () => console.log(server.address().port));
