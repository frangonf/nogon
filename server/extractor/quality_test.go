package extractor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/asciimoo/nogon/config"
	"github.com/asciimoo/nogon/server/document"
	"github.com/asciimoo/nogon/server/extractor/extractors/defuddle"
	"github.com/asciimoo/nogon/server/extractor/textutil"
)

// These are original captures. The first two reproduce opposite failures:
// Readability prunes a community garden section, while Defuddle removes a
// newsletter that is itself the article. Set NOGON_TEST_DEFUDDLE_BRIDGE to
// the built executable's absolute path to include the real bridge locally.
type qualityCase struct {
	name string
	// Minimum number of complete article paragraphs for each standalone
	// parser. The zero value requires every paragraph.
	readability, defuddle int
}

var qualityCases = []qualityCase{
	{name: "garden", readability: 2},
	{name: "newsletter", defuddle: 1},
	{name: "reference"},
	{name: "notice"},
}

func qualityPage(t testing.TB, name string) document.Document {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "quality", name+".html"))
	if err != nil {
		t.Fatal(err)
	}
	return document.Document{URL: "https://example.org/" + name, HTML: string(raw)}
}

func qualityRegistry(t testing.TB, parser string) *Registry {
	t.Helper()
	// Isolate each parser so the next extractor cannot mask a broken bridge.
	if parser == "Readability" {
		return mustNewRegistry(&readabilityExtractor{})
	}
	binary := os.Getenv("NOGON_TEST_DEFUDDLE_BRIDGE")
	if binary == "" {
		t.Skip("set NOGON_TEST_DEFUDDLE_BRIDGE to test the built bridge")
	}
	r := mustNewRegistry(&defuddle.DefuddleExtractor{})
	options := map[string]any{"binary": binary}
	if parser == "Automatic" {
		r = NewDefaultRegistry()
		options["mode"] = "auto"
	}
	if err := r.Init(map[string]*config.Extractor{
		"defuddle": {Enable: true, Options: options},
	}); err != nil {
		t.Fatal(err)
	}
	return r
}

var qualityParsers = []string{"Readability", "Defuddle", "Automatic"}

func TestExtractionQuality(t *testing.T) {
	for _, parser := range qualityParsers {
		t.Run(parser, func(t *testing.T) {
			r := qualityRegistry(t, parser)
			for _, tc := range qualityCases {
				t.Run(tc.name, func(t *testing.T) {
					checkQuality(t, r, parser, tc)
				})
			}
		})
	}
}

func checkQuality(t *testing.T, r *Registry, parser string, tc qualityCase) {
	d := qualityPage(t, tc.name)
	source, err := goquery.NewDocumentFromReader(strings.NewReader(d.HTML))
	if err != nil {
		t.Fatal(err)
	}
	paragraphs := source.Find("article p")
	want := paragraphs.Length()
	if parser == "Readability" && tc.readability > 0 {
		want = tc.readability
	}
	if parser == "Defuddle" && tc.defuddle > 0 {
		want = tc.defuddle
	}
	if err := r.Extract(&d); err != nil {
		t.Fatal(err)
	}
	preview, err := r.Preview(&d, "")
	if err != nil {
		t.Fatal(err)
	}
	view, err := goquery.NewDocumentFromReader(strings.NewReader(preview.Content))
	if err != nil {
		t.Fatal(err)
	}
	for kind, text := range map[string]string{"index": d.Text, "preview": textutil.SelectionText(view.Find("body"))} {
		kept := 0
		paragraphs.Each(func(_ int, p *goquery.Selection) {
			if strings.Contains(text, textutil.SelectionText(p)) {
				kept++
			}
		})
		t.Logf("%s kept %d/%d paragraphs", kind, kept, paragraphs.Length())
		if want == 0 || kept < want {
			t.Errorf("%s kept %d paragraphs, want at least %d", kind, kept, want)
		}
		for _, noise := range []string{"Newsletter archive", "Manage cookie preferences", "reportTrackingEvent"} {
			if strings.Contains(text, noise) {
				t.Errorf("%s retained %q", kind, noise)
			}
		}
		if tc.name == "reference" && !strings.Contains(text, "backup.limit = 2\nbackup.directory") {
			t.Errorf("%s lost the configuration example", kind)
		}
	}
	if tc.name == "reference" && (d.Metadata["author"] != "Ana Rivero" || !strings.Contains(preview.Content, "https://example.org/status")) {
		t.Error("lost article author or absolute preview link")
	}
}

func BenchmarkExtractionQuality(b *testing.B) {
	previous := log.Logger
	log.Logger = previous.Level(zerolog.WarnLevel)
	b.Cleanup(func() { log.Logger = previous })
	for _, parser := range qualityParsers {
		for _, tc := range qualityCases {
			b.Run(parser+"/"+tc.name, func(b *testing.B) {
				r := qualityRegistry(b, parser)
				page := qualityPage(b, tc.name)
				for b.Loop() {
					d := page
					if err := r.Extract(&d); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
