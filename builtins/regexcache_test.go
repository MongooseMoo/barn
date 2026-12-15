package builtins

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// coldCompileMOOPattern compiles ordinary patterns without using the cache.
func coldCompileMOOPattern(pattern string, caseSensitive, anchored bool) (*regexp.Regexp, error) {
	goPattern, _, err := translateMOOPattern(pattern, caseSensitive)
	if err != nil {
		return nil, err
	}
	pat := "(?m)" + goPattern
	if !caseSensitive {
		pat = "(?i)" + pat
	}
	if anchored {
		pat = "\\A(?:" + pat + ")"
	}
	return regexp.Compile(pat)
}

func TestCachedMOOPatternMatchesColdPath(t *testing.T) {
	patterns := []string{
		"[][$^.*+?%].*",
		"%(foo%)%(bar%)",
		"^%w+$",
		"a%db",
		"[^abc]+",
		"",
		"a|b",
	}
	subjects := []string{"", "foo", "FOO", "a$b", "adb", "[bracket]", "word here", "AbC"}

	for _, pattern := range patterns {
		for _, caseSensitive := range []bool{false, true} {
			for _, anchored := range []bool{false, true} {
				want, wantErr := coldCompileMOOPattern(pattern, caseSensitive, anchored)
				got, gotErr := cachedMOOPattern(pattern, caseSensitive, anchored)
				if (wantErr == nil) != (gotErr == nil) {
					t.Fatalf("pattern %q cs=%v anchored=%v: err mismatch cold=%v cached=%v",
						pattern, caseSensitive, anchored, wantErr, gotErr)
				}
				if wantErr != nil {
					continue
				}
				if got.String() != want.String() {
					t.Fatalf("pattern %q cs=%v anchored=%v: compiled %q, want %q",
						pattern, caseSensitive, anchored, got.String(), want.String())
				}
				for _, subject := range subjects {
					wantLoc := want.FindStringSubmatchIndex(subject)
					gotLoc := got.FindStringSubmatchIndex(subject)
					if fmt.Sprint(wantLoc) != fmt.Sprint(gotLoc) {
						t.Fatalf("pattern %q cs=%v anchored=%v subject %q: got %v, want %v",
							pattern, caseSensitive, anchored, subject, gotLoc, wantLoc)
					}
				}
			}
		}
	}
}

