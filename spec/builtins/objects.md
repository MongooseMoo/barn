# MOO Object Management Built-ins

## Overview

Functions for creating, modifying, and querying objects, anonymous objects
and WAIFs.

Conventions used below:

- The wrong number of arguments is `E_ARGS`. An argument whose type the
  function does not accept is `E_TYPE`. Both are raised before the function
  runs, so before every other error listed here.
- "Object" means a numbered object (OBJ), an anonymous object (ANON) or a
  WAIF. A WAIF passes the test for being an object, but it is never a valid
  object, so a builtin that accepts any object treats a WAIF like an invalid
  object unless its section says otherwise (Toast `structures.h`
  `is_object()`, `db_objects.cc` `is_valid()`).
- A "flag argument" accepts an INT or a BOOL and is read for truth. Any other
  type, a FLOAT included, is `E_TYPE`. `function_info()` reports its type as
  -3 (Toast `functions.cc` `register_function()`, `objects.cc`
  `register_objects()`; conformance `builtins/flag_args_accept_bool.yaml`).
- "Controls" means: owns the object, or is a wizard.

---

## 1. Object Creation

### 1.1 create

**Signature:** `create(parent [, owner] [, anonymous] [, init_args]) → OBJ | ANON`
**Signature:** `create(parents_list [, owner] [, anonymous] [, init_args]) → OBJ | ANON`

**Description:** Creates a new object.

**Parameters** (Toast `objects.cc` `bf_create()`): after the first argument,
up to three optional arguments are told apart by type, each kind at most
once. An OBJ is the owner and is accepted only as the second argument. An INT
is the anonymous flag and a LIST is the argument list for `:initialize`;
these two may come in either order. Any other type (a BOOL included), an OBJ
in a later position, or a second argument of the same kind, is `E_TYPE`.
- `parent`: A numbered object (`#-1` for no parent), or a list of numbered
  objects. `{}` means no parents; `{#-1}` is `E_INVARG`. An anonymous object
  is never a parent: `create(anon)` and `create({anon})` are `E_TYPE`, and so
  is a WAIF.
