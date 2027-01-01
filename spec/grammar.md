# MOO Language Grammar Specification

## Overview

This document defines the formal grammar of the MOO programming language as implemented in ToastStunt. The grammar is presented in Extended Backus-Naur Form (EBNF).

**Source:** ToastStunt `src/parser.y` (grammar, precedence declarations, and the
hand-written lexer `yylex`) and `src/keywords.gperf`.

---

## Notation

```
::=     Definition
|       Alternative
[ ]     Optional (0 or 1)
{ }     Repetition (0 or more)
( )     Grouping
" "     Terminal (literal)
' '     Terminal (literal, alternative)
/**/    Comment
```

---

## 1. Program Structure

```ebnf
program         ::= { statement }

statement       ::= if_statement
                  | for_statement
                  | while_statement
                  | fork_statement
                  | try_statement
                  | expression ";"
                  | "break" [ identifier ] ";"
                  | "continue" [ identifier ] ";"
                  | "return" [ expression ] ";"
                  | ";"

body            ::= { statement }
```

---

## 2. Control Flow Statements

### 2.1 Conditional (if/elseif/else)

```ebnf
if_statement    ::= if_clause { elseif_clause } [ else_clause ] "endif"

if_clause       ::= "if" "(" expression ")" body
elseif_clause   ::= "elseif" "(" expression ")" body
else_clause     ::= "else" body
```

### 2.2 For Loop

```ebnf
for_statement   ::= for_clause body "endfor"

for_clause      ::= "for" identifier [ "," identifier ] "in" "(" expression ")"
                  | "for" identifier "in" "[" expression ".." expression "]"
```

**Semantics:**
- First form: iterate over the elements of a list, the values of a map, or the
  characters of a string
- Second form: iterate over an inclusive range of integers or of object numbers
- The optional second identifier belongs only to collection iteration and
  receives the list or string index, or the map key
- There is no separate loop label: `for name x in (...)` is a syntax error. The
  loop is named by its variables (Section 2.5)
- The range bounds are ordinary expressions; `^` and `$` are not legal there
  (see Section 7)

### 2.3 While Loop

```ebnf
while_statement ::= while_clause body "endwhile"

while_clause    ::= "while" [ identifier ] "(" expression ")"
```

**Semantics:**
- Optional identifier names the loop for break/continue targeting. It is also an
  ordinary variable: each test of the condition assigns the condition's value to
  it, including the false value that ends the loop

### 2.4 Fork Statement

```ebnf
fork_statement  ::= fork_clause body "endfork"

fork_clause     ::= "fork" [ identifier ] "(" expression ")"
```

**Semantics:**
- Expression is delay in seconds (int or float)
- Optional identifier receives the task ID, in the forking task and in the
  forked body
- Body executes asynchronously after delay
- Loops enclosing the fork are not visible inside its body: `break` or
  `continue` there that would target them is a compile error

### 2.5 Return/Break/Continue

**Semantics:**
- The optional identifier on `break`/`continue` names an enclosing loop. For a
  `for` loop the loop variable (and the index variable, if present) names the
  loop; a `while` loop is named by its optional identifier. Names are compared
  without regard to letter case, and the innermost loop with the name is chosen.

---

## 3. Exception Handling

### 3.1 Try Statement

```ebnf
try_statement   ::= "try" body except_clause { except_clause } "endtry"
                  | "try" body "finally" body "endtry"

except_clause   ::= "except" [ identifier ] "(" codes ")" body

codes           ::= "ANY"
                  | arg { "," arg }                               /* arg: Section 6 */
```

There is no form that combines `except` clauses with a `finally` clause:
`try ... except (...) ... finally ... endtry` is a syntax error. To get both,
nest a try/except inside a try/finally (`parser.y` try productions; conformance
`language/parser_try_except_finally.yaml`).

**Semantics:**
- `ANY` catches every error. It must stand alone: `ANY` is a keyword, not an
  expression, so `(E_INVARG, ANY)` or `@ANY` is a syntax error.
