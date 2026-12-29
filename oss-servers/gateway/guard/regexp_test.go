// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestCancellableRegexpMatchesStandardLibrary(t *testing.T) {
	t.Parallel()
	expressions := []string{
		`a|ab`, `ab|a`, `(ab)*?a`, `(ab)*a`, `(a?)*b`, `a{1,3}?a`, `(?:a?)+?`,
		`a*`, `a*?`, `^|b`, `\b`, `\B`, `\baba\b`, `\Bba`, `ab|\A|^x`, `(?m:^a|b$)`,
		`a\z|ab`, `a$`, `a\B`, `(?s:a.*b)`, `a.*?b`, `a(?:🌱|.)+?b`, `(?i:k)`,
		`(?P<word>\p{Greek}+)`, `[\x00-\x7f]+`, `\x{fffd}`, `\Q(quoted)[text]`, `🌱b`,
		`\A[A-Z]+z`, `^literal`, `(?m:^[ab])`, `\A[A-Z]+z|ba`, `(?:\Aab|\Aba)+`,
	}
	inputs := []string{"", "a", "aba ababa abb", "\na\nb\nxa", "ab\n", "a🌱b ΔΣ kKK", "\x80a\x00b\xef\xbf\xbd", "(quoted)[text]"}
	for _, expr := range expressions {
		t.Run(expr, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			p := prepareRegexpTest(t, ctx, expr)
			for _, text := range inputs {
				assertRegexpAgreement(t, ctx, &p, text)
			}
		})
	}
}

func TestCancellableRegexpKeepsCrossRangeMatchesAndDensityLimit(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p := prepareRegexpTest(t, ctx, `🌱b`)
	assertRegexpAgreement(t, ctx, &p, strings.Repeat("a", 4095)+"🌱b")
	p = prepareRegexpTest(t, ctx, `a`)
	assertRegexpAgreement(t, ctx, &p, strings.Repeat("a", maxMaskMatches+2))
}

func TestCancellableRegexpStopsAfterAbsoluteStartMismatch(t *testing.T) {
	t.Parallel()
	for _, expr := range []string{`\A[A-Z]+z`, `^literal`} {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		budget := &cancelAfterChecks{Context: ctx, cancel: cancel, remaining: 16}
		p := prepareRegexpTest(t, ctx, expr)
		found, err := p.matches(budget, strings.Repeat("a", 512<<10))
		if found || err != nil {
			t.Errorf("pattern %q should stop after it fails at the start, got match %t and error %v", expr, found, err)
		}
	}
}

func prepareRegexpTest(t *testing.T, ctx context.Context, expr string) pattern {
	t.Helper()
	search, err := compileRegexpSearch(ctx, expr)
	if err != nil {
		t.Fatal(err)
	}
	return pattern{Rule: Rule{Pattern: expr}, re: regexp.MustCompile(expr), search: search}
}

func assertRegexpAgreement(t *testing.T, ctx context.Context, p *pattern, text string) {
	t.Helper()
	if got, err := p.matches(ctx, text); err != nil || got != p.re.MatchString(text) {
		t.Errorf("pattern %q on %q: matches = %t, error = %v", p.Pattern, text, got, err)
	}
	got, err := p.maskMatches(ctx, text)
	want := p.re.FindAllStringIndex(text, maxMaskMatches+1)
	if err != nil || !slices.EqualFunc(got, want, slices.Equal[[]int]) {
		t.Errorf("pattern %q on a %d byte input: %d matches, want %d, error = %v", p.Pattern, len(text), len(got), len(want), err)
		if len(text) <= 100 {
			t.Errorf("input %q: offsets %v, want %v", text, got, want)
		}
	}
}
