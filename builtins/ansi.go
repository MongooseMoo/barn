package builtins

import (
	"strings"

	"github.com/MongooseMoo/barn/types"
)

// Both builtins apply one substitution pass per tag in this order. A pass
// visits matches in its input, so a newly exposed tag can match a later pass.
var ansiTags = [...]struct {
	tag  string
	code string
}{
	{"[red]", "\x1b[31m"},
	{"[green]", "\x1b[32m"},
	{"[yellow]", "\x1b[33m"},
	{"[blue]", "\x1b[34m"},
	{"[purple]", "\x1b[35m"},
	{"[cyan]", "\x1b[36m"},
	{"[normal]", "\x1b[0m"},
	{"[inverse]", "\x1b[7m"},
	{"[underline]", "\x1b[4m"},
	{"[bold]", "\x1b[1m"},
	{"[bright]", "\x1b[1m"},
	{"[unbold]", "\x1b[22m"},
	{"[blink]", "\x1b[5m"},
	{"[unblink]", "\x1b[25m"},
	{"[magenta]", "\x1b[35m"},
	{"[unbright]", "\x1b[22m"},
	{"[white]", "\x1b[37m"},
	{"[gray]", "\x1b[1;30m"},
	{"[grey]", "\x1b[1;30m"},
	{"[beep]", "\a"},
	{"[black]", "\x1b[30m"},
	{"[b:black]", "\x1b[40m"},
	{"[b:red]", "\x1b[41m"},
	{"[b:green]", "\x1b[42m"},
	{"[b:yellow]", "\x1b[43m"},
	{"[b:blue]", "\x1b[44m"},
	{"[b:magenta]", "\x1b[45m"},
	{"[b:purple]", "\x1b[45m"},
	{"[b:cyan]", "\x1b[46m"},
	{"[b:white]", "\x1b[47m"},
}

// Toast's random tag selects among six entries, with purple and magenta
// contributing the same escape sequence.
var ansiRandomPalette = [...]string{"\x1b[31m", "\x1b[32m", "\x1b[33m", "\x1b[34m", "\x1b[35m", "\x1b[35m"}

func replaceANSITag(s, tag string, replacement func() string) string {
	var result strings.Builder
	written := 0
	for start := 0; start+len(tag) <= len(s); {
		offset := strings.IndexByte(s[start:], '[')
		if offset < 0 {
			break
		}
		start += offset
		end := start + len(tag)
		if end <= len(s) && equalFoldSingleByte(s[start:end], tag) {
			result.WriteString(s[written:start])
			result.WriteString(replacement())
			written = end
			start = end
		} else {
			start++
		}
	}
	if written == 0 {
		return s
	}
	result.WriteString(s[written:])
	return result.String()
}

func builtinParseAnsi(ctx *Execution, args []types.Value) types.Result {
	return processANSITags(args[0], false)
}

func builtinRemoveAnsi(ctx *Execution, args []types.Value) types.Result {
	return processANSITags(args[0], true)
}

func processANSITags(input types.Value, remove bool) types.Result {
	if input.Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}

	s := input.Str()
	if !strings.ContainsRune(s, '[') {
		return types.Ok(input)
	}
	empty := func() string { return "" }
	for _, entry := range ansiTags {
		replacement := entry.code
		if remove {
			replacement = ""
		}
		s = replaceANSITag(s, entry.tag, func() string { return replacement })
	}
	random := empty
	if !remove {
		random = func() string {
			return ansiRandomPalette[sharedRandom.int64N(int64(len(ansiRandomPalette)))]
		}
	}
	s = replaceANSITag(s, "[random]", random)
	s = replaceANSITag(s, "[null]", empty)
	if !remove {
		s = replaceANSITag(s, "[null]", empty)
	}
	return types.Ok(types.NewStr(s))
}

func ansiDescriptors() []Descriptor {
	return []Descriptor{
		function("parse_ansi", Ambient, builtinParseAnsi, 1, 1, 2),
		function("remove_ansi", Pure, builtinRemoveAnsi, 1, 1, 2),
	}
}
