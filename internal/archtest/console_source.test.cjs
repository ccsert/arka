const assert = require('node:assert/strict');
const path = require('node:path');
const { test } = require('node:test');
const ts = require('../../console/node_modules/typescript');

const consoleSrc = path.resolve(__dirname, '../../console/src');
const locales = ['zh-CN', 'en-US'];
const compilerOptions = { jsx: ts.JsxEmit.Preserve, noLib: true, noResolve: true };

function unwrapped(node) {
  while (node && (ts.isParenthesizedExpression(node) || ts.isAsExpression(node) ||
                  ts.isSatisfiesExpression(node) || ts.isNonNullExpression(node))) {
    node = node.expression;
  }
  return node;
}

function stringLiteral(node) {
  node = unwrapped(node);
  return node && ts.isStringLiteralLike(node) ? node.text : undefined;
}

function propertyName(name) {
  if (name && ts.isIdentifier(name)) return name.text;
  return stringLiteral(name && ts.isComputedPropertyName(name) ? name.expression : name);
}

function location(node) {
  const file = node.getSourceFile();
  const { line, character } = file.getLineAndCharacterOfPosition(node.getStart());
  return `${path.relative(process.cwd(), file.fileName)}:${line + 1}:${character + 1}`;
}

function objectProperties(node, label, issues) {
  const entries = new Map();
  const value = unwrapped(node);
  if (!value || !ts.isObjectLiteralExpression(value)) {
    issues.push(`${label} must be a non-empty object literal`);
    return entries;
  }
  for (const property of value.properties) {
    const key = propertyName(property.name);
    if (key === undefined || !ts.isPropertyAssignment(property)) {
      issues.push(`${location(property)}: ${label} entries must use static property names`);
      continue;
    }
    if (entries.has(key)) {
      issues.push(`${location(property)}: duplicate ${label} key '${key}'`);
      continue;
    }
    entries.set(key, property.initializer);
  }
  if (!value.properties.length) issues.push(`${label} must be a non-empty object literal`);
  return entries;
}

function translationKeys(file, issues) {
  const declarations = new Map();
  for (const statement of file.statements) {
    if (!ts.isVariableStatement(statement)) continue;
    for (const declaration of statement.declarationList.declarations) {
      if (ts.isIdentifier(declaration.name)) {
        declarations.set(declaration.name.text, declaration.initializer);
      }
    }
  }
  const dictionaries = objectProperties(declarations.get('dictionaries'), 'locale map', issues);
  const [zh, en] = locales.map(locale => {
    const dictionary = unwrapped(dictionaries.get(locale));
    const value = dictionary && ts.isIdentifier(dictionary) ? declarations.get(dictionary.text) : dictionary;
    return objectProperties(value, locale, issues);
  });
  for (const [keys, other, locale] of [[zh, en, 'en-US'], [en, zh, 'zh-CN']]) {
    for (const [key, node] of keys) {
      if (!other.has(key)) issues.push(`${location(node)}: translation '${key}' is missing from ${locale}`);
    }
  }
  return new Set([...zh.keys()].filter(key => en.has(key)));
}

// Follow simple const aliases so a local URL or Request cannot hide a fetch.
function resolveConst(node, checker, seen = new Set()) {
  node = unwrapped(node);
  while (node && ts.isIdentifier(node)) {
    const declaration = checker.getSymbolAtLocation(node)?.valueDeclaration;
    if (!declaration || !ts.isVariableDeclaration(declaration) ||
        !(declaration.parent.flags & ts.NodeFlags.Const) || seen.has(declaration)) break;
    seen.add(declaration);
    node = unwrapped(declaration.initializer);
  }
  return node;
}

function usesNativeFetch(expression, checker) {
  const callee = resolveConst(expression, checker);
  if (!callee) return false;
  if (ts.isIdentifier(callee)) {
    return callee.text === 'fetch' && !checker.getSymbolAtLocation(callee)?.declarations?.length;
  }
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return false;
  const receiver = unwrapped(callee.expression);
  const member = ts.isPropertyAccessExpression(callee) ? callee.name.text : stringLiteral(callee.argumentExpression);
  return member === 'fetch' && ts.isIdentifier(receiver) &&
    ['window', 'globalThis', 'self'].includes(receiver.text) &&
    !checker.getSymbolAtLocation(receiver)?.declarations?.length;
}

function staticURL(node, checker, seen = new Set()) {
  node = resolveConst(node, checker);
  if (!node || seen.has(node)) return undefined;
  const literal = stringLiteral(node);
  if (literal !== undefined) return literal;
  const next = new Set(seen).add(node);
  if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.PlusToken) {
    const left = staticURL(node.left, checker, next);
    const right = staticURL(node.right, checker, next);
    return left === undefined || right === undefined ? undefined : left + right;
  }
  if (ts.isNewExpression(node) && ts.isIdentifier(node.expression)) {
    const [url, base] = node.arguments ?? [];
    if (node.expression.text === 'Request') return staticURL(url, checker, next);
    if (node.expression.text === 'URL') {
      const value = staticURL(url, checker, next);
      if (value === undefined) return undefined;
      return URL.parse(value, staticURL(base, checker, next))?.href;
    }
  }
  return undefined;
}

