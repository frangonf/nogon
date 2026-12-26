// SPDX-License-Identifier: AGPL-3.0-or-later

// Package defuddle provides a generic article extractor backed by the
// external defuddle-bridge binary (see the bridge/ directory). The bridge
// wraps the defuddle library and speaks a JSON protocol over stdin/stdout,
// mirroring how the ytdlp extractor delegates to the yt-dlp tool.
package defuddle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"

	"github.com/asciimoo/nogon/config"
	"github.com/asciimoo/nogon/server/extractor/internal/jobs"
	"github.com/asciimoo/nogon/server/extractor/sdk"
	"github.com/asciimoo/nogon/server/extractor/textutil"
	"github.com/asciimoo/nogon/server/sanitizer"
)

// Shorter results fall back to the next extractor.
const minWordCount = 10

// DefuddleExtractor extracts article content and metadata from any web page
// using the defuddle-bridge binary.
type DefuddleExtractor struct {
	cfg      *sdk.Config
	jobSlots jobs.Slots
}

// Compile-time assertion that the extractor satisfies the SDK contract.
var _ sdk.Extractor = (*DefuddleExtractor)(nil)

func (e *DefuddleExtractor) Name() string {
	return "Defuddle"
}

func (e *DefuddleExtractor) Description() string {
	return "Extracts the main article content from any web page using the defuddle-bridge tool, removing navigation, boilerplate, and other clutter."
}

func (e *DefuddleExtractor) Capabilities() sdk.Capabilities {
	return sdk.Capabilities{Extract: true, Preview: true}
}

func (e *DefuddleExtractor) OptionMetadata() []sdk.OptionMetadata {
	return []sdk.OptionMetadata{
		{
			Key:         "mode",
			Label:       "Extraction mode",
			Description: "Prefer Defuddle, or try Readability first and use Defuddle to recover incomplete articles.",
			Default:     "prefer",
			Effect:      "runtime",
			Schema: config.SettingSchema{
				Type:        "string",
				Control:     "select",
				Collection:  "none",
				Sensitivity: "none",
				Choices:     []string{"prefer", "auto"},
				ChoiceLabels: map[string]string{
					"prefer": "Prefer Defuddle",
					"auto":   "Automatic",
				},
			},
		},
		{
			Key:            "binary",
			Label:          "Executable",
			Description:    "Defuddle bridge executable selected in the configuration file.",
			Default:        "defuddle-bridge",
			Effect:         "runtime",
			ReadOnlyReason: "Executable selections are file managed.",
			Schema: config.SettingSchema{
				Type:        "string",
				Control:     "secret",
				Collection:  "none",
				Sensitivity: "secret",
				MinLength:   1,
				MaxLength:   4096,
			},
		},
		{
			Key:         "timeout",
			Label:       "Timeout",
			Description: "Maximum time to run the Defuddle bridge.",
			Default:     10,
			Effect:      "runtime",
			Schema: config.SettingSchema{
				Unit:        "seconds",
				Type:        "integer",
				Control:     "number",
				Collection:  "none",
				Sensitivity: "none",
				Min:         new(1),
				Max:         new(86400),
			},
		},
		{
			Key:         "max_concurrent_jobs",
			Label:       "Concurrent Defuddle jobs",
			Description: "Maximum simultaneous bridge processes. Zero allows unlimited jobs.",
			Default:     2,
			Effect:      "runtime",
			Schema: config.SettingSchema{
				Unit:        "jobs",
				Type:        "integer",
				Control:     "number",
				Collection:  "none",
				Sensitivity: "none",
				Min:         new(0),
				Max:         new(1024),
			},
		},
	}
}

// GetConfig defaults to disabled because Defuddle requires an external binary.
func (e *DefuddleExtractor) GetConfig() *sdk.Config {
	if e.cfg != nil {
		return e.cfg
	}
	cfg := &sdk.Config{Options: make(map[string]any)}
	for _, option := range e.OptionMetadata() {
		cfg.Options[option.Key] = option.Default
	}
	return cfg
}

func (e *DefuddleExtractor) SetConfig(c *sdk.Config) error {
	cfg := &sdk.Config{Enable: c.Enable, Options: make(map[string]any)}
	for _, option := range e.OptionMetadata() {
		value, ok := c.Options[option.Key]
		if !ok {
			value = option.Default
		}
		normalized, message := option.Schema.ValidateValue(value)
		if message != "" {
			return config.FieldError{Path: "extractors.defuddle.options." + option.Key, Code: "invalid_value", Message: message}
		}
		cfg.Options[option.Key] = normalized
	}
	for key := range c.Options {
		if _, ok := cfg.Options[key]; !ok {
			return fmt.Errorf("unknown option %q", key)
		}
	}
	e.cfg = cfg
	e.jobSlots = jobs.New(cfg.Options["max_concurrent_jobs"].(int))
	return nil
}

func (e *DefuddleExtractor) binary() string {
	return e.GetConfig().Options["binary"].(string)
}

func (e *DefuddleExtractor) timeout() time.Duration {
	return time.Duration(e.GetConfig().Options["timeout"].(int)) * time.Second
}

// Match reports whether this extractor should handle the given document.
// Defuddle is a generic extractor and matches every document.
func (e *DefuddleExtractor) Match(_ *sdk.Document) bool {
	return true
}

// The bridge applies this limit to the entire JSON request on stdin.
const maxBridgeInputBytes = 5 << 20

// Automatic reports whether the registry should try Readability first.
func (e *DefuddleExtractor) Automatic() bool {
	return e.cfg != nil && e.cfg.Enable && e.cfg.Options["mode"] == "auto"
}

