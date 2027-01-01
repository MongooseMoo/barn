# MOO Object Model Specification

## Overview

MOO is an object-oriented language with prototype-based inheritance. Objects contain properties (data) and verbs (code).

Names such as `$nothing`, `$room` and `$waif` in this document are ordinary
properties of `#0` that a database usually defines. The server does not
define them. `$name` means `#0.name`.

---

## 1. Object Structure

### 1.1 Object Components

| Component | Description |
|-----------|-------------|
| ID | Unique integer identifier (#0, #1, ...); anonymous objects have none |
| Name | String name property |
| Owner | Object that owns this object |
| Parents | List of parent objects (inheritance) |
| Children | List of child objects |
| Location | Object this is contained in |
| Contents | Objects contained in this |
| Flags | Permission and state flags |
| Properties | Named values with permissions |
| Verbs | Named code blocks with permissions |

### 1.2 Object IDs

```moo
#0      // System object
#-1     // "Nothing": no location, no parent, no object named
#-2     // Ambiguous match result
#-3     // Failed match result
```

- `#0` is the system object, whose properties `$name` reads and whose verbs
  the server calls as hooks (§12.1). It is not the parent of other objects
  unless the database makes it so. `#1` has no meaning to the server.
- Every negative number names no object. Toast gives meaning to three of them
  (`structures.h`): `NOTHING` (`#-1`), `AMBIGUOUS` (`#-2`) and `FAILED_MATCH`
  (`#-3`). Databases usually store them as `$nothing`, `$ambiguous_match` and
  `$failed_match`. Connections that have not logged in also use negative
  numbers.

An object reference, valid or not, is false in a boolean context, as are
anonymous objects and WAIFs (Toast `utils.cc` `is_true()`). Use `valid()` to
test for existence.

---

## 2. Object Flags

### 2.1 Flag Types

| Flag | Value | Description |
|------|-------|-------------|
| USER | 1 | Is a player object (`is_player()`, `set_player_flag()`) |
| PROGRAMMER | 2 | `.programmer`: can write and run code |
| WIZARD | 4 | `.wizard`: full administrative access |
| READ | 16 | `.r`: anyone may list its properties and verbs |
| WRITE | 32 | `.w`: anyone may add and delete its properties and verbs |
| FERTILE | 128 | `.f`: anyone may use it as the parent of a permanent object |
| ANONYMOUS | 256 | `.a`: anyone may use it as the parent of an anonymous object |
| INVALID | 512 | Anonymous object that has been invalidated |
| RECYCLED | 1024 | Anonymous object that has been recycled |

Values 8 and 64 are obsolete flags with no effect. INVALID and RECYCLED are
set only on anonymous objects; a recycled permanent object is an empty slot
(Toast `include/db.h`, `db_objects.cc`).

### 2.2 What the Flags Allow

The flags are independent: none implies another. A wizard without the
programmer flag, for example, is still refused by `eval()`.

- **Wizard:** Passes every ownership and permission check except a verb's `x`
  flag (§11.4), and may use the wizard-only builtins.
- **Programmer:** Needed for `eval()`, `set_verb_code()` and the `.program`
  command. Creating objects does not need it.
- **User:** The object is a player. `do_login_command` must return an object
  with this flag to log a connection in.

---

## 3. Inheritance

### 3.1 Single Inheritance

```moo
child = create(parent);
// child inherits from parent
```

### 3.2 Multiple Inheritance

```moo
child = create({parent1, parent2});
// child inherits from both parents
```

### 3.3 Inheritance Resolution

**Algorithm:** Depth-first, pre-order, left-to-right. Each parent's whole
ancestry is searched before the next parent.

For property/verb lookup with parents `{A, B}` where A has parent X and B has parent Y:

**Search order:** obj → A → X → B → Y

**Implementation:**
1. Start with stack containing [obj]
2. Pop the top of the stack
3. Skip it if invalid or already visited
4. Check for property/verb on current object; if found, return it (first
   match wins)
5. If not found, push the current object's parents onto the top of the
   stack, keeping their order (the first parent is popped next)
6. Repeat until the stack is empty or a match is found

Toast sources:
- Verb calls and `pass()`: `db_verbs.cc` `find_callable_verbdef()` pops
  the stack top and prepends parents (`listinsert(..., 1)` /
  `listconcat(parents, stack)`). Once the walk branches, it skips objects it
  has already seen.
- Properties: the object's own definitions first, then `db_ancestors(obj,
  false)` in order (`db_properties.cc` `db_find_property()`).
  `db_ancestors()` is `db2_add_parents` in `db_objects.cc` (the `DEFUNC`
  macro), a recursive pre-order walk that adds each valid parent the first
  time it is reached and then that parent's own ancestors, before moving to
  the next parent. Property slot layout uses the same order
  (`properties_offset()`).
- Command verbs: `db_verbs.cc` `db_find_command_verb()` walks
  `db_ancestors(obj, true)`, the same order with the object first.

`ancestors()` returns the same order (`objects.cc` `bf_ancestors()` calls
`db_ancestors()`).

**Diamond inheritance example:**
```
    D
   / \
  B   C
   \ /
    A
