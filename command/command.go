package command

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/preposition"
	"github.com/MongooseMoo/barn/types"
)

// ParsedCommand is the structured representation of a parsed player command
type ParsedCommand struct {
	Diagnostic *metrics.Command
	Verb       string
	Argstr     string
	Args       []string
	Words      []string
	Dobjstr    string
	Dobj       types.ObjID
	Prepstr    string
	Prep       preposition.Spec
	Iobjstr    string
	Iobj       types.ObjID
}

// NewParsedCommand creates an empty parsed command
func NewParsedCommand() *ParsedCommand {
	return &ParsedCommand{
		Dobj: types.ObjNothing,
		Prep: preposition.None,
		Iobj: types.ObjNothing,
	}
}

type prepositionAlias struct {
	prep      preposition.Spec
	remaining []string
}

// Index by first word, retaining table order for aliases with the same start.
var prepositionAliases, longestPrepositionStart = func() (map[string][]prepositionAlias, int) {
	index := make(map[string][]prepositionAlias)
	longest := 0
	for _, prep := range preposition.All() {
		for _, alias := range prep.Aliases() {
			words := strings.Fields(alias)
			if len(words) != 0 {
				longest = max(longest, len(words[0]))
				index[words[0]] = append(index[words[0]], prepositionAlias{prep, words[1:]})
			}
		}
	}
	return index, longest
}()

// A preposition word can only match if its lowercase spelling is ASCII.
// Use the same Unicode lowercase mapping as strings.ToLower for each rune.
func lowerPrepositionWord(dst []byte, word string, limit int) []byte {
	for i := 0; i < len(word); i++ {
		if len(dst) == limit {
			return nil
		}
		c := word[i]
		switch {
		case c >= 'A' && c <= 'Z':
			c += 'a' - 'A'
		case c >= utf8.RuneSelf:
			r, size := utf8.DecodeRuneInString(word[i:])
			r = unicode.ToLower(r)
			if r >= utf8.RuneSelf {
				return nil
			}
			c = byte(r)
			i += size - 1
		}
		dst = append(dst, c)
	}
	return dst
}

func firstPrepositionAliases(word string) []prepositionAlias {
	for i := 0; i < len(word); i++ {
		if i == longestPrepositionStart {
			return nil
		}
		c := word[i]
		if (c >= 'A' && c <= 'Z') || c >= utf8.RuneSelf {
			var scratch [32]byte
			return prepositionAliases[string(lowerPrepositionWord(scratch[:0], word, longestPrepositionStart))]
		}
	}
	return prepositionAliases[word]
}

// findPreposition finds a preposition in the word list
// Returns the preposition and start and end indexes; none uses indexes -1.
func findPreposition(words []string) (preposition.Spec, int, int) {
	var scratch [32]byte
	for i, word := range words {
		for _, candidate := range firstPrepositionAliases(word) {
			end := i + 1 + len(candidate.remaining)
			if end > len(words) {
				continue
			}
			match := true
			for j, aliasWord := range candidate.remaining {
				next := words[i+1+j]
				if next != aliasWord && string(lowerPrepositionWord(scratch[:0], next, len(aliasWord))) != aliasWord {
					match = false
					break
				}
			}
			if match {
				return candidate.prep, i, end
			}
		}
	}

	return preposition.None, -1, -1
}

// tokenizeCommandWords returns the decoded words and the exclusive byte end
// of the first emitted word in the original input.
func tokenizeCommandWords(input string, reserveArgs bool) ([]string, int) {
	if input == "" {
		return nil, 0
	}
	var shortCommand [9]string
	words := shortCommand[:0]
	var current strings.Builder
	start := 0
	transformed := false
	inQuotes := false
	firstWordEnd := 0
	i := 0
	for i < len(input) {
		ch := input[i]
		if !transformed && (ch == '\\' || ch == '"') {
			current.WriteString(input[start:i])
			transformed = true
		}
		if ch == '\\' {
			if i+1 < len(input) {
				current.WriteByte(input[i+1])
				i += 2
			} else {
				i++
			}
			continue
		}
		if ch == '"' {
			inQuotes = !inQuotes
			i++
			continue
		}
		if ch == ' ' && !inQuotes {
			if transformed {
				words = append(words, current.String())
				current.Reset()
				transformed = false
			} else if start < i {
				words = append(words, input[start:i])
			}
			if firstWordEnd == 0 && len(words) > 0 {
				firstWordEnd = i
			}
			i++
			start = i
			continue
		}
		if transformed {
			current.WriteByte(ch)
		}
		i++
	}
	if transformed {
		words = append(words, current.String())
	} else if start < i {
		words = append(words, input[start:i])
	}
	if firstWordEnd == 0 && len(words) > 0 {
		firstWordEnd = i
	}
	capacity := len(words)
	if reserveArgs && capacity > 0 {
		capacity += len(words) - 1
	}
	return append(make([]string, 0, capacity), words...), firstWordEnd
}

func CommandWordList(input string) []string {
	words, _ := tokenizeCommandWords(strings.TrimLeft(input, " "), false)
	return words
}

// ParseCommand parses player input into a structured command
func ParseCommand(input string) *ParsedCommand {
	input = strings.TrimLeft(input, " ")
	cmd := NewParsedCommand()
	if input == "" {
		return cmd
	}
	// Shortcut expansion affects command dispatch only. The command hook
	// receives Words just as the player typed them, without shortcut expansion.
	switch input[0] {
	case '"':
		cmd.Verb = "say"
	case ':':
		cmd.Verb = "emote"
	case ';':
		cmd.Verb = "eval"
	}

	originalWords, verbEnd := tokenizeCommandWords(input, cmd.Verb == "")
	n := len(originalWords)
	// Words and Args use disjoint regions. Cap Words at its own region so
	// appending to it cannot overwrite the arguments.
	cmd.Words = originalWords[:n:n]
	if n == 0 {
		return cmd
	}
	if cmd.Verb != "" {
		cmd.Argstr = input[1:]
		cmd.Args, _ = tokenizeCommandWords(cmd.Argstr, false)
	} else {
		cmd.Verb = originalWords[0]
		cmd.Args = append(originalWords[n:], originalWords[1:]...)
		cmd.Argstr = strings.TrimLeft(input[verbEnd:], " ")
	}

	// Find preposition in the argument words
	restWords := cmd.Args
	prep, prepStart, prepEnd := findPreposition(restWords)

	if prep == preposition.None {
		// No preposition - everything is the direct object. Build it from the
		// tokenized words (quotes stripped, whitespace normalized) so quoted
		// multiword names like `grab "red ball"` match an object named
		// "red ball", consistent with the preposition branch below and Toast.
		cmd.Dobjstr = strings.Join(restWords, " ")
	} else {
		cmd.Prep = prep
		cmd.Prepstr = strings.Join(restWords[prepStart:prepEnd], " ")

		// Words before preposition are direct object
		if prepStart > 0 {
			cmd.Dobjstr = strings.Join(restWords[:prepStart], " ")
		}

		// Words after preposition are indirect object
		if prepEnd < len(restWords) {
			cmd.Iobjstr = strings.Join(restWords[prepEnd:], " ")
		}
	}

	return cmd
}
