package vm

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// The wanted values are what the Mongoose ToastStunt (1a5957f) returned for the
// same expressions.
func TestByteStringsMatchToast(t *testing.T) {
	types.SetByteStrings(true)
	t.Cleanup(func() { types.SetByteStrings(false) })

	expectMOO(t, `return {length("é"), length("café — x"), length(chr(195)), length(toliteral("é"))};`, `{2, 11, 1, 4}`)
	expectMOO(t, `e = "é"; return {e[1] == chr(195), e[2..$] == chr(169), length(reverse(e))};`, `{1, 1, 2}`)
	expectMOO(t, `n = 0; for c in ("éa") n = n + 1; endfor return n;`, `3`)
	expectMOO(t, `return {index("aé", chr(169)), rindex("éa", "a"), "a" in "éa"};`, `{3, 3, 3}`)

	// Bytes above ASCII have no case.
	expectMOO(t, `return {"É" == "é", index("xÉ", "é"), "É" in {"é"}, maphaskey(["É" -> 1], "é"), "É" == "É"};`, `{0, 0, 0, 0, 1}`)
	expectMOO(t, `return {"é" > "z", sort({"é", "z", "a"})};`, `{1, {"a", "z", "é"}}`)

	expectMOO(t, `return length(strsub("é", chr(169), "x"));`, `2`)
	expectMOO(t, `return strtr("é", chr(169), chr(170)) == chr(195) + chr(170);`, `1`)
	expectMOO(t, `return explode("aéb", "é") == {"a", chr(169) + "b"};`, `1`)

	// Patterns match bytes, and positions count them.
	expectMOO(t, `return {match("é", "^.$"), match("é", "^..$")[1..2], pcre_match("é", "^.$")};`, `{{}, {1, 2}, {}}`)
	expectMOO(t, `return pcre_match("xé!", "!")[1]["0"]["position"];`, `{4, 4}`)
	expectMOO(t, `return {match("éa", "a")[1..2], rmatch("éaé", "a")[1..2], substitute("%1", match("éa", "%(a%)"))};`, `{{3, 3}, {3, 3}, "a"}`)
	expectMOO(t, `s = "é=x"; s[3] = "+"; s[1..2] = "e"; return s;`, `"e+x"`)
	expectMOO(t, `return pcre_match("1,000 kg/m³", "(kg/m³|kg/m3)", 1)[1]["1"];`, `["match" -> "kg/m³", "position" -> {7, 12}]`)
	expectMOO(t, `return pcre_match("1,000 kg/m³", "kg/m(³|3)")[1]["1"];`, `["match" -> "³", "position" -> {11, 12}]`)
	expectMOO(t, `return {pcre_match("é", "\\w"), pcre_match("É", "é", 0)};`, `{{}, {}}`)
	expectMOO(t, `return {pcre_replace("1,000 kg/m³", "s/m³/X/"), pcre_replace("Möbius_strip", "s/_/ /g"), pcre_replace("aéb", "s/[^a-z]/-/g")};`, `{"1,000 kg/X", "Möbius strip", "a--b"}`)
	expectMOO(t, `return {url_encode("Möbius_strip"), url_decode("M%C3%B6bius") == "Möbius", length(url_decode("M%C3%B6bius"))};`, `{"M%C3%B6bius_strip", 1, 7}`)
	expectMOO(t, `return {encode_binary("é"), encode_base64("é"), length(decode_base64("w6k="))};`, `{"~C3~A9", "w6k=", 6}`)
	expectMOO(t, `return {strtr("Möbius_strip", "MB", "mb"), upcase("éa"), downcase("ÉA")};`, `{"Möbius_strip", "éA", "Éa"}`)
	expectMOO(t, `return pcre_replace("1,000 kg/m³", "s/(?:deg)?\\s*(?:\\+\\s?\\/\\s?-|±)\\s*\\d+(?:\\.\\d+)?/ /gi");`, `"1,000 kg/m³"`)
}

func TestDecodeBinaryKeepsBytesAboveASCII(t *testing.T) {
	// Stock ToastStunt gives numbers, Mongoose's gives text.
	expectMOO(t, `return decode_binary("Reykjav~C3~ADk");`, `{"Reykjav", 195, 173, "k"}`)
	types.SetByteStrings(true)
	t.Cleanup(func() { types.SetByteStrings(false) })
	expectMOO(t, `return decode_binary("Reykjav~C3~ADk");`, `{"Reykjavík"}`)
	expectMOO(t, `return decode_binary("~C3~AD", 1);`, `{195, 173}`)
	expectMOO(t, `r = decode_binary("~7F~FF~FE"); return {r[1..2], r[3] == chr(254)};`, `{{127, 255}, 1}`)
}