```

If A has parents {B, C}, and both B and C inherit from D:
- Search order: A → B → D → C
- If both C and D define a verb `x`, D's is found first, because D is
  reached through B before C is searched. (An object and its ancestor cannot
  define a property of the same name; `add_property()` and `chparent()` refuse
  that. Two unrelated parents can come to, when `add_property()` adds the name
  to the second one after the child exists; the first in search order is then
  the one found.)
- D is visited only once despite being reachable through both paths
- If D defines a property and A's slot for it is clear, A reads the value
  through its first parent that has the property, B. A value of C's own is
  used only if B does not have the property (Toast `db_properties.cc`
  `db_find_property()`)

**Key properties:**
- First match wins (left-to-right precedence)
- Each object visited at most once
- A parent's ancestors are searched before the next parent (depth-first),
  not all immediate parents before any grandparents

### 3.4 Related Functions

| Function | Purpose |
|----------|---------|
| `parent(obj)` | Get first parent, `#-1` if none |
| `parents(obj)` | Get all parents (list) |
| `children(obj)` | Get all children |
| `ancestors(obj [, full])` | Get all ancestors |
| `descendants(obj [, full])` | Get all descendants |
| `chparent(obj, new_parent)` | Change single parent |
| `chparents(obj, parents_list)` | Change parent list |
| `isa(obj, parent)` | Check inheritance |

See `spec/builtins/objects.md` §3.

---

## 4. Properties

### 4.1 Property Definition

Properties are named values attached to objects.

```moo
// Access
value = obj.property_name
value = obj.(expr)          // Dynamic name

// Assignment
obj.property_name = value
obj.(expr) = value
```

Property names are case-insensitive. Built-in property names are found
first, then the object's own definitions, then its ancestors' (see
`spec/builtins/properties.md` §1.2).

Every object holds its own slot for each property it defines or inherits.
A slot has a value (or is clear), an owner and perms; permission checks use
the slot on the object accessed.

### 4.2 Property Permissions

| Permission | Bit | Description |
|------------|-----|-------------|
| Read | r | Property can be read |
| Write | w | Property can be modified |
| Chown | c | Slots created on other objects are owned by those objects' owners (`spec/builtins/properties.md` §8.3) |

### 4.3 Property Inheritance

**Defined properties:** Defined on the object itself by `add_property()`;
listed by `properties(obj)`
**Inherited properties:** Defined on an ancestor

```moo
property_info(obj, "score")
// Returns: {owner, perms} of obj's own slot, for a defined or an inherited
// property; E_PROPNF if there is none
```

### 4.4 Clear Properties

An object's slot for an inherited property is clear until it is written.
Reading a clear slot gives the parent's current value. `clear_property()`
makes a written slot clear again:

```moo
clear_property(obj, "score");
// Now reads from parent
is_clear_property(obj, "score");  // Returns 1
```

The slot on the object that defines the property cannot be cleared
(`E_INVARG`).

### 4.5 Property Operations

| Function | Purpose |
|----------|---------|
| `properties(obj)` | List the names of the properties defined on `obj` itself |
| `property_info(obj, name)` | Get owner and perms |
| `add_property(obj, name, value, info)` | Add new property |
| `delete_property(obj, name)` | Remove property |
| `set_property_info(obj, name, info)` | Change owner, perms or name |
| `clear_property(obj, name)` | Clear to inherit |
| `is_clear_property(obj, name)` | Check if cleared |

### 4.6 Built-in Properties

Every object has these:

