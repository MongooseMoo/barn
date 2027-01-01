# MOO Property Built-ins

## Overview

Functions for managing object properties.

All of them take a fixed number of arguments and raise `E_ARGS` for any other
count. A property name that is not a string, or an `info` argument that is not
a list, is `E_TYPE`. Both are checked before anything in the error lists below
(Toast `property.cc` `register_property()`).

"Writable by the caller" for an object means that the task's permissions are
the object's owner or a wizard, or that the object's `w` flag is set;
"readable" is the same with the `r` flag (Toast `db_objects.cc`
`db_object_allows()`).

---

## 1. Property Access

### 1.1 Direct Access

```moo
obj.property_name         // Read property
obj.property_name = val   // Write property
obj.(expr)                // Dynamic name read
obj.(expr) = val          // Dynamic name write
```

**Examples:**
```moo
player.name               => "Alice"
player.name = "Bob";
propname = "score";
player.(propname)         => 100
```

An assignment returns the assigned value.

**Errors (in the order checked; Toast `execute.cc`, `OP_GET_PROP` and
`OP_PUT_PROP`):**
- E_TYPE: The left side is not an object (numbered, anonymous or WAIF), or the
  name is not a string
- E_INVIND: Invalid object
- E_PROPNF: Property not found
- E_TYPE: Assigning a non-string to `.name` or a non-object to `.owner`
- E_PERM: Not permitted (§6 for built-in properties, §8 for the others)
- E_INVARG: A wizard assigns `.programmer` or `.wizard` of an anonymous object

Properties of a WAIF are described in `spec/objects.md` §10.3.

### 1.2 Name Resolution

Property names are compared case-insensitively everywhere (reads, writes and
every property builtin). A name is resolved in this order (Toast
`db_properties.cc` `db_find_property()`):

1. The built-in property names `name`, `owner`, `programmer`, `wizard`, `r`,
   `w`, `f`, `a`, `location`, `last_move`, `contents`, in any case.
2. The object's own property definitions, in definition order.
3. Each ancestor's definitions, in ancestor order.

The first matching slot wins. A loaded database can give an object a
definition whose name an ancestor also defines; the object's own definition
is then found first (conformance
`server/startup_repeated_ancestor_propname.yaml`).

A property definition name read from a database keeps every character but
the line's terminating newline, so a trailing carriage return is part of the
name and survives later checkpoints (conformance
`server/startup_propdef_trailing_cr.yaml`).

---

## 2. Property Listing

### 2.1 properties

**Signature:** `properties(object) → LIST`

**Description:** Returns the names of the properties defined on the object
(not inherited), in definition order. Deleting a definition removes its name
(matched case-insensitively) and a later `add_property()` appends at the end,
so deleting and re-adding a name moves it to the end. Anonymous objects are
accepted.

**Examples:**
```moo
properties($thing)   => {"description", "aliases", ...}
```

Built-in properties (§6) are never listed.

**Errors:**
- E_TYPE: Argument is not an object
- E_INVARG: Invalid object, or a WAIF
- E_PERM: Object not readable by the caller

---

## 3. Property Information

### 3.1 property_info

**Signature:** `property_info(object, name) → LIST`

**Description:** Returns property metadata.

**Returns:** `{owner, perms}` where:
- `owner`: Object that owns the property
- `perms`: Permission string (see valid formats below)

**Permission characters:**
| Char | Meaning |
|------|---------|
| r | Readable |
| w | Writable |
| c | Each descendant's slot is owned by that descendant's owner (§8.3) |

The returned `perms` string is lowercase in the order `r`, `w`, `c`.

**Examples:**
```moo
property_info($thing, "description")   => {#3, "rw"}
```

**Errors (in the order checked):**
- E_TYPE: `object` is not an object
- E_INVARG: Invalid object, or a WAIF
- E_PROPNF: Property not found, or a built-in property (name, owner,
  location, contents, etc.); built-in properties have no owner or perms
- E_PERM: Property not readable

Anonymous objects are accepted.

---

### 3.2 set_property_info

**Signature:** `set_property_info(object, name, info) → 0`

**Description:** Changes property metadata, and optionally renames the
property. Returns 0. The new owner and perms apply to the slot on `object`
only (§8); the slots of its descendants keep theirs, and `c` in the new perms
does not change the owner given in `info`.

**Parameters:**
- `object`: Target object (numbered; an anonymous object or a WAIF is
  `E_TYPE`)
