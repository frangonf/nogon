// SPDX-License-Identifier: AGPL-3.0-or-later

package extractor

import (
	"fmt"
	"strings"
	"testing"
)

func assessmentParagraphs(n int) (string, string) {
	var markup, text strings.Builder
	for i := range n {
		line := fmt.Sprintf("The field guide explains how to identify native trees by comparing their leaves and bark to the drawings in chapter %d.", i)
		fmt.Fprintf(&markup, "<p>%s</p>", strings.Replace(line, "trees", "<b>trees</b>", 1))
		fmt.Fprintln(&text, line)
	}
	return markup.String(), text.String()
}

func TestParagraphCoverage(t *testing.T) {
	markup, full := assessmentParagraphs(6)
	_, half := assessmentParagraphs(3)
	_, fragment := assessmentParagraphs(2)
	s := assessSource("<article>" + markup + "</article>")
	complete := s.assess(strings.ToUpper(strings.ReplaceAll(full, ".", " ! ")))
	if complete.retained != 6 || complete.suspicious() {
		t.Fatalf("case or punctuation changes lost paragraphs: %+v", complete)
	}
	part := s.assess(fragment)
	if part.retained != 2 || !part.suspicious() || !complete.betterThan(part) {
		t.Fatalf("expected the complete article to replace the fragment: %+v", part)
	}
	if s.assess(half).suspicious() || complete.betterThan(s.assess(half)) {
		t.Fatal("retaining exactly half is insufficient evidence to replace a result")
	}
	if s.assess(strings.Repeat("extra unrelated text ", 50)).betterThan(part) {
		t.Fatal("extra words alone must not win")
	}
}

func TestParagraphEvidenceSkipsClutterAndDuplicates(t *testing.T) {
	body, text := assessmentParagraphs(1)
	extra, _ := assessmentParagraphs(9)
	markup := "<main>" + strings.Repeat(body, 6)
	for _, tag := range []string{
		"aside", "nav", "footer", "header", "template", "figure", "dialog", "div hidden",
		"div aria-hidden=true", "div role=navigation", `div style="color: red; DISPLAY: none !important"`,
	} {
		markup += "<" + tag + ">" + extra + "</" + strings.Fields(tag)[0] + ">"
	}
	markup += "<ul><li>" + extra + "</li></ul>"
	s := assessSource(markup + "</main>")
	if got := s.assess(text); got.total != 1 || got.retained != 1 || got.suspicious() {
		t.Fatalf("hidden or repeated content counted: %+v", got)
	}
}

func TestAssessmentAbstainsOnLimitedEvidence(t *testing.T) {
	short := assessSource("<p>All systems operational.</p>")
	if short.assess("All systems operational.").suspicious() || !short.assess("  ").suspicious() {
		t.Fatal("short and empty results should be distinguished")
	}
	markup, full := assessmentParagraphs(4)
	s := assessSource(markup)
	if !s.assess("Sign in").suspicious() || !s.assess(full).betterThan(s.assess("Sign in")) {
		t.Fatal("a two-word result missed all substantial source paragraphs")
	}
	if s.assess("This longer result contains no actual text from the source article.").betterThan(s.assess("")) {
		t.Fatal("unrelated content must not replace an empty result when the source has prose")
	}
	if s.assess("Only a small number of paragraphs are available to evaluate here.").suspicious() {
		t.Fatal("four paragraphs cannot establish poor coverage")
	}
	if assessSource(strings.Repeat("<article>"+markup+"</article>", 2)).assess("First entry").suspicious() {
		t.Fatal("a feed is not a single article")
	}
}

func TestExcessRequiresOneSubstantialArticle(t *testing.T) {
	markup, full := assessmentParagraphs(5)
	padded := full + strings.Repeat("Subscribe today ", 100)
	s := assessSource("<article>" + markup + "</article>")
	if !s.assess(full).betterThan(s.assess(padded)) || s.assess(padded).betterThan(s.assess(full)) {
		t.Fatal("prefer the same coverage without the extra boilerplate")
	}
	if assessSource(markup).assess(padded).suspicious() {
		t.Fatal("cannot infer excess from paragraph length alone")
	}
}

func TestParagraphEvidenceBound(t *testing.T) {
	markup, full := assessmentParagraphs(256)
	got := assessSource(markup).assess(full)
	if got.total != 128 || got.retained != got.total || got.suspicious() {
		t.Fatalf("unexpected result on long page: %+v", got)
	}
}