- Otherwise the codes are a non-empty argument list (Section 6): any
  expressions, with `@` splices. `except ()` is a syntax error. They are
  evaluated when the `try` statement is entered and the raised value is matched
  against the resulting list. Error literals are the usual codes, but any value
  is a valid code: `except ("E_CUSTOM")` catches `raise("E_CUSTOM")`, and
  `` `raise(1) ! 1 => 2' `` returns 2 (conformance
  `language/expression_codes_and_defaults.yaml`).
- An optional identifier receives a list describing the caught error
  (statements.md Section 9.4)
- A clause after an `ANY` clause is a compile error ("Unreachable EXCEPT
  clause").
- A `try` can have at most 255 except clauses. The compiler reports "Too many
  EXCEPT clauses (max. 255)" from the 257th clause on; a 256th clause is not
  reported, but the clause count is stored in one byte and becomes 0, and an
  error raised in the body of such a `try` panics the server (`parser.y`
  excepts production; `code_gen.cc` `generate_stmt`).
- A finally block runs on normal completion, error, `return`, `break` and
  `continue`; statements.md Section 10 gives the exceptions.

---

## 4. Expression Precedence

Expressions are listed from **lowest to highest** precedence. This is the
`%right`/`%nonassoc`/`%left` declaration block of `parser.y`:

| Level | Operator(s) | Associativity | Description |
|-------|-------------|---------------|-------------|
| 1 | `=` | Right | Assignment (including scatter assignment) |
| 2 | `? \|` | Non-associative | Ternary conditional |
| 3 | `\|\| &&` | Left | Logical OR and AND (one shared level) |
| 4 | `== != < <= > >= in` | Left | Comparison |
| 5 | `\|. &. ^.` | Left | Bitwise OR, AND, XOR (one shared level) |
| 6 | `<< >>` | Left | Bit shift |
| 7 | `+ -` | Left | Addition/Subtraction |
| 8 | `* / %` | Left | Multiplication/Division/Modulo |
| 9 | `^` | Right | Exponentiation |
| 10 | `! ~ -` | Right (prefix) | Unary (not, bitwise not, negate) |
| 11 | `. : [ ]` | Left | Postfix (property, verb, index, range) |

Consequences:
- `||` and `&&` share one left-associative level, so `a || b && c` is
  `(a || b) && c` and `1 || 0 && 0` is `0` (conformance
  `language/moocode_parsing.yaml`, `precedence_or_and_share_one_left_associative_level`).
- Bitwise operators bind tighter than comparisons: `x == y |. z` is
  `x == (y |. z)`. The three bitwise operators share one level, so
  `a |. b &. c` is `(a |. b) &. c`.
- Unary operators bind tighter than `^`: `-2 ^ 2` is `(-2) ^ 2`, which is 4.
- `^` is right-associative: `2 ^ 3 ^ 2` is `2 ^ 9`, 512.
- The ternary does not chain: `1 ? 2 | 3 ? 4 | 5` is a syntax error; write
  `1 ? 2 | (3 ? 4 | 5)`. The middle operand is delimited by `?` and `|`, so it
  can be any expression: `1 ? 0 ? 4 | 5 | 6` is 5, and `1 ? x = 2 | 3` assigns
  to `x`.
- An assignment as a right operand needs parentheses: `1 + x = 5`, `0 || x = 5`
  and `0 ? 2 | x = 3` are compile errors ("Illegal expression on left side of
  assignment.").

The catch expression and the splice prefix are not precedence levels. A catch
expression is delimited by its backquote and quote and is an atom. `@` is only
a prefix on an argument-list entry (Section 6).

---

## 5. Expression Grammar

```ebnf
expression      ::= assignment
                  | scatter_assignment
                  | conditional
                  | binary
                  | unary
                  | postfix

assignment      ::= lvalue "=" expression
lvalue          ::= indexable
                  | indexable "[" expression ".." expression "]"