- `owner`: Owner of the new object (default: the task's permissions). An
  owner of `#-1` makes a permanent object its own owner.
- `anonymous`: If nonzero, the new object is anonymous (garbage-collected)
- `init_args`: Arguments passed to `:initialize` (default `{}`)

**Behavior:**
1. **Allocate new object ID**: A permanent object gets `max_object() + 1`.
   Recycled numbers are not searched for; `recreate()` reuses a chosen one.
   An anonymous object gets no number.

   When the highest number belongs to a recycled object, a `create()` that
   makes an anonymous object, or that fails on a duplicate parent or a
   property name conflict, lowers `max_object()` by one, so the next `create()` reuses that number (Toast
   `db_objects.cc` `db_set_last_used_objid()`; conformance
   `builtins/create_lowers_empty_top_slot.yaml`).
2. Set the owner and the parent(s). The new object has `name` `""`, all flags
   0, `location` `#-1`, `contents` `{}` and `last_move` `[]` (0 for an
   anonymous object).
3. **Inherited property slots**: The new object gets one slot for each
   property its ancestors define. Each slot is clear (holds no value and
   reads through to the ancestor's value); its owner follows the `c` rule
   (`spec/builtins/properties.md` §8.3).
4. **Call `initialize` verb** if the new object inherits one that has the `x`
   flag: `new_obj:initialize(@init_args)`.
   - `this` is the new object, `player` is unchanged, and `caller` is the
     `this` of the verb that called `create()`. Its return value is ignored.
   - An error raised by `initialize` propagates out of `create()`. The object
     is not removed: it stays valid, with its parents and owner.
   - If `initialize` recycles the object, `create()` still returns it.

No programmer flag is needed.

**Examples:**
```moo
obj = create($thing);                    // Single parent
obj = create($thing, player);            // Specify owner
obj = create({$thing, $container});      // Multiple parents
obj = create($thing, {"red", 3});        // Calls obj:initialize("red", 3)
anon = create($thing, 1);                // Anonymous object
```

**Errors (in the order checked):**
- E_TYPE: First argument is not an OBJ or a list of OBJs; bad optional
  argument types
- E_INVARG: Anonymous with owner `#-1`; invalid owner other than `#-1`;
  invalid parent
- E_PERM: A non-wizard names an owner other than itself (`#-1` included), or
  a parent does not allow it. A parent allows a permanent child if the caller
  owns it or it has the `f` flag, and an anonymous child if the caller owns it
  or it has the `a` flag. A wizard may use any parent
- E_QUOTA: See "Quota" below
- E_INVARG: The same parent appears twice in the list, or two parents (or
  their ancestors) define a property of the same name
- E_MAXREC: The call to `initialize` would exceed the maximum stack depth. The
  object has been created and stays valid

**Quota:** Object quotas exist only in a server compiled with the
`OWNERSHIP_QUOTA` option, which is off by default. With it off, the
`ownership_quota` property has no meaning to the server and `E_QUOTA` is never
raised by `create()` or `recreate()`. With it on, if the new object's owner
has an INT property `ownership_quota`, a value of 0 or less is `E_QUOTA`, and
otherwise `create()` and `recreate()` subtract 1 from it and `recycle()` adds
1 (Toast `quota.cc` `decr_quota()`, `incr_quota()`).

---

### 1.2 recreate

**Signature:** `recreate(object, parent [, owner]) → OBJ`

**Description:** Creates a new object under the number of a recycled object
and returns that number. The caller need not be a wizard (Toast `objects.cc`
`bf_recreate()`).

**Parameters:**
- `object`: The number to reuse. It must be greater than `#0`, at most
  `max_object()`, and not a valid object
- `parent`: The parent, or `#-1` for none. A list is `E_TYPE`
- `owner`: Owner of the object (default: the task's permissions). An `owner`
  that is not a valid object, `#-1` included, is ignored and the default is
  used

The object starts in the state `create()` gives a new object, and
`:initialize` is called with no arguments in the same way. Nothing of the
recycled object returns.

**Examples:**
```moo
recreate(#100, $thing)   // Reuse object number #100
```

**Errors:**
- E_INVARG: `object` is out of range or still valid; invalid `parent` other
  than `#-1`
- E_PERM: A non-wizard names another owner, or neither owns `parent` nor finds
  its `f` flag set
- E_QUOTA: As for `create()`
- E_MAXREC: As for `create()`

---

### 1.3 recycle

**Signature:** `recycle(object) → 0`

**Description:** Destroys an object. `object` may be numbered or anonymous.

**Behavior (in order,** Toast `objects.cc` `bf_recycle()`**):**
1. **Call `object:recycle()`** if it is defined on the object or inherited,
   with no arguments. The object still has its location, contents, properties
   and verbs.
2. If the object is no longer valid when `:recycle` returns, the call is
   `E_INVARG`.
3. **Empty contents** (numbered objects only): Each object it contains is
   moved to `#-1`, calling the recycled object's `:exitfunc(content)`, then
   the object itself is moved to `#-1`, calling its old location's
   `:exitfunc(object)`. This repeats until the object is nowhere and empty, so
   an `:exitfunc` that moves something back in is called again.
4. **Reparent children** (numbered objects only): Each child, anonymous
   children included, gets the recycled object's parents in place of the
   recycled object, without duplicates.
5. **Destroy**: Properties, verbs and the object are discarded. Values in the
   object's own slots are released, so an
   anonymous object held only there is recycled. A slot the object only
   inherited and never wrote is clear and holds no value, so recycling a
   child never recycles an anonymous object its parent holds, whether the
   property was defined before or after the child was created
   (conformance `builtins/recycle.yaml:recycling_created_child_leaves_parents_anonymous_value`,
   `recycling_child_leaves_anonymous_value_of_property_added_later`).
6. **Give up ownership**: Every object, verb and property slot that the
   recycled object owned gets owner `#-1`. This is the compile-time option
   `SAFE_RECYCLE`, on by default. An anonymous object that has no parent is
   not reached and keeps the old number as its owner.

**Hook errors:** An error raised by `:recycle` or `:exitfunc` propagates out
of `recycle()`, but the remaining steps are still carried out, without calling
any more verbs. The object is gone afterwards (conformance
`builtins/recycle.yaml`). A hook that cannot be called because the stack is at
its maximum depth is skipped without an error.

**Reference handling:** References to the recycled object in variables,
properties and lists keep the old value. `valid(ref)` returns 0. Reading or
writing a property of it, or calling a verb on it, raises `E_INVIND`. Most
builtins given it raise `E_INVARG`; the exceptions are named in their
sections.

**Players:** A recycled player leaves `players()`. If it is connected, the
server sends it `*** Recycled ***` and closes it. No `user_disconnected` hook is
called.

**Examples:**
```moo
recycle(old_object);
valid(old_object)   => 0
```

**Errors:**
- E_TYPE: Argument is not an object
- E_INVARG: Invalid or already recycled object, a WAIF, or an object that
  `:recycle` itself recycled
- E_PERM: Not owner or wizard

---

## 2. Object Validation

### 2.1 valid

**Signature:** `valid(object) → INT`

**Description:** Returns 1 if `object` exists and is not recycled, otherwise 0.

**Behavior:**
- Returns 0 for every negative object number (`#-1`, `#-2`, `#-3`, etc.)
- Returns 0 for a number above `max_object()` and for a recycled object
- Returns 1 for an anonymous object until it is recycled
- Returns 0 for every WAIF

**Examples:**
```moo
valid(#0)        => 1
valid(#-1)       => 0
valid(#99999)    => 0 (if max_object() is lower)
valid(5)         => E_TYPE
```

**Errors:**
- E_TYPE: Argument is not an object

---

`typeof()` is documented in `spec/builtins/types.md` §1.

---

## 3. Inheritance

`parent()`, `parents()`, `children()`, `ancestors()` and `descendants()` need
no permission. Each raises `E_TYPE` for an argument that is not an object and
`E_INVARG` for an invalid or recycled object or a WAIF.

### 3.1 parent

**Signature:** `parent(object) → OBJ`

**Description:** Returns the first parent of the object, or `#-1` if it has
none.

**Examples:**
```moo
parent(my_obj)    => #5
parent(#1)        => #-1 (if #1 has no parent)
```

---

### 3.2 parents

**Signature:** `parents(object) → LIST`

**Description:** Returns list of all direct parents, in the order they were
given. An object with no parent gives `{}`.

**Examples:**
```moo
parents(obj_with_one_parent)    => {#5}
parents(obj_with_two_parents)   => {#5, #6}
```

---

### 3.3 children

**Signature:** `children(object) → LIST`

**Description:** Returns list of direct children, in the order they became
children. Anonymous objects are
never listed, here or in `descendants()`, whether created under the parent
or moved there by `chparent()` (conformance
`builtins/objects.yaml:chparent_anonymous_not_added_to_parent_children`).

**Examples:**
```moo
children($thing)   => {#12, #15}
```

---

### 3.4 ancestors (ToastStunt)

**Signature:** `ancestors(object [, full]) → LIST`

**Description:** Returns list of all ancestors (parents, grandparents, etc.).
If `full` is true, `object` itself comes first. `full` may be of any type and
is read for truth.

**Order:** Depth-first pre-order, left to right. Each parent is followed by
its own ancestors before the next parent, and each ancestor appears once, at
its first occurrence. This is the order property and command-verb lookup use
(`spec/objects.md` §3.3; Toast `db_objects.cc` `db2_add_parents` via the
`DEFUNC` macro).

**Examples:**
```moo
// If obj -> $thing -> $root
ancestors(obj)      => {$thing, $root}
ancestors(obj, 1)   => {obj, $thing, $root}
// If a has parents {b, c}, and b and c both have parent d
ancestors(a)        => {b, d, c}
```

---

### 3.5 descendants (ToastStunt)

**Signature:** `descendants(object [, full]) → LIST`

**Description:** Returns list of all descendants (children, grandchildren,
etc.). If `full` is true, `object` itself comes first. `full` may be of any
type and is read for truth.

**Order:** Depth-first pre-order: each child is followed by its own
descendants before the next child, and each descendant appears once, at its
first occurrence (Toast `db_objects.cc` `db_descendants()`).

**Examples:**
```moo
// If a has parents {b, c}, and b and c both have parent d
descendants(d)      => {b, a, c}
```

---

### 3.6 chparent

**Signature:** `chparent(object, new_parent) → 0`

**Description:** Changes object's parent (single inheritance). `#-1` leaves
the object with no parent.

**Semantics** (shared with `chparents`, Toast `objects.cc`
`bf_chparent_chparents()`, `db_properties.cc` property relayout):
- `object` may be numbered or anonymous. An anonymous object that changes
  parent is still never listed in any parent's `children()` or
  `descendants()`.
- The new parent(s) must be numbered objects (`#-1` allowed for `chparent()`);
  an anonymous object is `E_TYPE`.
- The object moves to the end of its new parent's `children()`, even when the
  parent is the same.
- Property slots of the object and of each descendant: a slot for a
  property defined by an ancestor common to the old and new parents is kept,
  with its value (or clear state) and owner, including a value written
  earlier in the same task. Slots for properties only the old ancestry
  defined are dropped. Slots for properties only the new ancestry defines
  are added clear, owned per the `c` rule (`spec/builtins/properties.md`
  §8.3). A property of the same name from a different definer counts as a
  different property, so the object gets a clear slot of the new one.
  (Conformance `builtins/properties.yaml:chparent_keeps_*`,
  `chparent_same_name_from_other_definer_is_clear`,
  `chown_flag_chparent_*`.)

**Errors (in the order checked):**
- E_TYPE: `object` is not an object, or the new parent is not an OBJ (an
  anonymous object or a WAIF is not a parent)
- E_INVARG: Invalid object or invalid new parent
- E_PERM: Caller does not control `object`, or the new parent lacks `f` and
  is not owned by the caller (wizards bypass). `f` is the flag checked for an
  anonymous `object` too, not `a`
- E_RECMOVE: The new parent is `object` or one of its descendants
- E_INVARG: `object` or a descendant defines a property name that the new
  parent or its ancestors also define

---

### 3.7 chparents

**Signature:** `chparents(object, parents_list) → 0`

**Description:** Changes object's parents (multiple inheritance). `{}` leaves
the object with no parent.

**Examples:**
```moo
chparents(obj, {$thing, $container});
```

**Errors:** As for `chparent`, applied to each element of `parents_list`:
E_TYPE for a non-OBJ element (an anonymous object included), E_INVARG for an
invalid one (`#-1` included), E_PERM, E_RECMOVE for a cycle, and E_INVARG for
a property name conflict. E_INVARG is also raised, after the E_RECMOVE check,
when the list names a parent twice or when two of the new parents (or their
ancestors) define a property of the same name.

---

### 3.8 isa

**Signature:** `isa(object, parent [, return_object]) → INT | OBJ`

**Description:** Returns 1 if `object` is `parent` or inherits from it,
directly or indirectly, otherwise 0.
`parent` may be a list of numbered objects, in which case the first matching
parent counts. `return_object` is a flag argument; when it is
true, the result is the matching parent, or `#-1` when
none matches, instead of 1 or 0 (Toast `objects.cc` `bf_isa()`).

- An invalid `object` matches nothing, not even itself: `isa(#-1, #-1)` is 0.
- A WAIF is tested by its class: `isa(w, w.class)` is 1.
- `parent` may be an anonymous object, which matches only itself. With
  `return_object`, a match then returns an OBJ whose number has no meaning.

**Examples:**
```moo
isa($room, $thing)        => 1 (if $room inherits from $thing)
isa(obj, obj)             => 1 (if obj is valid)
isa(obj, {$room, $thing}, 1)  => $thing (if only $thing matches)
isa(obj, {})              => 0
```

**Errors:**
- E_TYPE: `object` is not an object; `parent` is not an OBJ, an ANON or a
  list of OBJs

---

## 4. Object Properties (Built-in)

### 4.1 Flags

Object flags are accessed and modified via properties only. There are no `object_flag()` or `set_object_flag()` functions. The player flag has no property; see §6.

**Flags:**
| Property | Description | Who may set it |
|----------|-------------|----------------|
| `.programmer` | Can program | Wizard |
| `.wizard` | Full access | Wizard |
| `.r` | Readable: any caller may use `properties()` and `verbs()` on it | Owner or wizard |
| `.w` | Writable: any caller may add and delete properties and verbs | Owner or wizard |
| `.f` | Fertile: any caller may make permanent children | Owner or wizard |
| `.a` | Any caller may make anonymous children | Owner or wizard |

Each reads as the INT 0 or 1. Any value may be assigned and is read for
truth, so assigning 2 gives 1, and assigning `{}` or an object gives 0. The
assignment expression itself yields the assigned value.

**Examples:**
```moo
// Reading flags
if (obj.wizard) ...
if (obj.programmer) ...

// Setting flags
obj.programmer = 1;       // Requires caller to be wizard
obj.wizard = 1;           // Requires caller to be wizard
obj.f = 1;                // Make object fertile
```

**Errors:**
- E_PERM: Caller may not set the flag. Ownership of the object is not
  sufficient for `.programmer` and `.wizard`
- E_INVARG: A wizard sets `.programmer` or `.wizard` on an anonymous object

A change of the wizard flag is written to the server log (Toast `execute.cc`
`run()`, property assignment).

---

### 4.2 Name and Owner

```moo
obj.name              // Object name (STR)
obj.owner             // Owner object (OBJ)
```

`.name` takes a string (else `E_TYPE`) and may be set by the owner or a
wizard; the name of a player may be set only by a wizard (`E_PERM`).

**Changing owner (wizard only):**
```moo
obj.owner = new_owner;
```

The value must be an OBJ (else `E_TYPE`). It is not checked for validity.

**Note:** There is no `chown()` function. Owner is changed via property assignment.

---

## 5. Location and Contents

### 5.1 Location Properties

```moo
obj.location          // Container (OBJ), #-1 if nowhere
obj.contents          // Contained objects (LIST)
obj.last_move         // ["source" -> old location, "time" -> time()]
```

All three are read-only: assigning to one is `E_PERM`, even for a wizard.
`.last_move` is described in `spec/objects.md` §4.6.

---

### 5.2 move

**Signature:** `move(what, where [, position]) → 0`

**Description:** Moves object to new location. Returns 0. `what` and `where`
must be numbered objects (OBJ); `position` (INT, default 0) places `what` at
that index of the new contents. Position 0, or one past the end, appends.

**Behavior** (Toast `objects.cc` `do_move()`):
1. Check: `what` invalid, `where` invalid and not `#-1`, or `position` < 0
   is `E_INVARG`; the caller must control `what`, else `E_PERM`.
2. Unless `where` is `#-1` or already `what`'s location: with a
   nonzero `position`, the caller must also control `where` (`E_PERM`); then
   call `where:accept(what)`. A missing `:accept`, or a false result, is a
   refusal: `E_NACC` unless the caller is a wizard. `:accept` is called for a
   wizard too, and its result is ignored.
3. After `:accept` returns, both objects are checked again. If `what` is no
   longer valid, `where` (other than `#-1`) is no longer valid (for example
   `:accept` recycled it), or `what` is already in `where` with `position`
   0, `move()` returns 0 without moving and without calling `:exitfunc` or
   `:enterfunc` (conformance `builtins/move_accept_recycles_destination.yaml`).
4. If `where` is `what` or is inside `what`, `E_RECMOVE`.
5. Remove from old location's contents, set location, add to new contents,
   and set `what.last_move`.
6. If the location changed, call `oldloc:exitfunc(what)`.
7. Then, if the location changed, both are still valid and `what` is still in
   `where`, call `where:enterfunc(what)`.

Moving an object to the location it is already in, with a nonzero `position`,
reorders the contents and calls no verbs.

**Hook errors:** An error raised by a hook propagates out of `move()`, and no
later hook is called. After an error in `:exitfunc` or `:enterfunc` the object
has moved. After an error in `:accept`, the rest of the move is carried out
with the permissions of the `:accept` verb's owner and a false result: the
object does move if that owner is a wizard, and stays where it is otherwise
(Toast `execute.cc` `unwind_stack()`).

**Examples:**
```moo
move(ball, player);           // Pick up ball
move(player, $entrance);      // Teleport player
move(obj, #-1);               // Remove from world
move(obj, obj.location, 1);   // Make it first in its container
```

**Errors:**
- E_TYPE: `what` or `where` is not a numbered object
- E_INVARG: Invalid `what` or `where`, or negative `position`
- E_PERM: Caller does not control `what`, or gave a `position` and does not
  control `where`
- E_NACC: `where:accept` refused (non-wizard caller)
- E_RECMOVE: Moving into self or into an object inside `what`
- E_MAXREC: Calling a hook would exceed the maximum stack depth. The object has
  moved if the hook is `:exitfunc` or `:enterfunc`, and not if it is `:accept`

---

### 5.3 locations (ToastStunt)

**Signature:** `locations(object [, stop [, check_parent]]) → LIST`

**Description:** Returns chain of containers, innermost first. With `stop`,
the walk ends before the first location equal to `stop`, or (when
`check_parent`, a flag argument, is true) the first location that `isa()`
`stop`. A `stop` of `#0` is ignored. `object` and `stop` must be numbered
objects (Toast `objects.cc` `bf_locations()`).

**Examples:**
```moo
// If ball in box in room
locations(ball)          => {#box, #room}
locations(ball, #room)   => {#box}
```

**Errors:**
- E_INVIND: Invalid `object`

---

### 5.4 occupants (ToastStunt)

**Signature:** `occupants(objects [, parent [, player_flag [, inverse]]]) → LIST`

**Description:** Filters a list of objects by parent inheritance and optionally player flag.

**Parameters:**
- `objects`: LIST of objects to filter (must all be valid numbered objects)
- `parent`: OBJ or LIST of OBJs - filter to objects that `isa()` one of these parents
- `player_flag`: Flag argument - if true, only return objects with the player flag set
- `inverse`: Flag argument - if true, invert the parent check (return objects NOT descended from parent)

**Behavior by argument count:**
- 1 arg: returns the objects that have the player flag
- 2 args: filters by parent only; the player flag is not checked
- 3 args: filters by parent, and by player flag if `player_flag` is true
- 4 args: as 3 args, with the parent check inverted if `inverse` is true

The result keeps the order and the duplicates of `objects`.

**Examples:**
```moo
occupants(room.contents)                 // Players in the room
occupants(connected_players(), $prog)    // Connected players descended from $prog
occupants({#10, #20, #30}, $thing)       // Objects in list descended from $thing
occupants(room.contents, $thing, 1)      // Players descended from $thing
occupants({#10, #20}, $thing, 0, 1)      // NOT descended from $thing
```

**Errors:**
- E_TYPE: `objects` is not a list, or `parent` is not an OBJ or a list of OBJs
- E_INVARG: `objects` holds something other than a valid numbered object

**Note:** There is no `contents()` function. Use `object.contents` property to get direct contents.

---

## 6. Player Management

### 6.1 is_player

**Signature:** `is_player(object) → INT`

**Description:** Returns 1 if the object has the player flag, otherwise 0.

**Errors:**
- E_TYPE: Argument is not a numbered object (an anonymous object included)
- E_INVARG: Invalid object

---

### 6.2 set_player_flag

**Signature:** `set_player_flag(object, value) → 0`

**Description:** Sets the player flag if `value` is true and clears it
otherwise. `value` may be of any type. Clearing the flag also disconnects the
player, as `boot_player()` does (Toast `objects.cc` `bf_set_player_flag()`).

**Wizard only.**

**Errors (in the order checked):**
- E_TYPE: `object` is not a numbered object
- E_INVARG: Invalid object
- E_PERM: Caller is not a wizard

---

### 6.3 players

**Signature:** `players() → LIST`

**Description:** Returns list of all objects that have the player flag, in the
order in which the flag was set (Toast `db_objects.cc`
`db_set_object_flag()`, `db_all_users()`).

---

`connected_players()` is documented in `spec/builtins/network.md` §1.1.

---

## 7. Object Information

### 7.1 max_object

**Signature:** `max_object() → OBJ`

**Description:** Returns highest allocated object ID.

**Behavior:**
- Includes recycled objects (returns the highest number in use or recycled, not the highest valid)
- Example: If #1, #2, #3 exist and #3 is recycled, returns #3
- New objects created via `create()` get `max_object() + 1`
- It goes down only through `reset_max_object()` and in the case described in
  §1.1 step 1
- Recycled slots stay counted across a checkpoint and restart: a database
  stores each recycled slot as `#N recycled` and loading recreates it as an
  empty slot, so `max_object()` after a restart still covers recycled slots
  above the highest valid object, and the next `create()` does not reuse
  them (Toast `db_objects.cc` `db_last_used_objid()`,
  `dbpriv_new_recycled_object()`; `db_file.cc` reader). Anonymous objects
  take no object number.

---

### 7.2 reset_max_object (ToastStunt)

**Signature:** `reset_max_object() → 0`

**Description:** Lowers `max_object()` to the highest valid object, so the
numbers of recycled objects above it are used again by `create()` (Toast
`objects.cc` `bf_reset_max_object()`). Returns 0, not the new maximum.

**Wizard only.**

**Errors:**
- E_PERM: Caller is not a wizard

---

### 7.3 recycled_objects (ToastStunt)

**Signature:** `recycled_objects() → LIST`

**Description:** Returns, in ascending order, every object number from `#0`
to `max_object()` that is not a valid object.

**Examples:**
```moo
recycled = recycled_objects();   => {#100, #105, #112}
```

---

### 7.4 next_recycled_object (ToastStunt)

**Signature:** `next_recycled_object([start]) → OBJ | INT`

**Description:** Returns the first object number at or above `start`
(default `#0`), up to `max_object()`, that is not a valid object. `start`
itself is included. Returns the integer 0 if there is none (Toast
`objects.cc` `bf_next_recycled_object()`).

**Examples:**
```moo
first = next_recycled_object();      => #100
next = next_recycled_object(#101);   => #105
```

**Errors:**
- E_INVARG: `start` is negative (any negative object number, not only
  `#-1`) or greater than `max_object()` (conformance
  `builtins/next_recycled_object_negative_start.yaml`)

---

### 7.5 owned_objects (ToastStunt)

**Signature:** `owned_objects(owner) → LIST`

**Description:** Returns, in ascending order, every numbered object owned by
`owner`. Anonymous objects are not listed. No permission is needed.

**Examples:**
```moo
my_objects = owned_objects(player);
wizard_objects = owned_objects(#2);
```

**Errors:**
- E_INVIND: Invalid `owner`

---

### 7.6 locate_by_name (ToastStunt)

**Signature:** `locate_by_name(name [, case_matters]) → LIST`

**Description:** Returns, in ascending order, every valid object whose `name`
contains `name` as a substring. `""` matches every object (Toast `objects.cc`
`locate_by_name_callback()`).

**Wizard only.**

**Parameters:**
- `name`: String to search for
- `case_matters`: Flag argument. If true, the substring match is case-sensitive (default:
  false, case-insensitive)

**Examples:**
```moo
objs = locate_by_name("system");          // Case-insensitive substring search
objs = locate_by_name("System", true);    // Case-sensitive
```

**Errors:**
- E_PERM: Caller is not a wizard

---

### 7.7 object_bytes

**Signature:** `object_bytes(object) → INT`

**Description:** Returns an estimate of the memory used by the object, its
name, verbs, property definitions and property values. Accepts an anonymous
object.

**Wizard only.**

**Errors (in the order checked):**
- E_TYPE: Argument is not an object
- E_INVIND: Invalid object, or a WAIF
- E_PERM: Caller is not a wizard

---

### 7.8 renumber (ToastStunt)

**Signature:** `renumber(object) → OBJ`

**Description:** Moves an object to the lowest object number below its current
one that has no valid object. Returns the new number, or `object` itself when
no lower number is free (Toast `db_objects.cc` `db_renumber_object()`).

**Wizard only.**

**Behavior:**
- The parents and children, location and contents, the `players()` list, and
  the owners of objects, verbs and property slots follow the object to its new
  number.
- Anything that was owned by the new number before the call (left over from a
  recycled object) gets owner `#-1`.
- Nothing else is rewritten: an object number stored in a property value, a
  variable or verb code still names the old number, which is now invalid.
- Anonymous children stay children of the object. An anonymous object that
  has no parent is not reached, so its `.owner` is not updated.
- A WAIF whose class is renumbered loses its class (see `spec/objects.md`
  §10.2).
- A connected player that is renumbered is disconnected like a recycled one: its
  connection still has the old number, which is no longer valid.
- `max_object()` does not change.

**Examples:**
```moo
renumber(#9999)  => #42
```

**Errors (in the order checked):**
- E_TYPE: Argument is not a numbered object
- E_INVARG: Invalid object
- E_PERM: Caller is not a wizard

---

## 8. Anonymous Objects

### 8.1 Creation

```moo
anon = create($thing, 1);              // owner #-1 with anonymous is E_INVARG
```

`anon()` is a debugging builtin that exists only in a server compiled without
`NDEBUG`, so not in a release build; it lets a wizard inspect the server's table
of anonymous children by parent (Toast `objects.cc` `bf_anon()`).

### 8.2 Characteristics

- No object number. `tostr()` and `toliteral()` give `"*anonymous*"`
- Garbage collected when unreferenced (`spec/objects.md` §9.3)
- Written to the database with the values that refer to it, and restored on
  restart
- False in a boolean context
- Never a parent: `create()`, `chparent()` and `chparents()` reject an
  anonymous object as a parent with `E_TYPE`, so an anonymous object has no
  children and never appears in `children()` or `descendants()`
- May itself change parent with `chparent()`, and is recycled with
  `recycle()` (which runs its `:recycle`)
- `add_property()`, `delete_property()`, `set_property_info()`,
  `add_verb()`, `delete_verb()`, `set_verb_info()`, `set_verb_args()`,
  `set_verb_code()`, `verb_args()`, `move()`, `is_player()`,
  `set_player_flag()` and `renumber()` require a numbered object and
  raise `E_TYPE` for an anonymous one. Reading builtins (`properties()`,
  `property_info()`, `verbs()`, `verb_info()`, `verb_code()`,
  `is_clear_property()`) and `clear_property()` accept it.
- Property definitions added to or deleted from an ancestor reach anonymous
  descendants as they reach permanent ones

**Note:** There is no `is_anonymous()` function. Test with
`typeof(obj) == ANON`. Ordering comparisons do not help: `anon < #0` is
`E_TYPE`.

`run_gc()` and `gc_stats()` are documented in `spec/builtins/server.md` §7.

---

## 9. Waif Objects

`spec/objects.md` §10 describes how WAIFs behave.

### 9.1 new_waif

**Signature:** `new_waif() → WAIF`

**Description:** Creates a lightweight object. This builtin is invoked from a
verb: the receiver (`this`) of the calling verb becomes the WAIF class and the current
programmer becomes its owner. Each call creates a distinct reference identity
(Toast `waif.cc` `bf_new_waif()`).

**Properties use ordinary `.` syntax and aliases share mutation:**
```moo
waif_class = create($waif);
add_property(waif_class, ":label", "", {player, ""});
w = waif_class:new();
alias = w;
alias.label = "example";
value = w.label;             => "example"
```

`$waif` and its `new` verb are database conventions. The verb needs only
`return new_waif();`, with `set_task_perms(caller_perms());` before it to make
the caller the owner.

**Errors:**
- `E_INVIND`: The receiver used as the WAIF class is recycled or invalid, is
  `#-1` (as in `eval()`), or is itself a WAIF.
- `E_INVARG`: The receiver is an anonymous object.

---

### 9.2 waif_stats (ToastStunt)

**Signature:** `waif_stats() → MAP`

**Description:** Returns counts of the WAIFs in memory (Toast `waif.cc`
`bf_waif_stats()`). No permission is needed. The keys are:
- `"total"`: the number of WAIFs
- `"pending_recycle"`: the number of unreferenced WAIFs whose `:recycle` has
  not run yet
- each class, as an OBJ: the number of WAIFs of that class. WAIFs found to
  have lost their class are counted under `#-1`

**Examples:**
```moo
waif_stats()   => [#50 -> 2, "pending_recycle" -> 0, "total" -> 2]
```

---

## 10. Error Handling

| Error | Condition |
|-------|-----------|
| E_INVARG | Invalid or recycled object given to most builtins; invalid argument; property name conflict |
| E_INVIND | Invalid or recycled object given to `locations()`, `owned_objects()` or `object_bytes()`; property access or a verb call on one |
| E_PERM | Permission denied |
| E_RECMOVE | Recursive move or recursive parenting |
| E_NACC | Move refused by `:accept` |
| E_QUOTA | Quota exceeded (only with `OWNERSHIP_QUOTA`, §1.1) |
| E_MAXREC | Calling a hook verb would exceed the maximum stack depth |
| E_TYPE | Argument of the wrong type, including an anonymous object where a numbered object is required |
