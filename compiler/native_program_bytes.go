package compiler

import (
	"fmt"
	"strings"

	"github.com/MongooseMoo/barn/parser"
)

// CurrentLanguageVersion is the language version set_verb_code compiles in
// (Toast's current_db_version).
const CurrentLanguageVersion = 17

// Sizes of Toast's structures on a 64-bit build (src/include/program.h).
const (
	nativeProgramSize   = 104 // sizeof(Program)
	nativeBytecodesSize = 24  // sizeof(Bytecodes), one per fork vector
	nativePointerSize   = 8   // one per variable name
)

// NativeProgramBytes is the size Toast's program_bytes (src/program.cc) gives
// the program it compiles from source in languageVersion.
func NativeProgramBytes(source []string, languageVersion int) (int, error) {
	program, err := parser.NewParser(strings.Join(source, "\n")).ParseProgram()
	if err != nil {
		return 0, fmt.Errorf("parse source: %w", err)
	}
	layout, err := NativeLayout(program, nil, languageVersion)
	if err != nil {
		return 0, err
	}
	size := nativeProgramSize + layout.LiteralBytes + nativeBytecodesSize*(len(layout.Vectors)-1)
	for i := range layout.Vectors {
		size += layout.Vectors[i].Size
	}
	for _, name := range layout.VariableNames {
		size += nativePointerSize + len(name) + 1
	}
	return size, nil
}