indexable       ::= identifier
                  | postfix "." property_name
                  | postfix "." ":" identifier
                  | "$" identifier
                  | indexable "[" expression "]"

scatter_assignment ::= "{" arg_list "}" "=" expression        /* each entry an identifier or @identifier */
                     | "{" scatter "}" "=" expression          /* contains at least one ?target */

scatter         ::= scatter_item { "," scatter_item }
scatter_item    ::= identifier
                  | "?" identifier [ "=" expression ]
                  | "@" identifier

conditional     ::= expression "?" expression "|" expression

binary          ::= expression binary_op expression
binary_op       ::= "||" | "&&"
                  | "==" | "!=" | "<" | "<=" | ">" | ">=" | "in"
                  | "|." | "&." | "^."
                  | "<<" | ">>"
                  | "+" | "-" | "*" | "/" | "%" | "^"

unary           ::= ( "!" | "~" | "-" ) expression

postfix         ::= atom
                  | postfix "." property_name                     /* property access */
                  | postfix "." ":" identifier                    /* waif property, same as .(":name") */
                  | postfix "[" expression "]"                    /* indexing */
                  | postfix "[" expression ".." expression "]"    /* range */
                  | postfix ":" verb_name "(" arg_list ")"        /* verb call */

property_name   ::= identifier | "(" expression ")"
verb_name       ::= identifier | "(" expression ")"
```

The operator productions are disambiguated by Section 4.

**Assignment targets.** The left side of `=` must be a variable, a property
reference, or a chain of indexes on one of those. Only the last, outermost step
may be a range: `x[1][2..3] = y` compiles and `x[1..2][1] = y` does not.
Anything else is a compile error ("Illegal expression on left side of
assignment."), for example `1 = 2`, `{}[1] = 2` or `E_TYPE = 3`. Parentheses
around a target are ignored: `(x) = 5` and `({a, b}) = {1, 2}` are assignments
(`parser.y` assignment production, `code_gen.cc` `push_lvalue`).

**Scatter assignment** is an expression, like ordinary assignment; its value is
the right-hand side. It can be parenthesized and used as an operand or a loop
condition: `v = ({a, @b} = {1, 2, 3})` sets `v` to `{1, 2, 3}`, and
`while ({?x, @todo} = todo)` drains a list (conformance
`language/scatter.yaml`, `scatter_expression_*`). A brace list followed by `=`
is a scatter only when every entry is a plain identifier or `@identifier`;
otherwise it is a compile error ("Scattering assignment targets must be simple
variables."). More than one `@` target ("More than one `@' target in
scattering assignment."), more than 255 targets ("Too many targets in
scattering assignment.") and `{} = ...` ("Empty list in scattering
assignment.") are compile errors. After a `?` target, the grammar accepts only
scatter items, so `{?a, b.c} = x` is a syntax error. The default of a `?` target
is any expression, including an assignment: `{?a = b = 3} = {}`.

Because the `{...}` form with only required and rest targets is parsed as a
list expression before the `=` is seen, `0 || {a, b} = x` groups as
`(0 || {a, b}) = x` (an illegal assignment), while a target list containing a
`?` target is its own production, so `0 || {?a, b} = {2}` is
`0 || ({?a, b} = {2})` and yields `{2}`.

---

## 6. Atoms (Primary Expressions)

```ebnf
atom            ::= "(" expression ")"
                  | catch_expr
                  | literal
                  | list_literal
                  | map_literal
                  | function_call
                  | "$" identifier                                 /* #0.identifier */
                  | "$" identifier "(" arg_list ")"               /* #0:identifier(...) */
                  | "^"                                           /* first, index context only */
                  | "$"                                           /* last, index context only */
                  | identifier

catch_expr      ::= "`" expression "!" codes [ "=>" expression ] "'"

function_call   ::= identifier "(" arg_list ")"

arg_list        ::= [ arg { "," arg } ]
arg             ::= expression
                  | "@" expression

