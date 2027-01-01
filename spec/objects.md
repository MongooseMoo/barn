# MOO Object Model Specification

## Overview

An object has properties (data) and verbs (code), and inherits both from its
parents.

`$name` means `#0.name`. Names such as `$nothing`, `$room` and `$waif` in this
document are properties of `#0` that the database defines. The server does not
define them: reading one that `#0` does not have raises `E_PROPNF`.

---

## 1. Object IDs

An object reference is written `#` and an integer. Every object except an
anonymous one (§9) has a number of its own, 0 or higher.

```moo
#0      // System object
#-1     // "Nothing": no location, no parent, no object named
#-2     // Ambiguous match result
#-3     // Failed match result
```

- `#0` is the system object, whose properties `$name` reads and whose verbs
  the server calls as hooks (§12). It is not the parent of other objects
  unless the database makes it so.
- A negative number never names a valid object. A connection that has not
  logged in has a negative number, and its input is read with `player` set to
  that number.

An object reference, valid or not, is false in a boolean context, as are
anonymous objects and WAIFs.

---

## 2. Object Flags

### 2.1 Flag Types

"Value" is what the flag adds to the flags number of the object in the database
file.

| Flag | Value | Description |
|------|-------|-------------|
| USER | 1 | Is a player object (`is_player()`, `set_player_flag()`) |
| PROGRAMMER | 2 | `.programmer`: may use `eval()`, `set_verb_code()` and the `.program` command |
| WIZARD | 4 | `.wizard`: passes the permission checks of §11.2 and may use the wizard-only builtins |
| READ | 16 | `.r`: anyone may list its properties and verbs |
| WRITE | 32 | `.w`: anyone may add and delete its properties and verbs |
| FERTILE | 128 | `.f`: anyone may use it as the parent of a permanent object |
| ANONYMOUS | 256 | `.a`: anyone may use it as the parent of an anonymous object |

### 2.2 What the Flags Allow

The flags are independent: setting one does not set another. A wizard without the
programmer flag is refused (`E_PERM`) by `eval()` and `set_verb_code()`.
Creating objects does not need the programmer flag.

`do_login_command` must return an object with the USER flag to log a connection
in.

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

The search for a property or verb is depth-first, pre-order and left-to-right:
each parent's whole ancestry is searched before the next parent, and the first
match wins.

With parents `{A, B}`, where A has parent X and B has parent Y, the search order
is obj → A → X → B → Y.

Verb calls, `pass()`, command verbs and properties all use this order, and
`ancestors()` returns it.

**Diamond inheritance example:**
```
    D
   / \
  B   C
   \ /
    A
```

If A has parents {B, C}, and both B and C inherit from D:
- The search order is A → B → D → C, and `ancestors()` lists D once
- If both C and D define a verb `x`, D's is found first
- If D defines a property and A's slot for it is clear, A reads the value
  through its first parent, B. A value of C's own is not used

An object and its ancestor cannot define a property of the same name:
`add_property()` and `chparent()` raise `E_INVARG`. Two unrelated parents of
one child can both define the name if `add_property()` adds it to one of them
after the child exists; the first in search order is then the one found.

### 3.4 Related Functions

| Function | Purpose |
|----------|---------|
| `parent(obj)` | Get first parent, `#-1` if none |
| `parents(obj)` | Get all parents (list) |
| `children(obj)` | Get all children |
| `ancestors(obj [, full])` | Get all ancestors |
| `descendants(obj [, full])` | Get all descendants |
| `chparent(obj, new_parent)` | Make `new_parent` the only parent |
| `chparents(obj, parents_list)` | Change parent list |
| `isa(obj, parent)` | Check inheritance |

See `spec/builtins/objects.md` §3.

---

## 4. Properties

### 4.1 Property Definition

```moo
// Access
value = obj.property_name
value = obj.(expr)          // Dynamic name

// Assignment
obj.property_name = value
obj.(expr) = value
```

Property names are case-insensitive. `add_property()` raises `E_INVARG` for the
name of a built-in property (§4.6).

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

`properties(obj)` lists the properties defined on the object itself with
`add_property()`, not those defined on an ancestor.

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

Every object, anonymous ones included, has these:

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
| `.a` | INT | Owner or wizard | Anonymous flag (0/1) |
| `.last_move` | MAP | Nobody | Last move record |

There is no `.player`, `.parent` or `.children` property (`E_PROPNF`); use
`is_player()`, `parent()` and `children()`.

**Mutability notes:**
- Writing without the permission above raises E_PERM, for a wizard too where the
  table says nobody.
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
objects loaded from the database read 0 and moves are not recorded. Objects
loaded from a database older than format version 15 read `[]`.

