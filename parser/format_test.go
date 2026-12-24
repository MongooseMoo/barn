package parser_test

import (
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/ir"
	"github.com/MongooseMoo/barn/parser"
)

func TestFormatMOOPreservesSemanticIRAcrossParserCorpus(t *testing.T) {
	sources := []string{
		"x = 1; return x;",
		"; return;",
		"return -(2 ^ 3) + 4 * 5;",
		"return a ? b | (c ? d | e);",
		"return {1, @{2, 3}, {4, 5, 6}[1..3]};",
		"return [\"key\" -> value, 2 -> other];",
		"object.name = object.(property);",
		"return (0).(0);",
		"return (1).name; (1).name = 2;",
		"return (-1)[1];",
		"return (-1).name; (-1).name = 2;",
		"return {@(0 % 0)};",
		"return {@{1}[1]};",
		"return {@(1 + 2)};",
		"return {@(0 ? 1 | 2)};",
		"items[^] = value; items[2..$] = replacement;",
		"{required, ?missing, ?optional = 2, @rest} = values;",
		"if (a) return 1; elseif (b) return 2; else return 3; endif",
		"while named (condition) continue named; endwhile",
		"for value, key in (collection) break value; endfor",
		"for number in [start..finish] continue number; endfor",
		"try try value = risky(); except detail (E_TYPE, E_DIV) return detail; endtry finally cleanup(); endtry",
		"fork task_id (delay) notify(player, \"done\"); endfork",
		"return `value / divisor ! E_DIV => 0';",
		"try risky(); except detail (\"E_CUSTOM\", code, @more, E_DIV) return detail; except (E_TYPE) endtry",
		"return `risky() ! 1, @codes => result = 5';",
		"return `risky() ! E_DIV => a ? b | c';",
		"x = {@ret = {1, 2}}; f(@ret = {3}, @(a ? b | c));",
		"x = true = {}; return {true, false};",
		"return object:(verb_name)(arg, @args);",
	}

	for _, source := range sources {
		t.Run(source, func(t *testing.T) { assertCanonicalRoundTrip(t, source) })
	}
}

func TestFormatMOOPreservesMOOStringLiteralBytes(t *testing.T) {
	values := []string{
		"column1\tcolumn2",
		"line1\nline2",
		"carriage\rreturn",
		"high\x80byte",
		`embedded "quote"`,
		`embedded \backslash`,
	}

	for _, value := range values {
		t.Run(strconv.Quote(value), func(t *testing.T) {
			source := "return " + mooStringLiteral(value) + ";"
			if strings.Contains(value, "\n") {
				if _, err := parser.NewParser(source).ParseProgram(); err == nil {
					t.Fatal("source string containing a newline compiled")
				}
				return
			}
			assertCanonicalRoundTrip(t, source)

			program, err := parser.NewParser(source).ParseProgram()
			if err != nil {
				t.Fatalf("ParseProgram() error = %v", err)
			}
			if got := strings.Join(parser.FormatMOO(program), "\n"); got != source {
				t.Fatalf("FormatMOO() = %q, want byte-preserving output %q", got, source)
			}
		})
	}
}

func TestFormatMOOPreservesNestedElseIfStructure(t *testing.T) {
	for _, tc := range []struct{ name, source string }{
		{"nested if", "if (ready) return 1; else if (waiting) return 2; endif endif"},
		{"mixed arms", "if (ready) return 1; elseif (done) return 2; else if (waiting) return 3; elseif (again) return 4; else return 5; endif endif"},
	} {
		t.Run(tc.name, func(t *testing.T) { assertCanonicalRoundTrip(t, tc.source) })
	}
}