| Property | Type | Who may write | Description |
|----------|------|----------|-------------|
| `.name` | STR | Owner or wizard; for a player, wizard only | Object name |
| `.owner` | OBJ | Wizard | Object owner |
| `.location` | OBJ | Nobody (use `move()`) | Container object |
| `.contents` | LIST | Nobody (use `move()`) | Contained objects |
| `.programmer` | INT | Wizard | Programmer flag (0/1) |
| `.wizard` | INT | Wizard | Wizard flag (0/1) |
| `.r` | INT | Owner or wizard | Read flag (0/1) |
| `.w` | INT | Owner or wizard | Write flag (0/1) |
| `.f` | INT | Owner or wizard | Fertile flag (0/1) |
| `.a` | INT | Owner or wizard | Anonymous flag (0/1): parent may have anonymous children |
| `.last_move` | MAP | Nobody | Last move record |

There is no `.player`, `.parent` or `.children` property (`E_PROPNF`); use
`is_player()`, `parent()` and `children()`.

**Mutability notes** (Toast `execute.cc` `run()`, property assignment):
- Writing without the permission above raises E_PERM. Writing `.location`,
  `.contents` or `.last_move` raises E_PERM for everyone.
- `.name` takes only a string and `.owner` only an OBJ; anything else is
  E_TYPE. `.owner` may be set to an object that does not exist.
- Flag properties (programmer, wizard, r, w, f, a) accept any value and read
  it for truth: a true value sets the flag and a false one clears it, so an
  object or `{}` clears it.
- Setting `.programmer` or `.wizard` on an anonymous object raises E_INVARG.

**`.last_move`:** After `move()` changes the object's place it is
`["source" -> old_location, "time" -> time]`, with `time` an INT as from
`time()`. Before the first move it is `[]`. It is 0 for an anonymous object.
When the server was started with `--clear-move` (`-m`), new objects and the
records loaded from the database read 0 and moves are not recorded. Objects
loaded from a database older than version 15, which has no such records, read
`[]`.

**Reading:** Any caller may read the built-in properties of any valid object.
If the server option `protect_<property>` is true (default: absent, so false),
for example `$server_options.protect_location`, only a wizard may read or
write that property; anyone else gets E_PERM. The option takes effect after
`load_server_options()`.

---

## 5. Verbs

### 5.1 Verb Definition

Verbs are named code blocks attached to objects.

```moo
// Call syntax
obj:verb_name(args)
obj:(expr)(args)      // Dynamic name
```

A verb has a names string of one or more names separated by spaces (only
spaces; a tab is part of a name). A name may contain `*` to mark the
shortest accepted abbreviation. Names are matched case-insensitively, and an
object may define several verbs with the same names; the first in
definition order wins. See `spec/builtins/verbs.md` §2.2.

### 5.2 Verb Permissions

| Permission | Bit | Description |
|------------|-----|-------------|
| Read | r | Verb code can be read |
| Write | w | Verb code can be modified |
| Execute | x | Verb can be called from code |
| Debug | d | An error raised in the verb is an exception. Without it, the failing expression gives the error value instead and the verb goes on |

### 5.3 Verb Arguments

A verb's argument specifiers say which typed commands it matches. They have
no effect on calls from code. The direct and indirect object specifiers are:

| Specifier | Matches when |
|-----------|---------|
| `this` | The command's object is the object the verb is being looked up on |
| `none` | The command names no object there (the object is `#-1`) |
| `any` | Always |

The preposition specifier is `none` (no preposition), `any`, or one of the
server's prepositions; see `spec/builtins/verbs.md`.

### 5.4 Verb Dispatch

A typed command that the server's own commands and `:do_command` do not take is
handled as follows (Toast `tasks.cc` `do_command_task()`, `find_verb_on()`):

1. Parse the command as `verb dobj prep iobj`, and match the two object
   strings to objects (below).
2. Look for a verb that matches the command name and all three argument
   specifiers, on these objects in order: the player, the player's location,
   the direct object, the indirect object. On each object the search covers
   the object and then its ancestors in the order of §3.3. Invalid objects are
   skipped.
3. If none is found, look for a verb `huh` on the player's location, or on
   the player instead if the server option `player_huh` is true (default
   false). This lookup is like a call from code and needs the `x` flag.
4. Run the verb found, with `this` set to the object it was found through. If
   nothing was found, the player is told "I couldn't understand that."