list_literal    ::= "{" arg_list "}"

map_literal     ::= "[" "]"
                  | "[" map_entry { "," map_entry } "]"
map_entry       ::= expression "->" expression
```

**Argument lists** are the only place `@` may appear. `arg_list` is shared by
list literals, builtin and verb call arguments, and except/catch codes. The
spliced operand is any expression, including an assignment: `{@ret = {1, 2}}`
sets `ret` and evaluates to `{1, 2}`. A splice is never an operand of a binary
operator: `{1/@{}}` is a syntax error (conformance
`language/parser_splice_operand.yaml`).

**No trailing commas.** A list literal, map literal, argument list, or scatter
target list cannot end with a comma: `{1, 2,}`, `{@a,}`, `["a" -> 1,]`, and
`{a, b,} = ...` are syntax errors (conformance
`language/parser_trailing_comma.yaml`).

**Map literals.** Entries are evaluated left to right; within an entry the value
is evaluated before the key. When two keys are equal the later entry wins,
including its spelling of the key: `["a" -> 1, "A" -> 2]` is `["A" -> 2]`. A
list or a map as a key raises E_TYPE.

**Dollar names.** `$` and the identifier are separate tokens, so `$ name` is
`$name`. The identifier cannot be a keyword.

**No ranges in list literals.** A list entry is an expression, not a range:
`{0..0}` is a syntax error. `{0, 1}[1..2]` is an ordinary range on a list
literal (conformance `language/parser_list_range.yaml`).

**Catch expression.** The codes follow the same rules as `except` codes
(Section 3.1), including lower-case or mixed-case `any`. The default after
`=>` is any expression, including an assignment: `` `1 / 0 ! ANY => x = 5' ``
assigns 5 to `x` and evaluates to 5.