function isProvenNonManagementURL(node, checker) {
  const url = staticURL(node, checker);
  if (!url || !/^(?:https?:)?\//i.test(url)) return false;
  const pathname = URL.parse(url, 'https://console.invalid')?.pathname;
  return pathname !== undefined && pathname !== '/api/v1' && !pathname.startsWith('/api/v1/');
}

function isAllowedProtocolDownload(file, call, url, checker) {
  // Private asset downloads need a Bearer header on a protocol URL supplied
  // by the server. Whitelist that call's owner and URL, never the whole file.
  if (file !== 'components/RepositoryBrowser.tsx') return false;
  const owner = ts.findAncestor(call, node => ts.isVariableDeclaration(node) &&
    ts.isIdentifier(node.name) && node.name.text === 'downloadPrivateAsset');
  const target = resolveConst(url, checker);
  return owner && target && ts.isNewExpression(target) && target.expression.getText() === 'URL' &&
    target.arguments?.length === 2 && target.arguments[0].getText() === 'detail.downloadPath' &&
    target.arguments[1].getText() === 'window.location.origin';
}

function inspectConsoleSource(file, relativePath, checker, keys) {
  const issues = [];
  function visit(node) {
    if (ts.isCallExpression(node)) {
      const callee = unwrapped(node.expression);
      const firstArg = node.arguments[0];
      if (ts.isIdentifier(callee) && callee.text === 't') {
        const key = stringLiteral(firstArg);
        if (key !== undefined && !keys.has(key)) {
          issues.push(`${location(firstArg)}: unknown translation key '${key}'`);
        }
      }
      if (usesNativeFetch(callee, checker) && !isProvenNonManagementURL(firstArg, checker) &&
          !isAllowedProtocolDownload(relativePath, node, firstArg, checker)) {
        issues.push(`${location(node)}: raw fetch may target /api/v1; use the generated client in src/client/sdk.gen.ts`);
      }
    }
    ts.forEachChild(node, visit);
  }
  visit(file);
  return issues;
}

test('Console dictionaries and SDK usage', () => {
  const sources = ts.sys.readDirectory(consoleSrc, ['.ts', '.tsx'], ['client/**']);
  assert.ok(sources.length > 0, 'Console source files must exist');
  const program = ts.createProgram(sources, compilerOptions);
  const checker = program.getTypeChecker();
  const i18n = program.getSourceFile(path.join(consoleSrc, 'lib/i18n.tsx'));
  assert.ok(i18n, 'Console i18n.tsx must exist');
  const issues = [];
  const keys = translationKeys(i18n, issues);
  for (const file of program.getSourceFiles()) {
    issues.push(...inspectConsoleSource(file, path.relative(consoleSrc, file.fileName), checker, keys));
  }
  assert.deepEqual(issues, [], issues.join('\n'));
});

function fixture(source, relativePath = 'pages/Fixture.tsx') {
  const filename = path.join(consoleSrc, relativePath);
  const file = ts.createSourceFile(filename, source, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
  const host = ts.createCompilerHost(compilerOptions);
  host.getSourceFile = name => name === filename ? file : undefined;
  const program = ts.createProgram([filename], compilerOptions, host);
  return { file, checker: program.getTypeChecker(), relativePath };
}

test('translation fixtures catch missing keys, duplicates and unknown literal calls', () => {
  const { file } = fixture(`
    const zhCN = {
      'shared': 'OK',
      ["shared"]: 'duplicate',
      zhOnly: 'missing from English',
    } as const;
    const enUS = { shared: 'OK', enOnly: 'missing from Chinese' };
    const dictionaries = { 'zh-CN': zhCN, 'en-US': enUS };
  `);
  const issues = [];
  const keys = translationKeys(file, issues);
  assert.deepEqual([...keys], ['shared']);
  assert.equal(issues.length, 3);
  assert.match(issues[0], /duplicate zh-CN key 'shared'/);
  assert.match(issues[1], /'zhOnly' is missing from en-US/);
  assert.match(issues[2], /'enOnly' is missing from zh-CN/);

  const page = fixture(`
    // t('commented')
    const documentation = "t('quoted')";
    export const render = (key: string) => <>{t('shared')}{t(key)}{t(
      "unknown"
    )}</>;
  `);
  const references = inspectConsoleSource(page.file, page.relativePath, page.checker, keys);
  assert.equal(references.length, 1);
  assert.match(references[0], /unknown translation key 'unknown'/);
});

test('fetch fixtures distinguish SDK calls and protocol downloads from management fetches', () => {
  const page = fixture(`
    // fetch('/api/v1/commented');
    const documentation = "fetch('/api/v1/quoted')";
    export async function load(id: string) {
      await listRepositories();
      await query.refetch();
      await client.fetch('/api/v1/repositories');
      await fetch('/repository/releases/archive.tar.gz');
      await window.fetch(\`/repository/releases/manifest.json\`);
      await fetch('/api/v1');
      await fetch(\`/api/v1/repositories/\${id}\`);
      await globalThis.fetch(new Request('https://arka.local/api/v1/repositories'));
      const native = window['fetch'];
      const path = '/api' + '/v1/ready';
      await native(path);
      await fetch(new URL('ready', 'https://arka.local/api/v1/'));
    }
  `);
  const issues = inspectConsoleSource(page.file, page.relativePath, page.checker, new Set());
  assert.equal(issues.length, 5, issues.join('\n'));
  for (const issue of issues) assert.match(issue, /raw fetch may target \/api\/v1/);

  const component = fixture(`
    const downloadPrivateAsset = () => {
      const url = new URL(detail.downloadPath, window.location.origin);
      fetch(url);
    };
    fetch(new URL(detail.downloadPath, window.location.origin));
    const load = () => fetch('/api/v1/tasks');
  `, 'components/RepositoryBrowser.tsx');
  const calls = inspectConsoleSource(component.file, component.relativePath, component.checker, new Set());
  assert.equal(calls.length, 2, calls.join('\n'));
});
