package builtins

import (
	"strings"

	"github.com/MongooseMoo/barn/types"
)

// The removal fallback processes tags in this order. A pass visits matches
// in its input, so a newly exposed tag can match a later pass.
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

var ansiCodes = func() map[string]string {
	codes := make(map[string]string, len(ansiTags)+2)
	for _, entry := range ansiTags {
		codes[entry.tag] = entry.code
	}
	codes["[null]"] = ""
	codes["[random]"] = ""
	return codes
}()

func stripANSITag(s, tag string) string {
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
	start := strings.IndexByte(s, '[')
	if start < 0 {
		return types.Ok(input)
	}
	var result strings.Builder
	var folded [len("[b:magenta]")]byte
	written := 0
	removedNull := false
	for start < len(s) {
		end := strings.IndexAny(s[start+1:], "[]")
		if end < 0 {
			break
		}
		end += start + 1
		if s[end] == '[' {
			if remove {
				// Deleting an inner tag can expose a tag for a later pass.
				for _, entry := range ansiTags {
					s = stripANSITag(s, entry.tag)
				}
				return types.Ok(types.NewStr(stripANSITag(stripANSITag(s, "[random]"), "[null]")))
			}
			start = end
			continue
		}
		end++
		if end-start <= len(folded) {
			for i := 0; i < end-start; i++ {
				folded[i] = asciiLower(s[start+i])
			}
			tag := folded[:end-start]
			if code, ok := ansiCodes[string(tag)]; ok {
				if written == 0 {
					result.Grow(len(s))
				}
				result.WriteString(s[written:start])
				if !remove {
					if string(tag) == "[random]" {
						code = ansiRandomPalette[sharedRandom.int64N(int64(len(ansiRandomPalette)))]
					}
					removedNull = removedNull || string(tag) == "[null]"
					result.WriteString(code)
				}
				written = end
			}
		}
		next := strings.IndexByte(s[end:], '[')
		if next < 0 {
			break
		}
		start = end + next
	}
	if written == 0 {
		return types.Ok(input)
	}
	result.WriteString(s[written:])
	s = result.String()
	if removedNull {
		// Parse historically performs one more pass to remove exposed null tags.
		s = stripANSITag(s, "[null]")
	}
	return types.Ok(types.NewStr(s))
}

func ansiDescriptors() []Descriptor {
	return []Descriptor{
		function("parse_ansi", Ambient, builtinParseAnsi, 1, 1, 2),
		function("remove_ansi", Pure, builtinRemoveAnsi, 1, 1, 2),
	}
}