**Builtin calls.** Builtin names are matched without regard to letter case:
`Length({1})` calls `length`. A builtin name without parentheses is an ordinary
variable. `name(args)` where `name` is not a builtin function is a
compile error in `set_verb_code()` and `eval()` ("Unknown built-in function:
name"). When the server loads a database it compiles such a call instead as
`call_function("name", @args)` and logs a warning (`parser.y`, the
`tID '(' arglist ')'` production; database.md covers loading).

---

## 7. Indexing and Ranges

`^` and `$` are legal only inside the brackets of an index or range expression,
at any depth within the bracketed expressions (`x[^ + 1..$]`). Anywhere else,
including a `for` range, they are a compile error ("Illegal context for `^'
expression." / "Illegal context for `$' expression."). Nested brackets refer to
the innermost indexed value: in `x[{2}[$]]`, `$` is 1, the length of `{2}`.

**Semantics:**
- `^` is the first index of the indexed value: `1` for a non-empty list or
  string, `0` for an empty one, and the first key of a map
- `$` is the last index: the length of a list or string, the last key of a map
- On an empty map, `m[^]` and `m[$]` raise E_RANGE
- On any other type of value they raise E_TYPE ("Type mismatch (expected string,
  list or map; got integer)")
- Ranges are inclusive on both ends
- 1-based indexing throughout

See types.md Section 5 for range bounds.

---

## 8. Literals

```ebnf
literal         ::= integer_literal
                  | float_literal
                  | string_literal
                  | object_literal
                  | error_literal

integer_literal ::= digit { digit }

float_literal   ::= digit { digit } "." { digit } [ exponent ]   /* "1." only when not followed by "." */
                  | "." digit { digit } [ exponent ]
                  | digit { digit } exponent
exponent        ::= ( "e" | "E" ) [ "+" | "-" ] digit { digit }

string_literal  ::= '"' { string_char } '"'
string_char     ::= any_char_except_quote_backslash_newline
                  | "\" any_char_except_newline

object_literal  ::= "#" [ "-" ] digit { digit }

error_literal   ::= error_name                    /* E_NONE ... E_INTRPT, any letter case */
```

**Numbers.** Literals carry no sign; `-` is the unary operator. Negation of a
numeric literal is folded into the literal at compile time. An exponent with no
digits is a compile error ("Malformed floating-point literal"), as is a float
literal outside the finite double range ("Floating-point literal out of
range"; for example `1e400`). A literal too small for a double is `0.0`
(`1e-400`).

Integer literals and the digits of object numbers are decimal and wrap modulo
2^64: `9223372036854775808` is -9223372036854775808. Leading zeros have no
effect. There is no hexadecimal form.

In `{1, 2, 3}[1...5]` the lexer reads `1`, `..`, `.5`.

**Float precision.** A float literal is compiled to the full double that
`strtod` reads from its spelling. Decompiled code (`verb_code()`) prints floats
with 15 significant digits, but the stored program keeps the exact value:
after `set_verb_code(o, "v", {"return 18.46744073709553614;"})`,
`o:v() == 18.46744073709553614` is true while `verb_code(o, "v")` shows
`return 18.4674407370955;` (conformance
`builtins/set_verb_code_float_literal_precision.yaml`).

**Strings.** A backslash makes the next character literal; there are no other
escape sequences (`"\n"` is the one-character string `"n"`). A string cannot
contain a newline: a literal that reaches the end of its source line, including
one whose line ends in a backslash, is a compile error ("Missing quote")
(`parser.y` yylex; conformance `language/parser_string_lines.yaml`).

**Objects.** `#` must be followed directly by digits, optionally after one `-`,
with no spaces; otherwise the compile error is "Malformed object number".

**After a literal error.** "Malformed floating-point literal" and "Malformed
object number" end the program text at that point: an unfinished statement adds
`syntax error` (`return 1e;` reports both), and later lines are not read.
"Missing quote" and "Floating-point literal out of range" let parsing continue.

**Booleans.** `true` and `false` are not literals or keywords. They are
predefined variables (see types.md Section 6.2) initialized to the Boolean
values, so `x = true = {}` compiles and assigns `{}` to both.

---

## 9. Lexical Elements

### 9.1 Identifiers and Keywords

```ebnf
identifier      ::= ( letter | "_" ) { letter | digit | "_" }
letter          ::= "a".."z" | "A".."Z"
digit           ::= "0".."9"
```

The lexer reads the whole identifier and then looks it up in the keyword table
(`keywords.gperf`), **ignoring letter case** (it is generated with
`gperf --ignore-case`). A match is a keyword; anything else is an identifier.

**Keywords (any letter case):**
```
if else elseif endif
for in endfor
fork endfork
return
while endwhile
try except finally endtry
ANY
break continue
E_NONE E_TYPE E_DIV E_PERM E_PROPNF E_VERBNF E_VARNF E_INVIND E_RECMOVE
E_MAXREC E_RANGE E_ARGS E_NACC E_INVARG E_QUOTA E_FLOAT E_FILE E_EXEC E_INTRPT
```

Consequences (conformance `language/keyword_case.yaml`,
`language/error_name_case.yaml`):
- `RETURN 5;`, `IF (1) ... ENDIF`, `For x In (...)` and `EXCEPT (Any)` compile.
- A keyword in any case cannot be a variable, property name, or verb name:
  `ANY = 3`, `x.IN`, and `x:ANY()` are syntax errors. `["ANY" -> 1]` is an
  ordinary string key.
- Error names match only as whole identifiers: `e_type` and `E_Type` are the
  error value `E_TYPE` and cannot be assigned, while `E_IN3ARG`, `E_TYPEx`,
  `E_TYPE3`, and `E_TYPE_` are ordinary variables.

Variable names are also case-insensitive: `Foo` and `foo` name the same
variable (`sym_table.cc` `find_name` uses `strcasecmp`).

**Predefined variables.** These names are ordinary variables that have a value
when a verb starts, and they can be assigned (`sym_table.cc` `new_builtin_names`):

```
NUM OBJ STR LIST ERR INT FLOAT MAP ANON WAIF BOOL true false
player this caller verb args argstr dobj dobjstr prepstr iobj iobjstr
```

### 9.2 Comments

```ebnf
comment         ::= "/*" { any_char } "*/"
```

MOO has only block comments, and they are whitespace between tokens:
- Comments do not nest. `/* outer /* inner */
  return 7;` is a comment followed by `return 7;`, while `/* a /* b */ c */`
  leaves `c */` as code.
- Comments may span lines and appear between any two tokens
  (`18 /* x */ / /* y */ 3` is `18 / 3`).
- The lexer reads stars in pairs while it looks for the end, so `*/` closes the
  comment only when the run of stars before the `/` has an odd length. `/**/`
  and `/* x ***/` are closed; `/***/`, `/* x **/` and `/* x ****/` are still
  open.
- `/*` and `//` inside a string literal are string text.
- There is no `//` line comment; `// one` is a syntax error.
- Newlines inside a comment are not counted, so the line numbers in later
  compile errors are too low by the number of line breaks in preceding comments.
- A comment still open at end of program is a compile error: "Line N:  End of
  program while in a comment". N is the line where the comment began. If the
  comment interrupts an unfinished statement, `syntax error` follows.

(`parser.y` yylex; conformance `language/parser_comment_contract.yaml`.)

### 9.3 Whitespace

Whitespace (C `isspace`, which includes form feed and vertical tab) is ignored
except as a token separator.

---

## 10. Operator Tokens

| Token | Name | Category |
|-------|------|----------|
| `=` | Assign | Assignment |
| `?` | Question | Ternary / optional scatter target |
| `\|` | Pipe | Ternary |
| `` ` `` | Backtick | Catch open |
| `'` | Quote | Catch close |
| `!` | Bang | Catch/Unary |
| `=>` | Arrow | Catch default |
| `@` | At | Splice/Scatter rest |
| `\|\|` | Or | Logical |
| `&&` | And | Logical |
| `\|.` | BitOr | Bitwise |
| `^.` | BitXor | Bitwise |
| `&.` | BitAnd | Bitwise |
| `==` | Equal | Comparison |
| `!=` | NotEqual | Comparison |
| `<` | Less | Comparison |
| `<=` | LessEq | Comparison |
| `>` | Greater | Comparison |
| `>=` | GreaterEq | Comparison |
| `in` | In | Comparison |
| `<<` | ShiftLeft | Shift |
| `>>` | ShiftRight | Shift |
| `+` | Plus | Additive |
| `-` | Minus | Additive/Unary |
| `*` | Star | Multiplicative |
| `/` | Slash | Multiplicative |
| `%` | Percent | Multiplicative |
| `^` | Caret | Power/First |
| `~` | Tilde | Unary |
| `.` | Dot | Property |
| `:` | Colon | Verb call |
| `[` | LBracket | Index/Range/Map |
| `]` | RBracket | Index/Range/Map |
| `..` | DotDot | Range |
| `{` | LBrace | List/Scatter |
| `}` | RBrace | List/Scatter |
| `(` | LParen | Grouping |
| `)` | RParen | Grouping |
| `,` | Comma | Separator |
| `;` | Semi | Statement end |
| `->` | MapArrow | Map entry |
| `#` | Hash | Object |
| `$` | Dollar | System/Last |

**Lexing `^`:** `^` followed by `..` is the caret token; `^` followed by any
other `.` is the `^.` XOR token. So `x[^.y]` lexes as `x[` `^.` `y` `]` (a syntax
error); write `(^).y` or `^ .y`. Likewise `|.` and `&.` are taken whenever `|`
or `&` is followed by `.` (`parser.y` yylex operator switch).

**Waif property:** `.:` is two tokens; `obj.:name` is `obj.(":name")`.

---

## 11. Semantic Notes

### 11.1 Short-Circuit Evaluation

- `||` evaluates right operand only if left is false
- `&&` evaluates right operand only if left is true

### 11.2 Catch Expression

The catch expression `` `expr ! codes => default' `` evaluates `codes`, then `expr`. If `expr` raises an error matching `codes`, the result is the value of `default`, or the error code if there is no default; `default` is evaluated only in that case. Otherwise the result is the value of `expr`. In a verb without the `d` flag, errors of the verb's own operations are not raised, so they are not caught (errors.md Section 3.0).

### 11.3 Scatter Assignment

```moo
{a, ?b = 0, @rest} = {1, 2, 3, 4};
/* a is 1, b is 2, rest is {3, 4} */
```

- Required: `a` must have a value
- Optional: `?b` takes a spare value if there is one; otherwise its default is
  evaluated, and without a default the variable is left unchanged
- Rest: `@rest` collects remaining elements

See statements.md Section 11 for binding order and errors.

### 11.4 Dollar Notation

- `$prop` is equivalent to `#0.("prop")`
- `$verb(args)` is equivalent to `#0:("verb")(args)`
- `$` in index context means "last index"

---

## 12. Compilation Limits and Diagnostics

**Depth.** Nesting is limited by the parser's stack of 10,000 entries (bison's
default `YYMAXDEPTH`). A program that needs more fails with `Line N:  memory
exhausted`. Each construct uses a few entries: 9,000 nested parentheses and 800
nested `if` statements compile, 10,100 nested parentheses and 3,000 nested `if`
statements do not. Chains of left-associative operators do not nest
(conformance `language/parser_depth_boundary.yaml` covers 256 levels).

**Literals.** There is no limit on the number of distinct literals in one
program; programs with 257 and 600 distinct string and float literals compile
and each literal keeps its value (conformance
`language/literal_count_boundary.yaml`).

**Diagnostics.** Compile errors are strings of the form `Line N:  message` (two
spaces after the colon), returned by `set_verb_code()` and as the second
element of a failed `eval()`. A failed `set_verb_code()` leaves the verb's
previous program in place. A syntax error stops compilation and is the last
message: `{"a = ;", "break;"}` reports only `Line 1:  syntax error`. Semantic
errors found while parsing do not stop it, so several can be reported in source
order, and a syntax error after them is reported too (`{"break;", "a = ;"}`
reports the `break` error and then `Line 2:  syntax error`). Messages include:

| Message | Cause |
|---------|-------|
| `syntax error` | Grammar violation |
| ``No enclosing loop for `break' statement`` | `break` outside a loop |
| ``No enclosing loop for `continue' statement`` | `continue` outside a loop |
| ``Invalid loop name in `break' statement: NAME`` | Named `break` with no such loop |
| ``Invalid loop name in `continue' statement: NAME`` | Named `continue` with no such loop |
| `Unknown built-in function: NAME` | Call of a nonexistent builtin |
| `Floating-point literal out of range` | Float literal not finite |
| `Malformed floating-point literal` | Exponent without digits |
| `Malformed object number` | `#` not followed by digits |
| `Missing quote` | String literal reaches end of line |
| `End of program while in a comment` | Unterminated `/*` |
| ``Illegal context for `^' expression.`` | `^` outside index brackets |
| ``Illegal context for `$' expression.`` | `$` outside index brackets |
| `Illegal expression on left side of assignment.` | Bad assignment target |
| `Scattering assignment targets must be simple variables.` | Non-variable scatter target |
| ``More than one `@' target in scattering assignment.`` | Two rest targets |
| `Empty list in scattering assignment.` | `{} = ...` |
| `Too many targets in scattering assignment.` | More than 255 scatter targets |
| `Unreachable EXCEPT clause` | Clause after an `ANY` clause |
| `Too many EXCEPT clauses (max. 255)` | 257 or more except clauses (Section 3.1) |
| `memory exhausted` | Nesting too deep for the parser |

(Conformance `language/parser_independent_diagnostics.yaml`,
`language/parser_comment_contract.yaml`, `language/parser_string_lines.yaml`.)