- `name`: Property name
- `info`: `{owner, perms}` or `{owner, perms, new_name}`, validated as in
  §3.3

**Rename** (three-element `info`, Toast `db_properties.cc`
`db_rename_propdef()`):
- Only the object that defines the property can rename it. For a name the
  object merely inherits, the call is `E_INVARG` and nothing changes (not
  even the owner or perms).
- If `new_name` differs from the old name other than by case, it must not
  name a built-in property (in any case) or a property defined on the
  object, any ancestor or any descendant; otherwise `E_INVARG` and nothing
  changes. A change of case alone, or the same name, is allowed.
- The definition keeps its place in `properties()`. Every descendant's slot
  (anonymous descendants included) follows the new name with its value,
  owner, perms and clear state. The old name is then free to define again.
- WAIF values of the class and its descendant classes keep their value for a
  renamed `:` property under the new name (see `spec/objects.md` §10.3).
- The new owner and perms from the same call are applied after the rename.

**Examples:**
```moo
set_property_info(obj, "secret", {player, "r"});
set_property_info(obj, "old", {player, "rw", "new"});   // rename
```

**Errors (in the order checked):**
- E_TYPE: `object` is not a numbered object
- E_INVARG: Invalid object
- E_TYPE / E_INVARG: Bad `info` (§3.3), checked before the property is
  looked up
- E_PROPNF: Property not found, or built-in
- E_PERM: Property not writable (not the property owner, not a wizard, and
  no `w` flag), or a non-wizard names an owner different from the
  property's current owner. The `w` flag lets a non-owner change the perms
  while keeping the owner.
- E_INVARG: Rename refused (above)

(Toast `property.cc` `set_prop_info()`; conformance
`builtins/verb_prop_builtin_precedence.yaml`,
`builtins/owner_change_permission.yaml`,
`builtins/property_rename_and_numbered_object_checks.yaml`.)

---

### 3.3 Property Info Validation

`add_property()` and `set_property_info()` validate `info` the same way
(Toast `property.cc` `validate_prop_info()`):

1. It must be a list of two or three elements, `{OBJ, STR}` or
   `{OBJ, STR, STR}`; any other shape or element type (including an
   anonymous object as owner, or a bare perms string) is `E_TYPE`.
2. The owner must be valid, else `E_INVARG`.
3. Each perms character must be `r`, `w` or `c`, in either case and in any
   order and combination (`""`, `"c"`, `"rc"`, `"cwr"` are all valid); any
   other character is `E_INVARG`.

---

## 4. Property Management

### 4.1 add_property

**Signature:** `add_property(object, name, value, info) → 0`

**Description:** Adds a new property definition to the object. Returns 0.

**Parameters:**
- `object`: Target object (numbered; anonymous is `E_TYPE`)
- `name`: Property name. Any string is accepted, including `""` and names with
  spaces or punctuation; a name that is not an identifier is reached with
  `obj.(name)`.
- `value`: Initial value
- `info`: `{owner, perms}`, validated as in §3.3. A three-element info list
  is `E_TYPE`.

**Behavior** (Toast `db_properties.cc` `db_add_propdef()`):
- The name must not already resolve on the object (a built-in name, or a
  definition on the object or any ancestor) and must not be defined on any
  descendant; otherwise `E_INVARG`.
- The definition is appended to the object's `properties()`.
- The object's own slot holds `value`. Every existing descendant, permanent
  or anonymous (including anonymous children of permanent descendants),
  gets a clear slot that reads through to the inherited value.
- Slot owner: without `c`, every slot is owned by `owner`. With `c`, each
  slot is owned by the owner of the object holding it, including the
  defining object's own slot (§8.3).
- WAIF values of the class keep the values they already hold.

**Examples:**
```moo
add_property(obj, "secret", "", {player, "r"});
```

**Errors (in the order checked):**
- E_TYPE / E_INVARG: Bad `info` (§3.3)
- E_TYPE: `info` has a third element, or `object` is not a numbered object
- E_INVARG: Invalid object
- E_PERM: Object not writable by the caller, or a non-wizard names an owner
  other than itself (checked before the name clash)
- E_INVARG: Name already defined (above)

---

### 4.2 delete_property

**Signature:** `delete_property(object, name) → 0`

**Description:** Removes a property definition from the object that defines
it. Returns 0.

**Behavior details** (Toast `db_properties.cc` `db_delete_propdef()`):
- Only a definition on the object itself is deleted, found by a
  case-insensitive name match. A name the object only inherits is
  `E_PROPNF`; deleting cannot remove a child's override of an inherited
  property.
