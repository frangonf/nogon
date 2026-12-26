// SPDX-License-Identifier: AGPL-3.0-or-later

package extractor

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/asciimoo/nogon/config"
	"github.com/asciimoo/nogon/server/extractor/extractors/defuddle"
	"github.com/asciimoo/nogon/server/extractor/sdk"
)

func TestAutomaticModeIsOptIn(t *testing.T) {
	f := &defuddle.DefuddleExtractor{}
	reader := &readabilityExtractor{}
	specialist := &stubExtractor{name: "Custom", capabilities: sdk.Capabilities{Extract: true}}
	r := useExtractors(t, f, specialist, reader, &basicExtractor{})
	d := qualityPage(t, "garden")
	if f.GetConfig().Enable || f.GetConfig().Options["mode"] != "prefer" {
		t.Fatal("Defuddle should default to disabled with its previous priority when enabled")
	}
	if err := r.Init(map[string]*config.Extractor{"defuddle": {Enable: true, Options: map[string]any{"mode": "always"}}}); err == nil {
		t.Fatal("invalid mode accepted")
	}
	for _, tc := range []struct {
		name                         string
		options                      map[string]any
		enabled, readability, paired bool
	}{
		{"existing configuration", nil, true, true, false},
		{"explicit prefer", map[string]any{"mode": "prefer"}, true, true, false},
		{"automatic", map[string]any{"mode": "auto"}, true, true, true},
		{"disabled Readability", map[string]any{"mode": "auto"}, true, false, false},
		{"disabled Defuddle", map[string]any{"mode": "auto"}, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := r.Init(map[string]*config.Extractor{
				"defuddle":    {Enable: tc.enabled, Options: tc.options},
				"readability": {Enable: tc.readability},
			}); err != nil {
				t.Fatal(err)
			}
			original := r.Extractors()
			chain := automaticChain(r.Extractors(), &d)
			if tc.paired {
				if len(chain) != 3 || chain[0] != specialist || chain[1].Name() != "Automatic" || chain[2].Name() != "Basic" {
					t.Fatal("specialist priority or fallback order changed")
				}
				large := &sdk.Document{HTML: strings.Repeat("x", 5<<20), URL: d.URL}
				if got := automaticChain(r.Extractors(), large); !slices.Equal(got, original[1:]) {
					t.Fatal("oversized page should go directly to the remaining extractors")
				}
				if !slices.Equal(r.Extractors(), original) {
					t.Fatal("automatic selection changed the registry")
				}
			} else if !slices.Equal(chain, original) {
				t.Fatal("unexpected automatic selection")
			}
		})
	}
}

func TestAutomaticSkipsBridgeForCompletePages(t *testing.T) {
	bridge := &stubExtractor{
		extract: func(*sdk.Document) sdk.ExtractResult {
			t.Fatal("unnecessary extraction")
			return sdk.ExtractFallback(nil)
		},
		preview: func(*sdk.Document) sdk.PreviewResult {
			t.Fatal("unnecessary preview")
			return sdk.PreviewFallback(nil)
		},
	}
	r := useExtractors(t, &automaticExtractor{&readabilityExtractor{}, bridge})
	for _, name := range []string{"notice", "reference", "newsletter"} {
		d := qualityPage(t, name)
		if err := r.Extract(&d); err != nil {
			t.Fatal(err)
		}
		d.Text = "Stale"
		if _, err := r.Preview(&d, ""); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAutomaticPreservesReadabilityOnFailedOrWorseRetry(t *testing.T) {
	for _, fail := range []bool{false, true} {
		d := qualityPage(t, "garden")
		d.Metadata = map[string]any{"source": "enricher"}
		want := qualityPage(t, "garden")
		want.Metadata = map[string]any{"source": "enricher"}
		reader := &readabilityExtractor{}
		if result := reader.Extract(&want); result.Decision() != sdk.ExtractorSuccess {
			t.Fatal(result.Err())
		}
		calls := 0
		bridge := &stubExtractor{
			extract: func(other *sdk.Document) sdk.ExtractResult {
				calls++
				other.Title = "Wrong title"
				other.Text = strings.Repeat("More unrelated content ", 100)
				other.Metadata["source"] = "changed"
				other.SetFaviconURL("https://example.org/rejected.png")
				if fail {
					return sdk.ExtractFallback(errors.New("missing bridge"))
				}
				return sdk.Extracted()
			},
			preview: func(*sdk.Document) sdk.PreviewResult {
				calls++
				if fail {
					return sdk.PreviewFallback(errors.New("missing bridge"))
				}
				return sdk.Previewed(sdk.PreviewResponse{Content: "<p>Unrelated text</p>"})
			},
		}
		e := &automaticExtractor{reader, bridge}
		if result := e.Extract(&d); result.Decision() != sdk.ExtractorSuccess || !reflect.DeepEqual(d, want) {
			t.Fatalf("lost original extraction (failure %t): %v", fail, result.Err())
		}
		view := e.Preview(&d)
		if view.Decision() != sdk.ExtractorSuccess || view.Response() != reader.Preview(&d).Response() || calls != 2 {
			t.Fatalf("lost original preview or unexpected retries (failure %t, calls %d): %v", fail, calls, view.Err())
		}
	}
}

func TestAutomaticCancellationLeavesDocumentUnchanged(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d := qualityPage(t, "garden")
	before := d
	bridge := &contextStubExtractor{
		stubExtractor: &stubExtractor{},
		extractContext: func(ctx context.Context, other *sdk.Document) sdk.ExtractResult {
			cancel()
			other.Title = "Discard"
			return sdk.AbortExtraction(ctx.Err())
		},
	}
	r := useExtractors(t, &automaticExtractor{&readabilityExtractor{}, bridge})
	if err := r.ExtractContext(ctx, &d); !errors.Is(err, context.Canceled) || !reflect.DeepEqual(d, before) {
		t.Fatalf("cancellation failed or changed the document: %v", err)
	}
}

func TestAutomaticHonorsNamedPreview(t *testing.T) {
	r := qualityRegistry(t, "Automatic")
	for _, tc := range []struct{ parser, page string }{
		{"Readability", "garden"}, {"Defuddle", "newsletter"},
	} {
		d := qualityPage(t, tc.page)
		want, err := qualityRegistry(t, tc.parser).Preview(&d, "")
		if err != nil {
			t.Fatal(err)
		}
		got, err := r.Preview(&d, tc.parser)
		if err != nil || got != want {
			t.Errorf("explicit %s preview changed: %v", tc.parser, err)
		}
	}
}