func TestCachedMOOPatternReusesCompiledRegexp(t *testing.T) {
	first, err := cachedMOOPattern("%(a%)[0-9]+", true, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	second, err := cachedMOOPattern("%(a%)[0-9]+", true, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if first != second {
		t.Fatalf("cache miss on repeat lookup: %p != %p", first, second)
	}
}

func TestCachedPCREPatternReusesCompiledRegexp(t *testing.T) {
	resetRegexpCacheForTest()
	first, err := cachedPCREPattern(`(?P<word>[a-z]+)`, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	second, err := cachedPCREPattern(`(?P<word>[a-z]+)`, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if first != second {
		t.Fatalf("cache miss on repeat lookup: %p != %p", first, second)
	}
	if n := regexpCacheLenForTest(); n != 1 {
		t.Fatalf("repeat lookup created %d entries, want 1", n)
	}
}

func TestCachedPCREPatternVariantsAreDistinct(t *testing.T) {
	resetRegexpCacheForTest()
	sensitive, err := cachedPCREPattern("abc", true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	insensitive, err := cachedPCREPattern("abc", false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	moo, err := cachedMOOPattern("abc", true, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if sensitive == insensitive {
		t.Fatal("case-sensitive and insensitive PCRE patterns shared an entry")
	}
	if moo == nil || regexpCacheLenForTest() != 3 {
		t.Fatalf("raw PCRE and translated MOO patterns should occupy distinct entries, got %d", regexpCacheLenForTest())
	}
	if insensitive.MatchString("ABC") != true || sensitive.MatchString("ABC") != false {
		t.Fatalf("case semantics wrong: insensitive=%v sensitive=%v",
			insensitive.MatchString("ABC"), sensitive.MatchString("ABC"))
	}
}

func TestPCREBuiltinsShareCachedPattern(t *testing.T) {
	resetRegexpCacheForTest()
	ctx := newTestExecution()
	match := admitTestBuiltin("pcre_match", ctx, []types.Value{
		types.NewStr("abc"),
		types.NewStr("abc"),
		types.NewInt(1),
	})
	if match.Error != types.E_NONE {
		t.Fatalf("pcre_match returned error: %v", match.Error)
	}
	replace := admitTestBuiltin("pcre_replace", ctx, []types.Value{
		types.NewStr("abc"),
		types.NewStr("s/abc/replaced/"),
	})
	if replace.Error != types.E_NONE {
		t.Fatalf("pcre_replace returned error: %v", replace.Error)
	}
	if n := regexpCacheLenForTest(); n != 1 {
		t.Fatalf("pcre_match and pcre_replace created %d cache entries, want 1", n)
	}
}

func TestCachedPCREPatternCachesCompileFailure(t *testing.T) {
	resetRegexpCacheForTest()
	for i := 0; i < 2; i++ {
		if _, err := cachedPCREPattern("[abc", true); err == nil {
			t.Fatalf("attempt %d: expected compile error", i)
		}
	}
	if n := regexpCacheLenForTest(); n != 1 {
		t.Fatalf("repeated invalid pattern created %d entries, want 1", n)
	}
}

func TestCachedMOOPatternVariantsAreDistinct(t *testing.T) {
	insensitive, err := cachedMOOPattern("abc", false, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	sensitive, err := cachedMOOPattern("abc", true, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	anchored, err := cachedMOOPattern("abc", true, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if insensitive.String() == sensitive.String() {
		t.Fatalf("case flag collapsed: both compiled to %q", sensitive.String())
	}
	if anchored.String() == sensitive.String() {
		t.Fatalf("anchor flag collapsed: both compiled to %q", sensitive.String())
	}
	if insensitive.MatchString("ABC") != true || sensitive.MatchString("ABC") != false {
		t.Fatalf("case semantics wrong: insensitive=%v sensitive=%v",
			insensitive.MatchString("ABC"), sensitive.MatchString("ABC"))
	}
}

func TestCachedMOOPatternCachesTranslationFailure(t *testing.T) {
	// An unterminated character class survives translation and fails Go's compiler.
	bad := "[abc"
	if _, err := coldCompileMOOPattern(bad, true, false); err == nil {
		t.Fatalf("test premise broken: %q compiles", bad)
	}
	for i := 0; i < 2; i++ {
		if _, err := cachedMOOPattern(bad, true, false); err == nil {
			t.Fatalf("attempt %d: expected error for %q", i, bad)
		}
	}
}

func TestCachedMOOPatternEvictsAtCap(t *testing.T) {
	resetRegexpCacheForTest()
	for i := 0; i < regexpCacheCap*3; i++ {
		if _, err := cachedMOOPattern("prefix"+strconv.Itoa(i), true, false); err != nil {
			t.Fatalf("unexpected error at %d: %v", i, err)
		}
		if n := regexpCacheLenForTest(); n > regexpCacheCap {
			t.Fatalf("cache grew past cap after %d inserts: %d > %d", i+1, n, regexpCacheCap)
		}
	}
	if regexpCacheLenForTest() == 0 {
		t.Fatalf("cache empty after %d inserts", regexpCacheCap*3)
	}
}

// BenchmarkMOOPatternCold vs BenchmarkMOOPatternCached quantifies the
// allocation the cache removes from the $string_utils:regexp_quote hot pattern.
func BenchmarkMOOPatternCold(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := coldCompileMOOPattern("[][$^.*+?%].*", false, true); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkMOOPatternCached(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := cachedMOOPattern("[][$^.*+?%].*", false, true); err != nil {
			b.Fatal(err)
		}
	}
}

func TestRegexpCacheConcurrentDuplicateAccounting(t *testing.T) {
	resetRegexpCacheForTest()
	t.Cleanup(resetRegexpCacheForTest)
	const pattern = "concurrent"
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if _, err := cachedPCREPattern(pattern, true); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n, size := regexpCacheLenForTest(), regexpCacheBytesForTest(); n != 1 || size != len(pattern) {
		t.Fatalf("cache entries=%d, bytes=%d", n, size)
	}
}

func TestCachedMOOPatternConcurrent(t *testing.T) {
	resetRegexpCacheForTest()
	const goroutines = 16
	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				// Mix of hot shared patterns and unique ones that force eviction.
				shared, err := cachedMOOPattern("[][$^.*+?%].*", false, i%2 == 0)
				if err != nil {
					t.Errorf("shared pattern error: %v", err)
					return
				}
				if !shared.MatchString("$foo") {
					t.Errorf("shared pattern failed to match")
					return
				}
				if _, err := cachedMOOPattern(fmt.Sprintf("u%d_%d", g, i), true, false); err != nil {
					t.Errorf("unique pattern error: %v", err)
					return
				}
			}
		}(g)
	}
	wg.Wait()
	if n := regexpCacheLenForTest(); n > regexpCacheCap {
		t.Fatalf("cache grew past cap under concurrency: %d > %d", n, regexpCacheCap)
	}
}

// One-shot long patterns (random_bytes() used as an rmatch() pattern, #2209)
// must not accumulate compiled entries up to the entry cap.
func TestRegexpCacheBoundsPatternBytes(t *testing.T) {
	resetRegexpCacheForTest()
	t.Cleanup(resetRegexpCacheForTest)
	long := strings.Repeat("x", 255)
	for i := 0; i < regexpCacheCap; i++ {
		pattern := long + strconv.Itoa(i)
		if _, _, err := cachedMOORightmostPattern(pattern, false); err != nil {
			t.Fatalf("pattern %d: %v", i, err)
		}
		if n := regexpCacheBytesForTest(); n > regexpCacheByteCap {
			t.Fatalf("cache holds %d pattern bytes after %d inserts, cap %d", n, i+1, regexpCacheByteCap)
		}
	}
	if n, most := regexpCacheLenForTest(), regexpCacheByteCap/len(long); n > most {
		t.Fatalf("cache holds %d long patterns, want at most %d", n, most)
	}

	resetRegexpCacheForTest()
	huge := strings.Repeat("y", regexpCacheByteCap+1)
	for range 2 {
		re, _, err := cachedMOORightmostPattern(huge, false)
		if err != nil || re == nil {
			t.Fatalf("pattern over the byte cap did not compile: %v", err)
		}
	}
	if n := regexpCacheLenForTest(); n != 0 {
		t.Fatalf("pattern over the byte cap was retained: %d entries", n)
	}
}