Parsed command dispatch does not check the verb's `x` permission. Toast's
`db_find_command_verb()` matches the command name and argument specifiers only;
the `x` permission applies to programmed verb calls such as `obj:verb()`.
This distinction is covered by
`gap_followups_toast_oracle::audit_command_dispatch_ignores_execute_flag`.

**Object matching** (Toast `match.cc` `match_object()`): the direct and
indirect object strings are matched as follows.
- `""` gives `#-1`. `"#N"` gives `#N` if that object is valid, else `#-3`.
  `"me"` gives the player and `"here"` the player's location (any case).
- Otherwise the candidates are the player's contents, then the contents of
  the player's location (which include the player). Each candidate's `name`
  and each string element of the value its `aliases` property has at match
  time are compared case-insensitively with the typed string. The `aliases`
  value is read through inheritance at match time, so an object whose
  `aliases` slot is clear matches by the value its ancestor holds now. A
  missing or non-list `aliases` contributes nothing.
- An exact match wins over prefix matches. Two different objects matching
  exactly, or (with no exact match) two different objects matching by
  prefix, give `#-2` (ambiguous). No match gives `#-3` (failed).
(Conformance `audit/command_parser_toast_oracle.yaml:audit_clear_aliases_match_current_inherited_value`.)

### 5.5 Context Variables

Inside a verb, these are automatically set:

| Variable | Type | Description |
|----------|------|-------------|
| `this` | ANY | Value the verb was called on: an OBJ, an ANON, a WAIF, or a primitive value. The verb may be defined on an ancestor |
| `player` | OBJ | Player who initiated action |
| `caller` | ANY | `this` of the calling verb; the player for a typed command; `#-1` for a call from the server |
| `verb` | STR | Verb name as called |
| `args` | LIST | Arguments passed |
| `argstr` | STR | Original argument string |
| `dobj` | OBJ | Direct object |
| `dobjstr` | STR | Direct object string |
| `iobj` | OBJ | Indirect object |
| `iobjstr` | STR | Indirect object string |
| `prepstr` | STR | Preposition string |

### 5.6 Verb Operations

| Function | Purpose |
|----------|---------|
| `verbs(obj)` | List the names of the verbs defined on `obj` itself |
| `verb_info(obj, name)` | Get verb metadata |
| `verb_args(obj, name)` | Get argument specs |
| `verb_code(obj, name)` | Get verb source |
| `add_verb(obj, info, args)` | Add new verb |
| `delete_verb(obj, name)` | Remove verb |
| `set_verb_info(obj, name, info)` | Change metadata |
| `set_verb_args(obj, name, args)` | Change arg specs |
| `set_verb_code(obj, name, code)` | Change source |

---

## 6. Object Lifecycle

### 6.1 Creation

```moo
new_obj = create(parent);
new_obj = create(parent, owner);
new_obj = create({parent1, parent2});
```