- The slot is removed from the object and from every descendant, permanent
  or anonymous, including descendants that had written their own value in
  this or an earlier task. Afterwards reading the name on any of them is
  `E_PROPNF` (unless another definition of it is inherited).
- WAIF values of the class lose their value for a deleted `:` property;
  re-adding the property gives them the class value.

**Examples:**
```moo
delete_property(obj, "temporary");  // Remove defined property

parent.x = 10;            // parent defines x
child.x = 99;             // child's override
delete_property(child, "x");    // E_PROPNF: child does not define x
delete_property(parent, "x");   // removes x from parent and child
```

**Errors (in the order checked):**
- E_TYPE: `object` is not a numbered object
- E_INVARG: Invalid object
- E_PERM: Object not writable by the caller (checked before the lookup, so a
  missing property on an unwritable object is `E_PERM`)
- E_PROPNF: Property not defined on the object

(Conformance `builtins/delete_property_descendants.yaml`,
`builtins/property_definition_anonymous_descendants.yaml`,
`builtins/properties.yaml:delete_property_missing_on_unwritable_object_checks_permission_first`.)

---

## 5. Property Inheritance

### 5.1 clear_property

**Signature:** `clear_property(object, name) → 0`

**Description:** Clears the object's value of a property, so that it reads
the inherited value. Returns 0.

**Semantics:**
- Property still exists on object but has no local value
- Reading searches up the parent chain for a non-clear value
- Useful for "resetting" to default

**Multi-level inheritance:**
- If parent's property is also clear, search continues to grandparent
- Continues recursively until a non-clear value is found (the definer's slot
  is never clear, so the search always ends there at the latest)
- With several parents, each step goes to the first parent, in parent order,
  that is or descends from the object defining the property. Only that parent
  is followed, even when its own slot is clear and a later parent holds a
  value (Toast `db_properties.cc` `db_find_property()`).

**Writing to clear properties:**
- Writing to a clear property sets a local value (un-clears it)
- The property now has its own value instead of inheriting
- Does not write through to parent

**Idempotency:**
- Calling `clear_property()` on an already-clear property succeeds silently (no-op)

**Definer:** The object that defines the property cannot clear it: its slot
always holds a value, and `clear_property()` there is `E_INVARG`.

Clearing changes only the value; the slot keeps its owner and perms.
Anonymous objects are accepted.

**Examples:**
```moo
// Simple clear (description defined on an ancestor of obj)
obj.description = "Custom";
clear_property(obj, "description");
// obj.description now returns parent's value

// Multi-level clear (x defined on grandparent)
grandparent.x = 99;
clear_property(parent, "x");    // parent.x inherits from grandparent
clear_property(child, "x");     // child.x inherits through parent to grandparent
child.x  => 99

// Writing to clear property
obj.description = "New";  // Un-clears, sets local value

// Idempotent
clear_property(obj, "prop");
clear_property(obj, "prop");  // Succeeds, no error
```

**Errors (in the order checked, Toast `property.cc` `bf_clear_prop()`):**
- E_TYPE: `object` is not an object
- E_INVARG: Invalid object, or a WAIF
- E_PROPNF: Property not found (looked up before any permission check)
- E_PERM: A built-in property, or the slot is not writable by the caller
- E_INVARG: The object defines the property

---

### 5.2 is_clear_property

**Signature:** `is_clear_property(object, name) → INT`

**Description:** Returns 1 if the property is clear on the object (its value
is inherited), otherwise 0. A built-in property is never clear (returns 0). An
inherited slot that has never been written is clear, including the slot every
existing descendant gets from `add_property()` on an ancestor.

**Examples:**
```moo
is_clear_property(obj, "name")          => 0  (built-in)
is_clear_property(obj, "description")   => 1  (inheriting)
```

**Errors (in the order checked):**
- E_INVARG: `object` is not an object (unlike the other property builtins,
  which raise `E_TYPE`), is invalid, or is a WAIF
- E_PROPNF: Property not found
- E_PERM: Property (not built-in) not readable

---

## 6. Built-in Properties

Every numbered or anonymous object has these properties:

