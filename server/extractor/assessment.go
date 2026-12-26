// SPDX-License-Identifier: AGPL-3.0-or-later

package extractor

import (
	"hash/maphash"
	"regexp"
	"strings"
	"unicode"

	"github.com/PuerkitoBio/goquery"

	"github.com/asciimoo/nogon/server/extractor/textutil"
)

// Only judge coverage when the source has enough independent prose.
// Cap the sample so a book cannot grow the lookup tables without bound.
const (
	minParagraphs     = 5
	minParagraphWords = 20
	maxParagraphs     = 128
)

// Fingerprint both ends of a paragraph. This tolerates edits in the middle,
// such as removed footnotes, without counting a shared introduction as a match.
type (
	wordRun   [8]uint64
	paragraph struct{ first, last wordRun }
)

type sourceEvidence struct {
	paragraphs   map[paragraph]struct{}
	articleWords int
}

type assessment struct {
	words, total, retained int
	excess                 bool
}

var (
	wordSeed    = maphash.MakeSeed()
	hiddenStyle = regexp.MustCompile(`(?i)(^|;)\s*(display\s*:\s*none|visibility\s*:\s*hidden)\s*(!important\s*)?(;|$)`)
)

// scanRuns visits consecutive eight-word windows once, ignoring case and punctuation.
func scanRuns(text string, visit func(int, wordRun)) int {
	var run wordRun
	n := 0
	for word := range strings.FieldsFuncSeq(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	}) {
		n++
		if visit != nil {
			copy(run[:], run[1:])
			run[len(run)-1] = maphash.String(wordSeed, strings.ToLower(word))
			if n >= len(run) {
				visit(n, run)
			}
		}
	}
	return n
}

// assessSource is called only for pages within the bridge input limit.
func assessSource(markup string) sourceEvidence {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(markup))
	if err != nil {
		return sourceEvidence{}
	}
	doc.Find("nav, aside, footer, header, form, button, script, style, noscript, template, dialog, [role=dialog], [hidden], [aria-hidden=true], [role=navigation]").Remove()
	for _, el := range doc.Find("[style]").EachIter() {
		if hiddenStyle.MatchString(el.AttrOr("style", "")) {
			el.Remove()
		}
	}

	root := doc.Find("article")
	article := root.Length() == 1
	if root.Length() > 1 {
		// Feeds and related stories don't form one unambiguous article.
		return sourceEvidence{}
	}
	if !article {
		root = doc.Find("main, [role=main]").First()
		if root.Length() == 0 {
			root = doc.Find("body")
		}
	}
	s := sourceEvidence{paragraphs: make(map[paragraph]struct{})}
	// Captions and related-story lists can easily outnumber the body text.
	for _, p := range root.Find("p").Not("li p, figure p").EachIter() {
		var sample paragraph
		count := scanRuns(textutil.SelectionText(p), func(n int, run wordRun) {
			if n == len(run) {
				sample.first = run
			}
			sample.last = run
		})
		if count >= minParagraphWords {
			s.paragraphs[sample] = struct{}{}
			if len(s.paragraphs) == maxParagraphs {
				break
			}
		}
	}
	if article && len(s.paragraphs) >= minParagraphs {
		// Include lists, headings and code in the allowance for legitimate text.
		s.articleWords = scanRuns(textutil.SelectionText(root), nil)
	}
	return s
}

func (s sourceEvidence) assess(text string) assessment {
	a := assessment{total: len(s.paragraphs)}
	if a.total == 0 {
		a.words = scanRuns(text, nil)
		return a
	}
	seen := make(map[wordRun]bool, 2*a.total)
	for p := range s.paragraphs {
		seen[p.first], seen[p.last] = false, false
	}
	a.words = scanRuns(text, func(_ int, run wordRun) {
		if _, ok := seen[run]; ok {
			seen[run] = true
		}
	})
	for p := range s.paragraphs {
		if seen[p.first] && seen[p.last] {
			a.retained++
		}
	}
	a.excess = s.articleWords > 0 && a.words > 2*s.articleWords
	return a
}

// Short notes are legitimate. Retry a nonempty result only when there
// is evidence of missing prose or substantial content outside the article.
func (a assessment) suspicious() bool {
	return a.words == 0 || a.excess ||
		a.total > 0 && a.words < 10 ||
		a.total >= minParagraphs && 2*a.retained < a.total
}

// Prefer the primary unless the challenger addresses the reason for retrying.
func (a assessment) betterThan(other assessment) bool {
	if !other.suspicious() || a.suspicious() {
		return false
	}
	return (other.words == 0 && other.total == 0) || a.retained > other.retained ||
		other.excess && a.retained == other.retained
}
