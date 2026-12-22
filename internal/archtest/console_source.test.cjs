const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const path = require('node:path');
const { test } = require('node:test');
const { runInNewContext } = require('node:vm');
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

function constDeclaration(node, checker) {
  if (!node || !ts.isIdentifier(node)) return undefined;
  const declaration = checker.getSymbolAtLocation(node)?.valueDeclaration;
  return declaration && ts.isVariableDeclaration(declaration) &&
    (declaration.parent.flags & ts.NodeFlags.Const) ? declaration : undefined;
}

// Index assignments by symbol, including object destructuring assignments.
function collectBindingWrites(file, checker) {
  const writes = new Map();
  function record(target, assignment, member) {
    const symbol = ts.isShorthandPropertyAssignment(target)
      ? checker.getShorthandAssignmentValueSymbol(target)
      : ts.isIdentifier(target) ? checker.getSymbolAtLocation(target) : undefined;
    if (!symbol?.valueDeclaration) return;
    if (!writes.has(symbol)) writes.set(symbol, []);
    writes.get(symbol).push({ assignment, member });
  }
  function visit(node) {
    if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.EqualsToken) {
      const target = unwrapped(node.left);
      if (ts.isObjectLiteralExpression(target)) {
        for (const property of target.properties) {
          if (ts.isPropertyAssignment(property) || ts.isShorthandPropertyAssignment(property)) {
            const member = propertyName(property.name);
            const binding = ts.isPropertyAssignment(property) ? unwrapped(property.initializer) : property;
            if (member !== undefined) record(binding, node, member);
          }
        }
      } else {
        record(target, node);
      }
    }
    ts.forEachChild(node, visit);
  }
  visit(file);
  return writes;
}

function functionScope(node) {
  return ts.findAncestor(node, ts.isFunctionLike) ?? node.getSourceFile();
}

// An earlier assignment in a conditional branch is a possible source. Only
// an assignment on the straight-line path to the use replaces earlier values.
function* possibleBindings(node, checker, writes) {
  const symbol = checker.getSymbolAtLocation(node);
  const declaration = symbol?.valueDeclaration;
  if (!declaration) return;
  const assignments = writes.get(symbol) ?? [];
  const scope = functionScope(declaration);
  for (let i = assignments.length - 1; i >= 0; i--) {
    const { assignment, member } = assignments[i];
    if (assignment.end > node.getStart() || assignment.pos < declaration.end) continue;
    const assignmentScope = functionScope(assignment);
    if (assignmentScope !== scope && !ts.findAncestor(node, ancestor => ancestor === assignmentScope)) continue;
    yield { value: assignment.right, member };
    let expression = assignment;
    while (ts.isParenthesizedExpression(expression.parent)) expression = expression.parent;
    if (ts.isExpressionStatement(expression.parent)) {
      for (let block = expression.parent.parent; block && (ts.isBlock(block) || ts.isSourceFile(block)); block = block.parent) {
        if (ts.findAncestor(node, ancestor => ancestor === block)) return;
      }
    }
  }
  if (ts.isVariableDeclaration(declaration) && declaration.initializer) {
    yield { value: declaration.initializer };
  } else if (ts.isBindingElement(declaration) && !declaration.dotDotDotToken &&
             ts.isObjectBindingPattern(declaration.parent) && ts.isVariableDeclaration(declaration.parent.parent)) {
    const member = propertyName(declaration.propertyName ?? declaration.name);
    if (member !== undefined) yield { value: declaration.parent.parent.initializer, member };
  }
}

function resolveConst(node, checker) {
  const seen = new Set();
  node = unwrapped(node);
  for (let declaration = constDeclaration(node, checker); declaration && !seen.has(declaration);
       declaration = constDeclaration(node, checker)) {
    seen.add(declaration);
    node = unwrapped(declaration.initializer);
  }
  return node;
}

function globalIdentifier(node, names, checker) {
  return node && ts.isIdentifier(node) && names.includes(node.text) &&
    !checker.getSymbolAtLocation(node)?.declarations?.length;
}

