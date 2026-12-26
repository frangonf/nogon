# defuddle-bridge

Nogon runs [Defuddle](https://github.com/kepano/defuddle) in a separate
process. The bridge extracts content from the saved HTML with Defuddle's
network-backed extractors disabled.

## Protocol

Send a single JSON object to stdin. The entire UTF-8 encoded object, including
the URL and JSON escaping, must fit in 5 MiB. The bridge reads page content
from stdin to keep it out of process listings.

```json
{"url": "https://example.com/article", "html": "<!doctype html>..."}
```

The `html` field must be a non-empty string. The optional `url` lets Defuddle
resolve relative links and select a site-specific extractor.

On success the bridge writes one JSON object to stdout and exits with code 0.

```json
{
  "title": "…",
  "content_html": "<p>Extracted article content</p>",
  "word_count": 3,
  "language": "en",
  "favicon": "https://example.com/favicon.ico",
  "metadata": {
    "author": "…",
    "published": "…",
    "site": "…",
    "description": "…",
    "image": "…"
  }
}
```

Treat `content_html` as **unsanitized HTML**. The Go extractor derives plain
text for indexing and sanitizes the HTML before rendering a preview.

On failure the bridge writes a diagnostic to stderr, leaves stdout empty and
exits with a non-zero status.

## Build and test

Run these commands from this directory with Node.js 20.19 or later.

```bash
npm ci
npm test
npm run build
npm test -- ./dist/defuddle-bridge
```

With [Bun](https://bun.sh) installed, the build produces a standalone
executable. On Windows, use Bun and point Nogon to `dist/defuddle-bridge.exe`.
On Linux and macOS, the esbuild fallback produces a script that requires
Node.js 20.19 or later at runtime.

When upgrading a standalone installation, update Nogon before replacing an
older bridge. Older versions of the extractor expect the bridge to return
plain text as well as HTML.

The tests cover extraction, metadata and invalid input. They also run the
source with a mocked `fetch` to check that extraction stays offline.
