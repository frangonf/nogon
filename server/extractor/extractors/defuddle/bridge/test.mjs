// SPDX-License-Identifier: AGPL-3.0-or-later
// Exercise the JSON protocol against the source or a built bridge.

import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { existsSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

const source = fileURLToPath(new URL('./index.mjs', import.meta.url));
const MAX_INPUT_BYTES = 5 * 1024 * 1024;

function bridgeCommand(path) {
	if (!path) return [process.execPath, source];
	if (process.platform !== 'win32') return [path];
	// Windows cannot execute the Node bundle via its shebang.
	if (existsSync(path + '.exe')) return [path + '.exe'];
	return [process.execPath, path];
}

const bridge = bridgeCommand(process.argv[2]);

function runBridge(input, [command, ...args] = bridge) {
	const result = spawnSync(command, args, {
		input,
		encoding: 'utf8',
		maxBuffer: 16 * 1024 * 1024,
	});
	if (result.error) throw result.error;
	return result;
}

const html = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>Example Article Title</title>
<meta property="og:title" content="Example Article Title">
<meta name="author" content="Author Name">
<meta property="article:published_time" content="2026-01-15T10:00:00Z">
</head>
<body>
<nav><a href="/">Home</a><a href="/skip">SkipNavLabel</a></nav>
<article>
<h1>Example Article Title</h1>
<p>This is the main article paragraph and it has enough words for the content
scoring heuristics to select the article element without any trouble at all.</p>
<p>The second paragraph continues the main article body and includes
<a href="/x">an inline link</a> for text coverage.</p>
</article>
<footer>Copyright Filler Text</footer>
</body>
</html>`;

const ok = runBridge(JSON.stringify({ url: 'https://example.com/article', html }));
assert.equal(ok.status, 0, ok.stderr);
assert.equal(ok.stderr, '');
const out = JSON.parse(ok.stdout);
assert.equal(out.title, 'Example Article Title');
assert.ok(Number.isInteger(out.word_count) && out.word_count >= 20);
assert.match(out.content_html, /main article paragraph/);
assert.match(out.content_html, /href="https:\/\/example\.com\/x"/);
assert.doesNotMatch(out.content_html, /SkipNavLabel|Copyright Filler Text/);
assert.equal(out.language, 'en');
assert.equal(out.metadata.author, 'Author Name');
assert.equal(Date.parse(out.metadata.published), Date.parse('2026-01-15T10:00:00Z'));

// C2 Wiki prefers its live API even when the capture has content. Preload
// a fetch stub in Node so a regression fails without contacting that API.
const noFetch = 'data:text/javascript,' + encodeURIComponent(
	'globalThis.fetch = () => { console.error("unexpected fetch"); process.exit(1); };'
);
const wiki = runBridge(JSON.stringify({ url: 'https://wiki.c2.com/?WikiWikiWeb', html }),
	[process.execPath, '--import', noFetch, source]);
assert.equal(wiki.status, 0, wiki.stderr);
assert.match(JSON.parse(wiki.stdout).content_html, /main article paragraph/);

function expectFailure(input, diagnostic) {
	const result = runBridge(input);
	assert.notEqual(result.status, 0);
	assert.equal(result.stdout, '');
	assert.match(result.stderr, diagnostic);
}

expectFailure('this is not json', /JSON/);
expectFailure('{}', /html/);
expectFailure('{"html":42}', /html/);
expectFailure('{"html":"page","url":false}', /url/);
// The JSON envelope counts toward the byte limit.
expectFailure(JSON.stringify({ html: 'x'.repeat(MAX_INPUT_BYTES) }), /size/);

console.log('Defuddle bridge checks passed');