// Return the member and receiver for both property access and object
// destructuring, following the actual binding through lexical scopes.
function accessedMember(expression, checker) {
  const node = resolveConst(expression, checker);
  if (!node) return undefined;
  if (ts.isPropertyAccessExpression(node)) {
    return { name: node.name.text, receiver: node.expression };
  }
  if (ts.isElementAccessExpression(node)) {
    return { name: stringLiteral(node.argumentExpression), receiver: node.expression };
  }
  if (!ts.isIdentifier(node)) return undefined;
  const binding = checker.getSymbolAtLocation(node)?.valueDeclaration;
  if (!binding || !ts.isBindingElement(binding) || binding.dotDotDotToken ||
      !ts.isObjectBindingPattern(binding.parent)) return undefined;
  const declaration = binding.parent.parent;
  if (ts.isVariableDeclaration(declaration) && (declaration.parent.flags & ts.NodeFlags.Const)) {
    return { name: propertyName(binding.propertyName ?? binding.name), receiver: declaration.initializer };
  }
  return undefined;
}

function usesNativeFetch(expression, checker, writes) {
  function hasNativeSource(node, names, seen) {
    node = unwrapped(node);
    if (!node || seen.has(node)) return false;
    if (globalIdentifier(node, names, checker)) return true;
    const next = new Set(seen).add(node);
    const expectsFetch = names[0] === 'fetch';
    const browserNames = ['window', 'globalThis', 'self'];
    if (ts.isIdentifier(node)) {
      for (const { value, member } of possibleBindings(node, checker, writes)) {
        if (member === undefined && hasNativeSource(value, names, next)) return true;
        if (expectsFetch && member === 'fetch' && hasNativeSource(value, browserNames, next)) return true;
      }
      return false;
    }
    const member = expectsFetch && accessedMember(node, checker);
    return member?.name === 'fetch' && hasNativeSource(member.receiver, browserNames, next);
  }
  return hasNativeSource(expression, ['fetch'], new Set());
}

function fromUseI18n(expression, checker) {
  const node = resolveConst(expression, checker);
  if (!node || !ts.isCallExpression(node) || !ts.isIdentifier(node.expression)) return false;
  const declaration = checker.getSymbolAtLocation(node.expression)?.declarations?.[0];
  if (!declaration || !ts.isImportSpecifier(declaration) ||
      (declaration.propertyName ?? declaration.name).text !== 'useI18n') return false;
  const specifier = declaration.parent.parent.parent.moduleSpecifier;
  if (!ts.isStringLiteral(specifier) || !specifier.text.startsWith('.')) return false;
  const modulePath = path.resolve(path.dirname(node.getSourceFile().fileName), specifier.text).replace(/\.tsx?$/, '');
  return modulePath === path.join(consoleSrc, 'lib/i18n');
}

function isSameOriginBase(node, checker) {
  const origin = accessedMember(node, checker);
  if (origin?.name !== 'origin') return false;
  const location = accessedMember(origin.receiver, checker);
  return location?.name === 'location' &&
    globalIdentifier(resolveConst(location.receiver, checker), ['window', 'globalThis', 'self'], checker);
}

function staticURL(node, checker, sameOrigin, seen = new Set()) {
  node = resolveConst(node, checker);
  if (!node || seen.has(node)) return undefined;
  const literal = stringLiteral(node);
  if (literal !== undefined) return literal;
  const next = new Set(seen).add(node);
  if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.PlusToken) {
    const left = staticURL(node.left, checker, sameOrigin, next);
    const right = staticURL(node.right, checker, sameOrigin, next);
    return left === undefined || right === undefined ? undefined : left + right;
  }
  if (ts.isTemplateExpression(node)) {
    let value = node.head.text;
    for (const span of node.templateSpans) {
      const substitution = staticURL(span.expression, checker, sameOrigin, next);
      if (substitution === undefined) return undefined;
      value += substitution + span.literal.text;
    }
    return value;
  }
  if (ts.isNewExpression(node) && globalIdentifier(node.expression, ['URL', 'Request'], checker)) {
    const [url, base] = node.arguments ?? [];
    if (node.expression.text === 'Request') return staticURL(url, checker, sameOrigin, next);
    if (node.expression.text === 'URL') {
      const value = staticURL(url, checker, sameOrigin, next);
      if (value === undefined) return undefined;
      const origin = isSameOriginBase(base, checker) ? sameOrigin : staticURL(base, checker, sameOrigin, next);
      return URL.parse(value, origin)?.href;
    }
  }
  return undefined;
}