// Oversized rejects inputs that cannot fit even before JSON encoding.
func Oversized(d *sdk.Document) bool {
	return len(d.HTML)+len(d.URL) > maxBridgeInputBytes
}

var errInputTooLarge = fmt.Errorf("defuddle-bridge input exceeds %d bytes", maxBridgeInputBytes)

// bridgeInput is the JSON payload sent to the bridge on stdin.
type bridgeInput struct {
	URL  string `json:"url"`
	HTML string `json:"html"`
}

// bridgeOutput is the JSON payload the bridge writes to stdout.
type bridgeOutput struct {
	Title       string `json:"title"`
	ContentHTML string `json:"content_html"`
	WordCount   int    `json:"word_count"`
	Language    string `json:"language"`
	Favicon     string `json:"favicon"`
	Metadata    struct {
		Author      string `json:"author"`
		Published   string `json:"published"`
		Site        string `json:"site"`
		Description string `json:"description"`
		Image       string `json:"image"`
	} `json:"metadata"`
}

// runBridge executes the defuddle-bridge binary with the page HTML on stdin
// and decodes its JSON response.
func (e *DefuddleExtractor) runBridge(ctx context.Context, d *sdk.Document) (bridgeOutput, error) {
	if Oversized(d) {
		return bridgeOutput{}, errInputTooLarge
	}

	var out bridgeOutput
	err := e.jobSlots.Run(ctx, func() error {
		// Encode only after acquiring a slot. The payload goes to stdin, so
		// escaping HTML tags would just inflate the request.
		var payload bytes.Buffer
		enc := json.NewEncoder(&payload)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(bridgeInput{URL: d.URL, HTML: d.HTML}); err != nil {
			return fmt.Errorf("defuddle-bridge input: %w", err)
		}
		if payload.Len() > maxBridgeInputBytes {
			return errInputTooLarge
		}

		ctx, cancel := context.WithTimeout(ctx, e.timeout())
		defer cancel()

		// #nosec G204 -- the binary path is admin-configured, the input
		// travels over stdin, never argv.
		cmd := exec.CommandContext(ctx, e.binary())
		cmd.Stdin = &payload
		stdout, err := cmd.Output()
		if err != nil {
			if exit, ok := errors.AsType[*exec.ExitError](err); ok && len(exit.Stderr) > 0 {
				return fmt.Errorf("defuddle-bridge failed: %w: %s", err, strings.TrimSpace(string(exit.Stderr)))
			}
			return fmt.Errorf("defuddle-bridge failed: %w", err)
		}
		if err := json.Unmarshal(stdout, &out); err != nil {
			return fmt.Errorf("defuddle-bridge output: %w", err)
		}
		if out.WordCount < minWordCount {
			return fmt.Errorf("defuddle-bridge returned only %d words", out.WordCount)
		}
		if strings.TrimSpace(out.ContentHTML) == "" {
			return errors.New("defuddle-bridge returned no content")
		}
		return nil
	})
	return out, err
}

func (e *DefuddleExtractor) Extract(d *sdk.Document) sdk.ExtractResult {
	return e.ExtractContext(context.Background(), d)
}

// ExtractContext runs the bridge and cancels it when ctx is canceled.
func (e *DefuddleExtractor) ExtractContext(ctx context.Context, d *sdk.Document) sdk.ExtractResult {
	out, err := e.runBridge(ctx, d)
	if err != nil {
		if ctx.Err() != nil {
			return sdk.AbortExtraction(ctx.Err())
		}
		return sdk.ExtractFallback(err)
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(out.ContentHTML))
	if err != nil {
		return sdk.ExtractFallback(err)
	}
	text := textutil.SelectionText(doc.Find("body"))
	if text == "" {
		return sdk.ExtractFallback(errors.New("defuddle-bridge returned no indexable text"))
	}
	if err := ctx.Err(); err != nil {
		return sdk.AbortExtraction(err)
	}

	if out.Title != "" {
		d.Title = out.Title
	}
	d.Text = text
	if out.Favicon != "" {
		d.SetFaviconURL(out.Favicon)
	}
	// Recognised preview panel keys, mirroring the readability extractor.
	if d.Metadata == nil {
		d.Metadata = make(map[string]any)
	}
	set := func(k, v string) {
		if v != "" {
			d.Metadata[k] = v
		}
	}
	set("author", out.Metadata.Author)
	set("published", out.Metadata.Published)
	set("site_name", out.Metadata.Site)
	set("description", out.Metadata.Description)
	set("image", out.Metadata.Image)
	set("language", out.Language)

	return sdk.Extracted()
}

func (e *DefuddleExtractor) Preview(d *sdk.Document) sdk.PreviewResult {
	return e.PreviewContext(context.Background(), d)
}

// PreviewContext renders the extracted content as sanitized HTML and cancels
// the bridge when ctx is canceled.
func (e *DefuddleExtractor) PreviewContext(ctx context.Context, d *sdk.Document) sdk.PreviewResult {
	out, err := e.runBridge(ctx, d)
	if err != nil {
		if ctx.Err() != nil {
			return sdk.AbortPreview(ctx.Err())
		}
		return sdk.PreviewFallback(err)
	}
	content := sanitizer.SanitizeHTML(out.ContentHTML)
	if strings.TrimSpace(content) == "" {
		return sdk.PreviewFallback(errors.New("defuddle-bridge returned no previewable content"))
	}
	return sdk.Previewed(sdk.PreviewResponse{Content: content})
}