**Semantics** (see `spec/builtins/objects.md` §1.1):
1. Allocate new object ID, `max_object() + 1`
2. Set parent(s)
3. Set owner (the task's permissions if not specified)
4. Give the object a clear slot for each inherited property (no value is
   copied; reads go through to the ancestor)
5. Call `initialize` verb if defined

### 6.2 Recycling

```moo
recycle(obj);
```

**Semantics** (see `spec/builtins/objects.md` §1.3):
1. Call `recycle` verb if defined
2. Move each content to `#-1`, then remove the object from its location
3. Give each child the recycled object's parents in its place
4. Discard properties, verbs and the object; mark the slot recycled
5. Set the owner of everything the object owned to `#-1`

### 6.3 Recycled Objects

- `valid(recycled_obj)` returns `0`
- Property access and verb calls on it raise `E_INVIND`; most builtins raise
  `E_INVARG`
- `create()` does not search for recycled numbers. A number comes back into
  use through `recreate()` or `renumber()`, or through `create()` after
  `max_object()` has gone down (`spec/builtins/objects.md` §7.1). Old
  references then name the new object

### 6.4 Recreation

```moo
recreate(obj_id, parent);
```

**Semantics** (see `spec/builtins/objects.md` §1.2):
- Creates a new object under the number of a recycled one
- Needs the same permission on `parent` as `create()`, not wizard
- Object gets new parent and properties; nothing of the old object returns

---

## 7. Location and Contents

### 7.1 Containment Model

Objects can contain other objects:
- `obj.location` - What contains this
- `obj.contents` - What this contains

### 7.2 Moving Objects

```moo
move(what, where);
```

**Semantics** (see `spec/builtins/objects.md` §5.2):
1. Call `where:accept(what)` (unless `where` is `#-1` or the current
   location); a false result or no `accept` verb is `E_NACC` for non-wizards
2. If either object became invalid during `:accept`, return 0 without moving
3. Remove `what` from old location's contents
4. Set `what.location` to `where`
5. Add `what` to `where.contents`
6. Call `exitfunc` on old location (if defined)
7. Call `enterfunc` on new location (if defined)

**Errors:**
- `E_RECMOVE`: Can't move object into itself or into an object inside it
- `E_PERM`: Caller neither owns `what` nor is a wizard
- `E_NACC`: `:accept` refused
- `E_INVARG`: Invalid object

### 7.3 Related Functions

| Function | Purpose |
|----------|---------|
| `move(what, where)` | Move object |
| `locations(obj)` | Chain of containing objects |
| `occupants(objects, ...)` | Filter a list of objects by parent and player flag |

There is no `contents()` function; read `obj.contents`.

---

## 8. Object Validity

### 8.1 Checking Validity

```moo
valid(obj)
```

**Returns:**
- `1` if object exists and is not recycled
- `0` if object is recycled or never existed, and for every WAIF
- A value that is not an object raises `E_TYPE`

### 8.2 Object Tests

| Condition | Test |
|-----------|------|
| Exists | `valid(obj)` |
| Is player | `is_player(obj)` |
| Is programmer | `obj.programmer` |
| Is wizard | `obj.wizard` |
| Inherits from | `isa(obj, parent)` |

---

## 9. Anonymous Objects

### 9.1 Creation

```moo
anon = create(parent, 1);   // nonzero INT argument = anonymous flag
```

The caller must own `parent`, or `parent` must have the `a` flag, or the
caller must be a wizard.

### 9.2 Characteristics

- No object number: a reference to it is the only way to reach it. Its type is
  `ANON`, and `tostr()` gives `"*anonymous*"`
- Two references are equal only if they refer to the same object
- False in a boolean context
- Destroyed when no references remain (§9.3)
- Written to the database at a checkpoint when a saved value refers to it, and
  restored on restart
- Never a parent: an anonymous object cannot be named as a parent
  (`create()`, `chparent()`, `chparents()` raise `E_TYPE`), so it has no
  children and is never listed in `children()` or `descendants()`
- Cannot be moved: `move()` raises `E_TYPE`, and its `.location` is `#-1`
- Takes no object number: `renumber()` raises `E_TYPE` for it
- Stays valid when its parent is recycled, renumbered, reparented or changes
  its properties
- Builtins that change verbs or property definitions require a numbered
  object and raise `E_TYPE` for an anonymous one (`spec/builtins/objects.md`
  §8.2)

### 9.3 Destruction and Cycles

`recycle(anon)` destroys an anonymous object at once, as for a permanent one.

Otherwise, when the last reference goes, the object is queued. The main loop
then calls its `:recycle` verb once, as a server task (`player` and `caller`
are `#-1`), and destroys it. Storing `this` somewhere in `:recycle` does not
save it: the stored reference is invalid afterwards. If `:recycle` suspends, the
object is destroyed at that moment and the rest of the verb finds it invalid
(Toast `server.cc` `recycle_anonymous_objects()`).

Anonymous objects that refer to each other in a cycle keep each other alive
until the cycle collector finds them. It runs in the main loop when
`run_gc()` has been called, when more than 2000 possible roots have built up
(compile-time `GC_ROOTS_LIMIT`), and before each checkpoint. It does not look
inside WAIFs, so a cycle that passes through a WAIF is never collected. It exists when the
compile-time option `ENABLE_GC` is on, the default (Toast `garbage.cc`
`gc_collect()`, `server.cc` `main_loop()`).

---

## 10. Waif Objects

### 10.1 Creation

```moo
waif_class = create($waif);
w = waif_class:new();
```

`new_waif()` is called from a verb. The receiver of that calling verb becomes
the WAIF class, and the current programmer becomes the WAIF owner. A recycled
or otherwise invalid class raises `E_INVIND`, and an anonymous one
`E_INVARG`. `$waif` and its `new` verb are database conventions: any object
with a verb that calls `new_waif()` can be a class.

### 10.2 Characteristics

- Lightweight (less overhead than objects): no number, name, flags, location
  or verbs of its own
- Properties accessed with ordinary `.` syntax
- Distinct creations have reference identity; aliases share the same mutable
  instance properties
- False in a boolean context, and `valid(w)` is 0. `tostr(w)` is `"[[waif]]"`
  and `toliteral(w)` is `"[[class = #50, owner = #3]]"`
- Saved in the database with the values that refer to it
- Class and owner are fixed at construction. `chparent()` of the class and
  `.owner` changes do not touch them

**Lost class:** If the class is recycled or renumbered, the next access finds
it gone. `w.class` is then `#-1` for good, `w.owner` is unchanged, and any
other property access, verb call or indexing raises `E_INVIND`. If a new object
takes the class's number before any access, the WAIF belongs to that object
(Toast `waif.cc`).

**Destruction:** When the last reference goes, the main loop calls the WAIF's
`:recycle` verb (defined on the class as `:recycle` with the colon, §10.4)
once, as a server task with `player` and `caller` `#-1`. If that verb stores
`this` somewhere, the WAIF stays usable, but `:recycle` is not called for it
again (Toast `server.cc` `recycle_waifs()`).

### 10.3 Waif Properties

```moo
add_property(waif_class, ":name", "", {player, ""});
w.name = "example";
value = w.name;
```

The intrinsic `.class` and `.owner` properties return objects.
`.wizard` and `.programmer` return zero. Assigning any of those four
intrinsics raises `E_PERM`. Assigning the WAIF itself, or a list or map that
contains it, into one of its properties raises `E_RECMOVE`. So does assigning
another WAIF whose properties lead back to it. A path through an anonymous
object is not detected.

A property the WAIF has never written reads the class's current value, so a
change to the class shows in such WAIFs. Writing gives the WAIF its own value.

**Permissions** (Toast `waif.cc` `waif_property_allows()`): the class's slot
for the `:` property decides. Reading needs its `r` flag and writing its `w`
flag, unless the task's permissions are a wizard or the property's owner. The
property's owner is the WAIF's owner if the slot has the `c` flag, and
otherwise the slot's owner. Failing this is `E_PERM`.

WAIF property names are matched case-insensitively, for reads and writes,
against the class's `:`-prefixed definitions and against the intrinsic names
(`w.Foo`, `w.foo` and `w.FOO` are one property; `w.OWNER` is `.owner`).
Reading or writing a name the class does not define is `E_PROPNF`. That
includes the other built-in names (`w.name`, `w.location`, `w.r`) unless the
class defines `:name` and so on, and a name written with its colon
(`w.(":name")`).
(Conformance `language/waif_property_case.yaml`.)

A WAIF is reconciled with its class's current `:` definitions when it is
next accessed (Toast `waif.cc`), so its values follow later changes to the
class and to the class's ancestors:
- After `set_property_info()` renames a `:` property, the WAIF's value
  (written or not) is found under the new name and the old name is
  `E_PROPNF`; renaming to a name without `:` drops the value, and renaming
  back gives the class value. Swapping two names swaps the values.
- After `delete_property()` of a `:` property, reads and writes of it are
  `E_PROPNF`; re-adding it gives the class value, not the old WAIF value.
- `add_property()` of another `:` property leaves existing values alone.
(Conformance `builtins/waif_class_property_rename_delete.yaml`.)

### 10.4 Waif Class

A WAIF's "waif class" object and that object's ancestors provide:
- Default property values, from properties whose names start with `:`
- Verb implementations, from verbs whose names start with `:`

`w:foo(@args)` calls the class's verb named `:foo`. In it `this` is the WAIF
and `verb` is `"foo"`, without the colon. A verb of the class named plain `foo`
cannot be called on the WAIF (`E_VERBNF`).

If the class is owned by a wizard, `w[key]` calls the class's verb `:_index`
with `{key}`, and `w[key] = value` calls `:_set_index` with `{key, value}`. A
missing handler, one without the `x` flag, or a class not owned by a wizard
raises `E_TYPE`; an invalid class raises `E_INVIND`. A range (`w[1..2]`) is
always `E_TYPE`.
Indexed assignment stores the `:_set_index` return value back into the variable
or property that held the WAIF, so
a handler that mutates and preserves the WAIF returns `this`. The value of the
assignment expression is `value`. Indexing depends on the compile-time option
`WAIF_DICT`, which is on by default.

---

## 11. Permission Model

### 11.1 Ownership

Every object, verb and property slot has an owner, which is an object number.
Its owner passes the checks below. The owner of an object does not by that
pass the checks on verbs and property slots that others own.

### 11.2 Permission Checks

A wizard passes every check in this table except calling a verb.

| Action | Required |
|--------|----------|
| Read a property | Slot owner, or `r` on the slot |
| Write a property, `set_property_info()`, `clear_property()` | Slot owner, or `w` on the slot |
| Read a built-in property | Nothing (§4.6) |
| Write a built-in property | See §4.6 |
| List properties or verbs (`properties()`, `verbs()`) | Object owner, or `r` on the object |
| Add or delete a property or verb | Object owner, or `w` on the object |
| Call verb | `x` flag (no owner or wizard bypass) |
| Read verb code, info or args | Verb owner, or `r` on the verb |
| Change verb code, info or args | Verb owner, or `w` on the verb; `set_verb_code()` also needs the programmer flag |
| Move, recycle or reparent an object | Object owner |
| Use an object as a parent | Owner of the parent, or its `f` flag (for an anonymous child made by `create()`, its `a` flag) |

### 11.3 Task Permissions

A verb runs with the permissions of its owner, not of its caller.

```moo
caller_perms()       // Permissions of the calling verb
task_perms()         // Permissions this verb is running with
set_task_perms(obj)  // Change them for the rest of this verb call
```

`set_task_perms()` raises `E_PERM` unless the caller is a wizard or names the
permissions it already has.

### 11.4 Wizard Bypass

Wizards can:
- Access any property
- Read and change any verb (calling still needs the verb's `x` flag)
- Modify any object
- Use privileged builtins

The programmer flag is checked separately: `eval()` and `set_verb_code()`
refuse a wizard that lacks it.

---

## 12. System Objects

### 12.1 System Object (#0)

`$name` in MOO code reads the property `name` of `#0`, and `$name(...)` calls
the verb `name` on it. The server calls hook verbs on `#0` and reads a few of
its properties. All of them are optional; a missing hook is skipped.

**Properties the server uses:**

| Property | Type | Description |
|----------|------|-------------|
| `server_options` | OBJ | Object whose properties are the server options (see §12.4) |
| `maxint` | INT | If it exists, the server sets it at startup to 9223372036854775807 |
| `minint` | INT | If it exists, the server sets it at startup to -9223372036854775807. This is one more than the smallest INT |
| `int_proto`, `float_proto`, `str_proto`, `list_proto`, `map_proto`, `err_proto`, `obj_proto` | OBJ | The object on which a verb call on a value of that type looks up the verb (`obj_proto` only for an object number that is not valid). Without it the call is `E_TYPE`, or `E_INVIND` for an object |

(Toast `server.cc` `set_system_object_integer_limits()`, `execute.cc`
`run()`, verb calls.)

**Verbs the server calls:** See `spec/server.md` §5.2.

### 12.2 Root Objects

Common base objects (conventional, not required):

```moo
$nothing      // #-1
$room         // Base for locations
$thing        // Base for portable objects
$player       // Base for player objects
$exit         // Base for exit objects
$container    // Base for containers
```

### 12.3 Login Object

Many databases keep their login code on an object named by `#0.login` and call
it from `#0:do_login_command`. This is a database convention; the server knows
nothing of `$login`.

### 12.4 Server Options

`#0.server_options` holds a valid object, and each server option is a
property of that object, read by name (Toast `server.cc`
`get_server_option()`). If `server_options`
is missing, is not an OBJ, or is not a valid object, or the option property
is missing, the option takes its default.

For options that belong to a connection, the listener object is asked first.
If it has a `server_options` property, that one is used alone: an option
missing there takes its default, not `#0`'s value.

The options and their defaults are listed in `spec/server.md` §5.3. Some are
read into a cache when the server starts and when `load_server_options()` runs;
see `spec/builtins/server.md` §2.3.

### 12.5 Minimal Core Database

To be usable, a database needs:

1. **`#0`** with a `do_login_command` verb that returns a player object.
   The server logs a connection in only when it does.
2. **A wizard object**, to use the wizard-only builtins. If there is none, the
   server's emergency mode can make one (`spec/server.md` §10).