**Reading:** Any caller may read the built-in properties of any valid object.
If the server option `protect_<property>` is true (default: absent, so false),
for example `$server_options.protect_location`, only a wizard may read or
write that property of any object; anyone else gets E_PERM. The option takes
effect after `load_server_options()`.

---

## 5. Verbs

### 5.1 Verb Definition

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

The preposition specifier is `none` (the command has no preposition), `any`
(always matches), or one of the server's prepositions.

### 5.4 Verb Dispatch

A typed command that the server's own commands and `:do_command` do not take is
handled as follows:

1. Parse the command as `verb dobj prep iobj`, and match the two object
   strings to objects (below).
2. Look for a verb that matches the command name and all three argument
   specifiers, on these objects in order: the player, the player's location,
   the direct object, the indirect object. On each object the search covers
   the object and then its ancestors in the order of §3.3.
3. If none is found, look for a verb `huh` on the player's location, or on
   the player instead if the server option `player_huh` is a nonzero INT
   (default 0). A `huh` without the `x` flag is not found.
4. Run the verb found, with `this` set to the object it was found through. If
   nothing was found, the player is told "I couldn't understand that."

The verb of step 2 does not need the `x` flag.

**Object matching:** the direct and indirect object strings are matched as
follows.
- `""` gives `#-1`. `"#N"` gives `#N` if that object is valid, else `#-3`.
  `"me"` gives the player and `"here"` the player's location (any case).
- Otherwise the candidates are the player's contents and the contents of
  the player's location (which include the player). Each candidate's `name`
  and each string element of its `aliases` property are compared
  case-insensitively with the typed string. A clear `aliases` counts with the
  value the ancestor holds at that moment. A missing or non-list `aliases`
  contributes nothing.
- An exact match wins over prefix matches. Two different objects matching
  exactly, or (with no exact match) two different objects matching by
  prefix, give `#-2` (ambiguous). No match gives `#-3` (failed).

### 5.5 Context Variables

Inside a verb, these are automatically set:

| Variable | Type | Description |
|----------|------|-------------|
| `this` | ANY | Value the verb was called on: an OBJ, an ANON, a WAIF, or a primitive value |
| `player` | OBJ | Player who typed the command; a verb called from code has its caller's `player` |
| `caller` | ANY | `this` of the calling verb; the player for a typed command; `#-1` for a call from the server |
| `verb` | STR | Verb name as called |
| `args` | LIST | Arguments passed |
| `argstr` | STR | What was typed after the command name |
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

