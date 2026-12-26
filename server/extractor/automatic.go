// SPDX-License-Identifier: AGPL-3.0-or-later

package extractor

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"github.com/rs/zerolog/log"

	"github.com/asciimoo/nogon/server/extractor/extractors/defuddle"
	"github.com/asciimoo/nogon/server/extractor/sdk"
	"github.com/asciimoo/nogon/server/extractor/textutil"
)

// automaticChain operates only on the request's snapshot. Pair the built-ins
// at Readability's position so specialists still run first. Explicit preview
// selection uses the original chain and retains its normal fallbacks.
func automaticChain(chain []Extractor, d *sdk.Document) []Extractor {
	for i, e := range chain {
		bridge, ok := e.(*defuddle.DefuddleExtractor)
		if !ok || !bridge.Automatic() {
			continue
		}
		for j, candidate := range chain {
			if reader, ok := candidate.(*readabilityExtractor); ok && reader.GetConfig().Enable {
				if !defuddle.Oversized(d) {
					chain[j] = &automaticExtractor{reader, bridge}
				}
				return slices.Delete(chain, i, i+1)
			}
		}
	}
	return chain
}

type automaticExtractor struct {
	*readabilityExtractor
	bridge Extractor
}

func (e *automaticExtractor) Name() string { return "Automatic" }

func (e *automaticExtractor) Extract(d *sdk.Document) sdk.ExtractResult {
	return e.ExtractContext(context.Background(), d)
}

// Only the selected parser may change the document, including its favicon
// and the metadata populated by earlier enrichers.
func (e *automaticExtractor) ExtractContext(ctx context.Context, d *sdk.Document) sdk.ExtractResult {
	primary := *d
	primary.Metadata = maps.Clone(d.Metadata)
	result := e.readabilityExtractor.Extract(&primary)
	if err := ctx.Err(); err != nil {
		return sdk.AbortExtraction(err)
	}
	switch result.Decision() {
	case sdk.ExtractorFallback:
		return extractWithContext(ctx, e.bridge, d)
	case sdk.ExtractorSuccess:
	default:
		return result
	}

	source := assessSource(d.HTML)
	base := source.assess(primary.Text)
	if base.suspicious() {
		other := *d
		other.Metadata = maps.Clone(d.Metadata)
		retry := extractWithContext(ctx, e.bridge, &other)
		switch retry.Decision() {
		case sdk.ExtractorSuccess:
			if source.assess(other.Text).betterThan(base) {
				primary = other
			}
		case sdk.ExtractorFallback:
			log.Debug().Err(retry.Err()).Msg("Keeping Readability after Defuddle fallback")
		default:
			return retry
		}
	}
	if err := ctx.Err(); err != nil {
		return sdk.AbortExtraction(err)
	}
	if strings.TrimSpace(primary.Text) == "" {
		return sdk.ExtractFallback(nil)
	}
	*d = primary
	return sdk.Extracted()
}

func (e *automaticExtractor) Preview(d *sdk.Document) sdk.PreviewResult {
	return e.PreviewContext(context.Background(), d)
}

func (e *automaticExtractor) PreviewContext(ctx context.Context, d *sdk.Document) sdk.PreviewResult {
	result := e.readabilityExtractor.Preview(d)
	if err := ctx.Err(); err != nil {
		return sdk.AbortPreview(err)
	}
	switch result.Decision() {
	case sdk.ExtractorFallback:
		return previewWithContext(ctx, e.bridge, d)
	case sdk.ExtractorSuccess:
	default:
		return result
	}

	// Evaluate the actual sanitized preview. Stored text may belong to a
	// different parser or an older capture.
	source := assessSource(d.HTML)
	base := source.assess(previewText(result))
	if !base.suspicious() {
		return result
	}
	retry := previewWithContext(ctx, e.bridge, d)
	switch retry.Decision() {
	case sdk.ExtractorSuccess:
		if source.assess(previewText(retry)).betterThan(base) {
			return retry
		}
	case sdk.ExtractorFallback:
		log.Debug().Err(retry.Err()).Msg("Keeping Readability preview after Defuddle fallback")
	default:
		return retry
	}
	return result
}

func previewText(result sdk.PreviewResult) string {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(result.Response().Content))
	if err != nil {
		return ""
	}
	return textutil.SelectionText(doc.Find("body"))
}