func TestFormatMOOToastDecompileForms(t *testing.T) {
	tests := []struct {
		name       string
		source     string
		fullyParen bool
		want       []string
	}{
		{"elseif", "if (1) elseif (2) else endif", false, []string{"if (1)", "elseif (2)", "endif"}},
		{"fixed float", "return 1.5e10;", false, []string{"return 15000000000.0;"}},
		{"precedence", "return 1 + 2 * 3;", true, []string{"return 1 + (2 * 3);"}},
		{"logical", "return 1 == 2 && 3 || 4;", true, []string{"return ((1 == 2) && 3) || 4;"}},
		{"unary", "return !1 + 2;", true, []string{"return (!1) + 2;"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			program, err := parser.NewParser(tt.source).ParseProgram()
			if err != nil {
				t.Fatalf("ParseProgram() error = %v", err)
			}
			got := parser.FormatMOO(program)
			if tt.fullyParen {
				got = parser.FormatMOOFullyParenthesized(program)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("formatted = %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestFormatMOOPrintsConstantNamesAndBuiltinsAsToast(t *testing.T) {
	// Toast src/unparse.cc unparse_name_expr and ok_identifier (issue #2413).
	for _, tc := range []struct{ source, want string }{
		{`return #0.("a");`, `return $a;`},
		{`return #0:("a")();`, `return $a();`},
		{`#0.("a") = 1;`, `$a = 1;`},
		{`#0.("a")[1] = 1;`, `$a[1] = 1;`},
		{`return #1.("a");`, `return #1.a;`},
		{`return #1:("a")(2);`, `return #1:a(2);`},
		{`#1.("a") = 1;`, `#1.a = 1;`},
		{`return (1).("a");`, `return 1 .a;`},
		{`return this.("A_b");`, `return this.A_b;`},
		{`return this.("INT");`, `return this.INT;`},
		{`return #0.("a b");`, `return #0.("a b");`},
		{`return #0.("1a");`, `return #0.("1a");`},
		{`return #0.("");`, `return #0.("");`},
		{`return #0.("for");`, `return #0.("for");`},
		{`return #0.("e_type");`, `return #0.("e_type");`},
		{`return #0:("For")();`, `return #0:("For")();`},
		{`return #0.(a);`, `return #0.(a);`},
		{`return #0.("a" + "b");`, `return #0.("a" + "b");`},
		{`x = Length(1);`, `x = length(1);`},
		{`Pass(1);`, `pass(1);`},
	} {
		t.Run(tc.source, func(t *testing.T) {
			program, err := parser.NewParser(tc.source).ParseProgram()
			if err != nil {
				t.Fatal(err)
			}
			for _, got := range [][]string{parser.FormatMOO(program), parser.FormatMOOFullyParenthesized(program)} {
				if strings.Join(got, "\n") != tc.want {
					t.Errorf("formatted = %q, want %q", got, tc.want)
				}
			}
			assertDirectProgramFormatRoundTrip(t, program)
		})
	}
}

func mooStringLiteral(value string) string {
	var literal strings.Builder
	literal.WriteByte('"')
	for i := 0; i < len(value); i++ {
		if value[i] == '"' || value[i] == '\\' {
			literal.WriteByte('\\')
		}
		literal.WriteByte(value[i])
	}
	literal.WriteByte('"')
	return literal.String()
}

func TestFormatMOOPreservesCanonicalBitwiseAndSpelling(t *testing.T) {
	program, err := parser.NewParser("1 &. 2;").ParseProgram()
	if err != nil {
		t.Fatalf("ParseProgram() error = %v", err)
	}
	if got, want := strings.Join(parser.FormatMOO(program), "\n"), "1 &. 2;"; got != want {
		t.Fatalf("FormatMOO() = %q, want %q", got, want)
	}
}

func TestFormatMOOPreservesCanonicalBitwiseOrSpelling(t *testing.T) {
	program, err := parser.NewParser("1 |. 2;").ParseProgram()
	if err != nil {
		t.Fatalf("ParseProgram() error = %v", err)
	}
	if got, want := strings.Join(parser.FormatMOO(program), "\n"), "1 |. 2;"; got != want {
		t.Fatalf("FormatMOO() = %q, want %q", got, want)
	}
}

func TestFormatMOOPreservesCanonicalBitwiseXorSpelling(t *testing.T) {
	program, err := parser.NewParser("1 ^. 2;").ParseProgram()
	if err != nil {
		t.Fatalf("ParseProgram() error = %v", err)
	}
	if got, want := strings.Join(parser.FormatMOO(program), "\n"), "1 ^. 2;"; got != want {
		t.Fatalf("FormatMOO() = %q, want %q", got, want)
	}
}

func TestFormatMOOCanonicalizesTypeConstantVariableSpellings(t *testing.T) {
	program, err := parser.NewParser("waif = 1; anon = 2; return {waif, anon};").ParseProgram()
	if err != nil {
		t.Fatalf("ParseProgram() error = %v", err)
	}
	if got, want := strings.Join(parser.FormatMOO(program), "\n"), "WAIF = 1;\nANON = 2;\nreturn {WAIF, ANON};"; got != want {
		t.Fatalf("FormatMOO() = %q, want %q", got, want)
	}
}

func TestFormatMOOCanonicalizesVariableSpellingsAcrossBindings(t *testing.T) {
	source := `foo = 42;
{ArGs, ?opt = OPT, @ReST} = {3};
for int, DOBj in ([0 -> 5])
  continue INT;
endfor
for str in [1..1]
  break STR;
endfor
while LoOp (0)
  continue loop;
endwhile
try
  foo = FOO;
except MiXeD (E_TYPE)
  mixed;
endtry
fork JoB (60)
  job;
endfork
return TRUE ? PLAYER.FOO:Bar(FOO, opt) | PLAYER;`
	want := `foo = 42;
{args, ?OPT = OPT, @ReST} = {3};
for INT, dobj in ([0 -> 5])
  continue INT;
endfor
for STR in [1..1]
  break STR;
endfor
while loop (0)
  continue loop;
endwhile
try
  foo = foo;
except mixed (E_TYPE)
  mixed;
endtry
fork job (60)
  job;
endfork
return true ? player.FOO:Bar(foo, OPT) | player;`
	program, err := parser.NewParser(source).ParseProgram()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(parser.FormatMOO(program), "\n"); got != want {
		t.Fatalf("formatted:\n%s\nwant:\n%s", got, want)
	}
	assertDirectProgramFormatRoundTrip(t, program)
}

func assertCanonicalRoundTrip(t *testing.T, source string) {
	t.Helper()
	original, err := parser.NewParser(source).ParseProgram()
	if err != nil {
		t.Fatalf("initial parse error = %v\nsource:\n%s", err, source)
	}
	assertDirectProgramFormatRoundTrip(t, original)
}

var positionType = reflect.TypeOf(ir.Position{})

func withoutPositions(value reflect.Value) reflect.Value {
	return normalizeFormatIR(value, false)
}

func normalizeFormatIR(value reflect.Value, desugarElseIf bool) reflect.Value {
	if !value.IsValid() {
		return value
	}
	if value.Type() == positionType {
		return reflect.Zero(positionType)
	}
	switch value.Kind() {
	case reflect.Interface:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		copy := reflect.New(value.Type()).Elem()
		copy.Set(normalizeFormatIR(value.Elem(), desugarElseIf).Convert(value.Elem().Type()))
		return copy
	case reflect.Pointer:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		copy := reflect.New(value.Type().Elem())
		copy.Elem().Set(normalizeFormatIR(value.Elem(), desugarElseIf))
		return copy
	case reflect.Struct:
		copy := reflect.New(value.Type()).Elem()
		for i := 0; i < value.NumField(); i++ {
			copy.Field(i).Set(normalizeFormatIR(value.Field(i), desugarElseIf))
		}
		// Variable identity is case-insensitive in all IR binding positions.
		fold := func(fields ...string) {
			for _, field := range fields {
				name := copy.FieldByName(field)
				name.SetString(strings.ToUpper(name.String()))
			}
		}
		// A constant identifier names the same property or verb as a static name.
		static := func(nameField, exprField string) {
			expr := copy.FieldByName(exprField)
			if literal, ok := expr.Interface().(*ir.LiteralExpr); ok && literal.Kind == ir.LiteralString && parser.IsIdentifier(literal.StringValue) {
				copy.FieldByName(nameField).SetString(literal.StringValue)
				expr.SetZero()
			}
		}
		switch value.Interface().(type) {
		case ir.PropertyExpr:
			static("Property", "PropertyExpr")
		case ir.PropertyTarget:
			static("Name", "NameExpr")
		case ir.VerbCallExpr:
			static("Verb", "VerbExpr")
		case ir.BuiltinCallExpr:
			fold("Name")
		case ir.IdentifierExpr, ir.VariableTarget, ir.RequiredBinding, ir.OptionalBinding, ir.RestBinding:
			fold("Name")
		case ir.WhileStmt, ir.BreakStmt, ir.ContinueStmt:
			fold("Label")
		case ir.CollectionLoopStmt:
			fold("Value", "Index", "Label")
		case ir.RangeLoopStmt:
			fold("Value", "Label")
		case ir.ExceptionHandler:
			fold("Variable")
		case ir.ForkStmt:
			fold("VarName")
		case ir.IfStmt:
			if desugarElseIf {
				statement := copy.Addr().Interface().(*ir.IfStmt)
				for index := len(statement.ElseIf) - 1; index >= 0; index-- {
					arm := statement.ElseIf[index]
					arm.Else = statement.Else
					statement.Else = []ir.Stmt{arm}
				}
				statement.ElseIf = nil
			}
		}
		return copy
	case reflect.Slice:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		copy := reflect.MakeSlice(value.Type(), value.Len(), value.Len())
		for i := 0; i < value.Len(); i++ {
			copy.Index(i).Set(normalizeFormatIR(value.Index(i), desugarElseIf))
		}
		return copy
	default:
		return value
	}
}