What the new object is like when its `initialize` verb is called (see
`spec/builtins/objects.md` §1.1):
1. Its number is the old `max_object() + 1`
2. It has its parents
3. It has its owner (the task's permissions if not specified)
4. It has a clear slot for each inherited property, and a later change of the
   ancestor's value shows through it

### 6.2 Recycling

```moo
recycle(obj);
```

**Semantics** (see `spec/builtins/objects.md` §1.3):
1. Call `recycle` verb if defined
2. Move each content to `#-1`, then remove the object from its location
3. Give each child the recycled object's parents in its place
4. Discard properties, verbs and the object; `recycled_objects()` lists the
   number
5. Set the owner of everything the object owned to `#-1`

### 6.3 Recycled Objects

- `valid(recycled_obj)` returns `0`
- Property access and verb calls on it raise `E_INVIND`; most builtins raise
  `E_INVARG`
- `create()` does not reuse a recycled number that is below `max_object()`. A
  number comes back into use through `recreate()` or `renumber()`, or through
  `create()` after `max_object()` has gone down (`spec/builtins/objects.md`
  §7.1). Old references then name the new object

### 6.4 Recreation

```moo
recreate(obj_id, parent);
```

- Creates a new object under the number of a recycled one
- Needs the same permission on `parent` as `create()`, not wizard
- Object gets new parent and properties; nothing of the old object returns

---

## 7. Location and Contents

### 7.1 Containment Model

`obj.location` is the object that contains `obj`, and `obj.contents` lists the
objects that `obj` contains.

### 7.2 Moving Objects

```moo
move(what, where);
```

**Semantics** (see `spec/builtins/objects.md` §5.2):
1. Call `where:accept(what)` (unless `where` is `#-1` or the current
   location); a false result or no `accept` verb is `E_NACC` for non-wizards
2. If either object became invalid during `:accept`, return 0 without moving
3. Take `what` out of the old location's contents, set `what.location` to `where`
   and add `what` to `where.contents`
4. Call `exitfunc` on old location (if defined)
5. Call `enterfunc` on new location (if defined)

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

```moo
valid(obj)
```

**Returns:**
- `1` if object exists and is not recycled
- `0` if object is recycled or never existed, and for every WAIF
- A value that is not an object raises `E_TYPE`

---

## 9. Anonymous Objects

### 9.1 Creation

```moo
anon = create(parent, 1);   // nonzero INT argument = anonymous flag
```

The caller must own `parent`, or `parent` must have the `a` flag, or the
caller must be a wizard.

### 9.2 Characteristics

- No object number: `toint()` of it raises `E_TYPE`. Its type is `ANON`, and
  `tostr()` gives `"*anonymous*"`
- Two references are equal only if they refer to the same object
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
- Builtins that change verbs or property definitions raise `E_TYPE` for it

### 9.3 Destruction and Cycles

`recycle(anon)` destroys an anonymous object at once, as for a permanent one.

Otherwise, when the last reference goes, its `:recycle` verb is called once,
as a server task (`player` and `caller` are `#-1`) after the running task has
ended or suspended, and the object is destroyed. Storing `this` somewhere in
`:recycle` does not save it: the stored reference is invalid afterwards. If
`:recycle` suspends, the object is destroyed at that moment and the rest of the
verb finds it invalid.

Anonymous objects that refer to each other in a cycle keep each other alive
until the cycle collector finds them. It runs when `run_gc()` has been called,
when more than 2000 possible roots have built up (the compile-time constant
`GC_ROOTS_LIMIT`), and before each checkpoint. A `run_gc()` made when there is no
possible root takes effect when the next one appears. The collector does not look
inside WAIFs, so a cycle that passes through a WAIF is never collected. In a
server compiled without the option `ENABLE_GC`, which is on by default,
`run_gc()` does not exist and cycles stay.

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
`E_INVARG`. Any object with a verb that calls `new_waif()` can be a
class; it need not descend from `$waif`.

### 10.2 Characteristics

- No number, name, flags, location or verbs of its own: `toint(w)` raises
  `E_TYPE`, `verbs(w)` raises `E_INVARG`, and `w.name`, `w.r` and `w.location`
  raise `E_PROPNF`
- Properties accessed with ordinary `.` syntax
- Distinct creations have reference identity; aliases share the same mutable
  instance properties
- `valid(w)` is 0. `tostr(w)` is `"[[waif]]"` and `toliteral(w)` names its class
  and owner, as in `"[[class = #50, owner = #3]]"`
- Saved in the database with the values that refer to it
- Class and owner are fixed at construction. `chparent()` of the class and
  `.owner` changes do not touch them

**Lost class:** If the class is recycled or renumbered, the next access finds
it gone. `w.class` is then `#-1` for good, `w.owner` is unchanged, and
`w.wizard` and `w.programmer` are still 0. Using any other property, calling a
verb and `w[key]` raise `E_INVIND`. If a new object takes the class's
number before any access, the WAIF belongs to that object.

**Destruction:** When the last reference goes, the WAIF's `:recycle` verb (defined
on the class as `:recycle` with the colon, §10.4) is called once, as a server
task with `player` and `caller` `#-1`. If that verb stores `this` somewhere, the
WAIF stays usable, but `:recycle` is not called for it again.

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

**Permissions:** the class's slot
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

A WAIF is reconciled with its class's current `:` definitions when it is
next accessed, so its values follow later changes to the
class and to the class's ancestors:
- After `set_property_info()` renames a `:` property, the WAIF's value
  (written or not) is found under the new name and the old name is
  `E_PROPNF`; renaming to a name without `:` drops the value, and renaming
  back gives the class value. Swapping two names swaps the values.
- After `delete_property()` of a `:` property, reads and writes of it are
  `E_PROPNF`; re-adding it gives the class value, not the old WAIF value.
- `add_property()` of another `:` property leaves existing values alone.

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
The owner of an object does not by that pass the checks on verbs and property
slots that others own.

### 11.2 Permission Checks

A wizard passes every check in this table except calling a verb and the
programmer flag of `set_verb_code()`.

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

---

## 12. System Object

`$name` in MOO code reads the property `name` of `#0`, and `$name(...)` calls
the verb `name` on it.

**Properties the server uses:**

| Property | Type | Description |
|----------|------|-------------|
| `server_options` | OBJ | Object whose properties are the server options (`spec/server.md` §5.3) |
| `maxint` | INT | If it exists, the server sets it at startup to 9223372036854775807 |
| `minint` | INT | If it exists, the server sets it at startup to -9223372036854775807. This is one more than the smallest INT |
| `int_proto`, `float_proto`, `str_proto`, `list_proto`, `map_proto`, `err_proto`, `obj_proto` | OBJ | The object on which a verb call on a value of that type looks up the verb (`obj_proto` only for an object number that is not valid). Without it the call is `E_TYPE`, or `E_INVIND` for an object |

**Verbs the server calls:** See `spec/server.md` §5.2.