function isProvenNonManagementURL(node, checker) {
  return ['http://console.invalid', 'https://console.invalid'].every(origin => {
    const url = staticURL(node, checker, origin);
    if (!url || !/^(?:https?:)?\//i.test(url)) return false;
    const pathname = URL.parse(url, origin)?.pathname;
    if (pathname === undefined) return false;
    try {
      const decoded = path.posix.normalize(decodeURIComponent(pathname));
      return !/^\/api(?:\/|$)/i.test(decoded);
    } catch {
      return false;
    }
  });
}

function rejectingCondition(statement) {
  if (statement && ts.isIfStatement(statement) && ts.isThrowStatement(statement.thenStatement) &&
      !statement.elseStatement) return unwrapped(statement.expression);
  return undefined;
}

function guardsDownloadOrigin(statement, url, checker) {
  let condition = rejectingCondition(statement);
  if (condition && ts.isBinaryExpression(condition) &&
      condition.operatorToken.kind === ts.SyntaxKind.BarBarToken) condition = unwrapped(condition.right);
  if (!condition || !ts.isBinaryExpression(condition) ||
      condition.operatorToken.kind !== ts.SyntaxKind.ExclamationEqualsEqualsToken ||
      !isSameOriginBase(condition.right, checker)) return false;
  const origin = accessedMember(condition.left, checker);
  return origin?.name === 'origin' && constDeclaration(origin.receiver, checker) === url;
}

// Match the rejecting path guard on the very same URL binding used by fetch.
function guardsDownloadPath(statement, url, checker) {
  const condition = rejectingCondition(statement);
  if (!condition || !ts.isCallExpression(condition)) return false;
  const test = accessedMember(condition.expression, checker);
  const pattern = unwrapped(test?.receiver);
  const [normalized] = condition.arguments;
  if (!normalized || !ts.isCallExpression(normalized)) return false;
  const replace = accessedMember(normalized.expression, checker);
  const [slashes, singleSlash] = normalized.arguments;
  const decode = replace?.receiver;
  if (replace?.name !== 'replace' || slashes?.kind !== ts.SyntaxKind.RegularExpressionLiteral ||
      slashes.text !== '/\\/+/g' || stringLiteral(singleSlash) !== '/') return false;
  if (test?.name !== 'test' || pattern?.kind !== ts.SyntaxKind.RegularExpressionLiteral ||
      pattern.text !== '/^\\/api(?:\\/|$)/i' || !decode ||
      !ts.isCallExpression(decode) || !globalIdentifier(decode.expression, ['decodeURIComponent'], checker)) return false;
  const pathname = accessedMember(decode.arguments[0], checker);
  return pathname?.name === 'pathname' && constDeclaration(pathname.receiver, checker) === url;
}

function guardedProtocolDownload(file, call, argument, checker) {
  // The one Bearer-authenticated protocol download must immediately follow
  // its rejecting guard in the handler's try block.
  if (file !== 'components/AssetDownloadLink.tsx' || !ts.isAwaitExpression(call.parent)) return undefined;
  const response = call.parent.parent;
  if (!ts.isVariableDeclaration(response) || !ts.isIdentifier(response.name) ||
      response.name.text !== 'response' || constDeclaration(response.name, checker) !== response) return undefined;
  const statement = response.parent.parent;
  const block = statement.parent;
  const tryStatement = block.parent;
  if (!ts.isVariableStatement(statement) || !ts.isBlock(block) ||
      !ts.isTryStatement(tryStatement) || tryStatement.tryBlock !== block) return undefined;
  const body = tryStatement.parent;
  const handler = body.parent;
  if (!ts.isBlock(body) || !ts.isArrowFunction(handler) || handler.body !== body) return undefined;
  const binding = handler.parent;
  if (!ts.isVariableDeclaration(binding) || !ts.isIdentifier(binding.name) ||
      binding.name.text !== 'downloadPrivateAsset' || constDeclaration(binding.name, checker) !== binding) return undefined;
  const handlerBlock = binding.parent.parent.parent;
  const pane = handlerBlock.parent;
  if (!ts.isFunctionDeclaration(pane) || pane.name?.text !== 'AssetDownloadLink' ||
      pane.body !== handlerBlock || !ts.isSourceFile(pane.parent)) return undefined;
  const url = constDeclaration(argument, checker);
  const target = url?.initializer;
  if (!target || url.parent.parent.parent !== block || !ts.isNewExpression(target) ||
      !globalIdentifier(target.expression, ['URL'], checker) || target.arguments?.length !== 2 ||
      !isSameOriginBase(target.arguments[1], checker)) return undefined;
  const path = target.arguments[0];
  if (!ts.isIdentifier(path) || path.text !== 'path') return undefined;
  const bindingPath = checker.getSymbolAtLocation(path)?.valueDeclaration;
  if (!bindingPath || !ts.isBindingElement(bindingPath) || !pane.parameters.includes(bindingPath.parent.parent)) return undefined;
  const index = block.statements.indexOf(statement);
  const pathGuard = block.statements[index - 1];
  if (guardsDownloadOrigin(block.statements[index - 2], url, checker) && guardsDownloadPath(pathGuard, url, checker)) {
    return { handler, url, condition: pathGuard.expression, origin: block.statements[index - 2].expression };
  }
  return undefined;
}

function inspectConsoleSource(file, relativePath, checker, keys) {
  const issues = [];
  const writes = collectBindingWrites(file, checker);
  const exemptedHandlers = new Set();
  function visit(node) {
    if (ts.isCallExpression(node)) {
      const callee = unwrapped(node.expression);
      const firstArg = node.arguments[0];
      const translation = accessedMember(callee, checker);
      if (translation?.name === 't' && fromUseI18n(translation.receiver, checker)) {
        const key = stringLiteral(firstArg);
        if (key !== undefined && !keys.has(key)) {
          issues.push(`${location(firstArg)}: unknown translation key '${key}'`);
        }
      }
      if (usesNativeFetch(callee, checker, writes) && !isProvenNonManagementURL(firstArg, checker)) {
        const download = guardedProtocolDownload(relativePath, node, firstArg, checker);
        if (download && !exemptedHandlers.has(download.handler)) {
          exemptedHandlers.add(download.handler);
        } else {
          issues.push(`${location(node)}: raw fetch may target /api; use the generated client in src/client/sdk.gen.ts`);
        }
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
    const relativePath = path.relative(consoleSrc, file.fileName).split(path.sep).join('/');
    issues.push(...inspectConsoleSource(file, relativePath, checker, keys));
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
    import { useI18n as useTranslations } from '../lib/i18n.tsx';
    // t('commented')
    const documentation = "t('quoted')";
    const i18n = useTranslations();
    const { t: translate } = useTranslations();
    const alias = translate;
    export const render = (key: string) => {
      const t = (request: string) => request;
      return <>{t('request')}{translate('shared')}{alias(key)}{translate(
        "unknown"
      )}{i18n.t('unknownMember')}</>;
    };
    function local(useTranslations: () => { t: (request: string) => string }) {
      const { t } = useTranslations();
      return t('localRequest');
    }
  `);
  const references = inspectConsoleSource(page.file, page.relativePath, page.checker, keys);
  assert.equal(references.length, 2, references.join('\n'));
  assert.match(references[0], /unknown translation key 'unknown'/);
  assert.match(references[1], /unknown translation key 'unknownMember'/);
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
  for (const issue of issues) assert.match(issue, /raw fetch may target \/api/);

});

test('fetch follows browser aliases and destructuring while respecting local bindings', () => {
  const page = fixture(`
    const { fetch: nativeFetch } = window;
    nativeFetch('/api/v1/ready');
    const browser = window;
    browser.fetch('/api/v1/ready');
    const { fetch: alias } = browser;
    alias('/api/v1/ready');
    function local(window: { fetch: (url: string) => void }) {
      const browser = window;
      const { fetch: localFetch } = browser;
      localFetch('/api/v1/ready');
      browser.fetch('/api/v1/ready');
    }
    const sdk = { fetch(url: string) {} };
    const { fetch: sdkFetch } = sdk;
    sdkFetch('/api/v1/ready');
  `);
  const issues = inspectConsoleSource(page.file, page.relativePath, page.checker, new Set());
  assert.deepEqual(issues.map(issue => issue.split(':')[1]), ['3', '5', '7']);
});

test('fetch follows mutable global aliases until a local reassignment', () => {
  const page = fixture(`
    const sdk = { fetch(url: string) {} };
    let browser = window;
    browser.fetch('/api/v1/ready');
    if (useSDK) {
      browser = sdk;
      browser.fetch('/api/v1/ready');
    }
    browser.fetch('/api/v1/ready');
    browser = sdk;
    browser.fetch('/api/v1/ready');
    let { fetch: nativeFetch } = globalThis;
    nativeFetch('/api/v1/ready');
    nativeFetch = sdk.fetch;
    nativeFetch('/api/v1/ready');
    var alias = self;
    var { fetch: savedFetch } = alias;
    alias = sdk;
    alias.fetch('/api/v1/ready');
    savedFetch('/api/v1/ready');
    alias = window;
    alias.fetch('/api/v1/ready');
  `);
  const issues = inspectConsoleSource(page.file, page.relativePath, page.checker, new Set());
  assert.deepEqual(issues.map(issue => issue.split(':')[1]), ['4', '9', '13', '20', '22']);
});

test('fetch considers writes in the declaring function before the call', () => {
  const page = fixture(`
    function nested() {
      let browser;
      { browser = window; }
      browser.fetch('/api/v1/ready');
    }
    function conditional() {
      let browser = sdk;
      if (enabled) { browser = window; }
      browser.fetch('/api/v1/ready');
    }
    function destructured() {
      let invoke;
      ({ fetch: invoke } = globalThis);
      invoke('/api/v1/ready');
    }
    function unrelated() {
      let browser = sdk;
      { let browser; browser = window; }
      browser.fetch('/api/v1/ready');
      browser = window;
    }
    function shorthand() {
      let fetch;
      ({ fetch } = globalThis);
      fetch('/api/v1/ready');
    }
  `);
  const issues = inspectConsoleSource(page.file, page.relativePath, page.checker, new Set());
  assert.deepEqual(issues.map(issue => issue.split(':')[1]), ['5', '10', '15', '26']);
});

test('fetch resolves static templates and same-origin URL constructors', () => {
  const page = fixture(`
    const repo = 'releases';
    fetch(\`/repository/\${repo}/manifest.json\`);
    fetch(new URL('/repository/releases/manifest.json', window.location.origin));
    fetch(\`/api/v1/\${'ready'}\`);
    fetch(new URL('/api/v1/ready', window.location.origin));
    fetch(\`/repository/\${unknownPath}/manifest.json\`);
    fetch(new URL(unknownPath, window.location.origin));
    fetch(new URL('/%61pi/v1/ready', window.location.origin));
    fetch(new URL('http:/api/v1/ready', window.location.origin));
    fetch(new URL('https:/api/v1/ready', window.location.origin));
    fetch(new URL('/api', window.location.origin));
    fetch(new URL('http:/repository/releases/manifest.json', window.location.origin));
  `);
  const issues = inspectConsoleSource(page.file, page.relativePath, page.checker, new Set());
  assert.deepEqual(issues.map(issue => issue.split(':')[1]), ['5', '6', '7', '8', '9', '10', '11', '12']);
});

test('only the guarded protocol download call is exempt', () => {
  const originGuard = "if (!token || url.origin !== window.location.origin) throw new Error('invalid download origin');";
  const pathGuard = String.raw`if (/^\/api(?:\/|$)/i.test(decodeURIComponent(url.pathname).replace(/\/+/g, '/'))) throw new Error('invalid protocol path');`;
  const component = fixture(`
    function AssetDownloadLink({ path }) {
      const downloadPrivateAsset = async () => {
        try {
          const url = new URL(path, window.location.origin);
          ${originGuard}
          ${pathGuard}
          const response = await fetch(url);
          await fetch(url);
          {
            const url = new URL(path, window.location.origin);
            ${originGuard}
            ${pathGuard}
            const response = await fetch(url);
          }
        } catch {}
      };
    }
    fetch(new URL(path, window.location.origin));
  `, 'components/AssetDownloadLink.tsx');
  const calls = inspectConsoleSource(component.file, component.relativePath, component.checker, new Set());
  assert.deepEqual(calls.map(issue => issue.split(':')[1]), ['9', '14', '19']);

  for (const guard of [originGuard, pathGuard]) {
    const unguarded = fixture(component.file.text.replace(guard, ''), component.relativePath);
    const rejected = inspectConsoleSource(unguarded.file, unguarded.relativePath, unguarded.checker, new Set());
    assert.deepEqual(rejected.map(issue => issue.split(':')[1]), ['8', '9', '14', '19']);
  }
});

test('guarded sibling try blocks share a single download exemption', () => {
  const guardedTry = String.raw`
    try {
      const url = new URL(path, window.location.origin);
      if (url.origin !== window.location.origin) throw new Error('invalid origin');
      if (/^\/api(?:\/|$)/i.test(decodeURIComponent(url.pathname).replace(/\/+/g, '/'))) throw new Error('invalid path');
      const response = await fetch(url);
    } catch {}`;
  const component = fixture(`
    function AssetDownloadLink({ path }) {
      const downloadPrivateAsset = async () => {
        ${guardedTry}
        ${guardedTry}
      };
    }
  `, 'components/AssetDownloadLink.tsx');
  const issues = inspectConsoleSource(component.file, component.relativePath, component.checker, new Set());
  assert.deepEqual(issues.map(issue => issue.split(':')[1]), ['16']);
});

test('the production download guard rejects repeated slashes before /api', () => {
  const relativePath = 'components/AssetDownloadLink.tsx';
  const source = readFileSync(path.join(consoleSrc, relativePath), 'utf8');
  const { file, checker } = fixture(source, relativePath);
  const guards = [];
  function visit(node) {
    if (ts.isCallExpression(node)) {
      const guard = guardedProtocolDownload(relativePath, node, node.arguments[0], checker);
      if (guard) guards.push(guard);
    }
    ts.forEachChild(node, visit);
  }
  visit(file);
  assert.equal(guards.length, 1);
  const { condition, origin, url } = guards[0];
  const rejects = href => {
    const scope = { [url.name.text]: new URL(href), window: { location: { origin: 'https://console.invalid' } }, token: 'fixture' };
    return runInNewContext(origin.getText(), scope) || runInNewContext(condition.getText(), scope);
  };
  assert.equal(rejects('https://external.invalid/repository/releases/manifest.json'), true);
  assert.equal(rejects('https://console.invalid/%61pi/v1/auth/me'), true);
  assert.equal(rejects('https://console.invalid//api/v1/ready'), true);
  assert.equal(rejects('https://console.invalid/%2fapi/v1/ready'), true);
  assert.equal(rejects('https://console.invalid/repository/releases/manifest.json'), false);
});