| Property | Type | Description | Assigned by |
|----------|------|-------------|-------------|
| `.name` | STR | Object name | Owner, unless the object is a player; wizard |
| `.owner` | OBJ | Object owner | Wizard |
| `.location` | OBJ | Container | Nobody; changed by `move()` |
| `.contents` | LIST | Contained objects | Nobody; changed by `move()` |
| `.programmer` | INT | Programmer flag (0 or 1) | Wizard |
| `.wizard` | INT | Wizard flag (0 or 1) | Wizard |
| `.r` | INT | Read flag (0 or 1) | Owner, wizard |
| `.w` | INT | Write flag (0 or 1) | Owner, wizard |
| `.f` | INT | Fertile flag (0 or 1) | Owner, wizard |
| `.a` | INT | Anonymous flag (0 or 1): children of this object may be anonymous | Owner, wizard |
| `.last_move` | MAP | Last move record | Nobody; set by `move()` |

- Anyone else's assignment is `E_PERM`, and so is every assignment, a wizard's
  included, to `.location`, `.contents` and `.last_move`. The object's `w`
  flag does not help. (Toast `execute.cc`, `OP_PUT_PROP`.)
- A flag accepts a value of any type and is set when the value is true in the
  sense of an `if` condition. Reading it returns 0 or 1.
- `.owner` may be set to any object number, valid or not.
- An assignment that changes `.wizard` writes `WIZARDED: #<object> by programmer
  #<programmer>` (or `DEWIZARDED: ...`) and a traceback to the server log.
- `.last_move` is `[]` on an object that has never moved, and otherwise
  `["source" -> previous location, "time" -> time() of the move]`. On an
  anonymous object it is 0. While the server runs with the `--clear-move` (`-m`)
  command-line option it is 0 on every object created, and on every object
  loaded from a database of version 15 or later; older databases give `[]`.
- Anyone can read all of them. When
  `$server_options.protect_<name>` is true (default false; cached, see
  `load_server_options()` in `spec/builtins/server.md`), only a wizard can
  read `<name>`, and the owner's assignment to `.name`, `.r`, `.w`, `.f` or
  `.a` is refused too; both are `E_PERM`. (Toast `execute.cc`
  `bi_prop_protected()`.)

Built-in names are matched in any case and take precedence over any defined
property (§1.2). They cannot be defined, renamed to, cleared (`E_PERM`), or
queried with `property_info()` (`E_PROPNF`).

---

## 7. Error Handling

| Error | Condition |
|-------|-----------|
| E_TYPE | Object argument of the wrong type (an anonymous object where a numbered one is required), or a malformed info list |
| E_INVARG | Invalid object; bad perms character or invalid owner; name clash |
| E_PROPNF | Property not found, or a built-in property given to `property_info()`, `set_property_info()` or `delete_property()` |
| E_PERM | Permission denied |

The property builtins report an invalid object as `E_INVARG`; direct access
(`obj.name`) reports it as `E_INVIND`.

---

## 8. Permission Model

Every object carries its own slot for each property it defines or inherits,
and each slot has its own owner and perms. Permission checks use the slot on
the object being accessed (Toast `db_properties.cc` `db_property_allows()`),
not the definer's slot and not the object's owner.

### 8.1 Read Permission

Property readable if:
- Caller owns the slot (the property owner shown by `property_info()` on
  this object)
- Caller is wizard
- The slot has 'r' permission

### 8.2 Write Permission

Property writable if:
- Caller owns the slot
- Caller is wizard
- The slot has 'w' permission

`set_property_info()` needs write permission on the slot; a non-wizard may
not change the owner (§3.2).

### 8.3 The `c` Flag

`c` decides who owns the slots a definition creates on objects other than
the one named in `info`. The rule is applied only when a slot is created:

- by `add_property()`, for the defining object's own slot and for every
  existing descendant, permanent or anonymous: with `c` the slot is owned by
  the owner of the object that holds it, without `c` by the owner named in
  `info` (Toast `db_properties.cc` `insert_prop2()`);
- by `create()`, for each slot the new object inherits, and by
  `chparent()`/`chparents()`, for each new slot of the moved object and of its
  descendants: the new slot copies the perms of the same property's slot on
  the parent it is inherited through. If those perms have `c`, it is owned by
  the owner of the object that holds it; otherwise by the owner of the
  parent's slot (Toast `db_properties.cc` `relayout_properties()`).

Once created, a slot keeps its owner until `set_property_info()` changes that
slot. Changing an object's `.owner`, or the perms of the property on the
parent, does not.

(Conformance `builtins/properties.yaml:chown_flag_*`,
`builtins/property_definition_anonymous_slot_owner.yaml`.)
