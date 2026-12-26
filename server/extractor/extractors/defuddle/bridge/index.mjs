#!/usr/bin/env node
// SPDX-License-Identifier: AGPL-3.0-or-later
// defuddle-bridge: JSON-in/JSON-out wrapper around Defuddle for Nogon.
//
// Protocol: read a single JSON object {"url": "...", "html": "..."} from
// stdin and write the extraction result as one JSON object to stdout.
// Diagnostics go to stderr; any failure exits non-zero without stdout
// output. Input is always passed via stdin, never argv.

import { Defuddle } from 'defuddle/node';

const MAX_INPUT_BYTES = 5 * 1024 * 1024;

function fail(message) {
	process.stderr.write(`defuddle-bridge: ${message}\n`);
	process.exit(1);
}

function readStdin(maxBytes) {
	return new Promise((resolve, reject) => {
		const chunks = [];
		let size = 0;
		process.stdin.on('data', (chunk) => {
			size += chunk.length;
			if (size > maxBytes) {
				reject(new Error(`input exceeds maximum size of ${maxBytes} bytes`));
				process.stdin.destroy();
				return;
			}
			chunks.push(chunk);
		});
		process.stdin.on('end', () => resolve(Buffer.concat(chunks).toString('utf8')));
		process.stdin.on('error', reject);
	});
}

async function main() {
	const raw = await readStdin(MAX_INPUT_BYTES);

	let input;
	try {
		input = JSON.parse(raw);
	} catch {
		fail('stdin is not valid JSON');
	}
	if (input === null || typeof input !== 'object' || Array.isArray(input)) {
		fail('stdin must be a JSON object with "html" and optional "url" fields');
	}
	if (typeof input.html !== 'string' || input.html.length === 0) {
		fail('"html" must be a non-empty string');
	}
	if (input.url !== undefined && typeof input.url !== 'string') {
		fail('"url" must be a string when present');
	}

	// Pass the capture through Defuddle's linkedom compatibility layer.
	// Async extractors can replace saved content with live API responses.
	const result = await Defuddle(input.html, input.url || undefined, { useAsync: false });

	const payload = {
		title: result.title ?? '',
		content_html: result.content ?? '',
		word_count: result.wordCount ?? 0,
		language: result.language ?? '',
		favicon: result.favicon ?? '',
		metadata: {
			author: result.author ?? '',
			published: result.published ?? '',
			site: result.site ?? '',
			description: result.description ?? '',
			image: result.image ?? ''
		}
	};
	process.stdout.write(JSON.stringify(payload) + '\n');
}

main().catch((err) => fail(err?.stack?.split('\n')[0] || String(err)));
