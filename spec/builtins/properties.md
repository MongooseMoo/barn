# MOO Property Built-ins

## Overview

Each property builtin takes a fixed number of arguments and raises `E_ARGS`
for any other count. A property name that is not a string, or an `info`
argument that is not a list, is `E_TYPE`. Both are checked before anything in
the error lists below.

An object is "writable by the caller" when the task's permissions are the
object's owner or a wizard, or when the object's `w` flag is set. It is
"readable by the caller" under the same rule with the `r` flag.

Source: Toast `property.cc`, `db_properties.cc`, and `OP_GET_PROP` and
`OP_PUT_PROP` in `execute.cc`.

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

**Errors (in the order checked):**
- E_TYPE: The left side is not an object (numbered, anonymous or WAIF), or the
  name is not a string
- E_INVIND: Invalid object
- E_PROPNF: Property not found
- E_TYPE: Assigning a non-string to `.name` or a non-object to `.owner`
- E_PERM: Not permitted (§6 for built-in properties, §8 for the others)
- E_INVARG: A wizard assigns `.programmer` or `.wizard` of an anonymous object

Properties of a WAIF are described in `spec/objects.md` §10.3.

### 1.2 Name Resolution

Property names are compared case-insensitively by reads, writes and every
property builtin. The first match in this order is used:

1. The built-in property names `name`, `owner`, `programmer`, `wizard`, `r`,
   `w`, `f`, `a`, `location`, `last_move`, `contents`.
2. The object's own property definitions, in definition order.
3. Each ancestor's definitions, in the order `ancestors()` lists the
   ancestors.

A property definition name read from a database keeps every character before
the line's terminating newline, so a trailing carriage return or space is part
of the name and survives later checkpoints.

Conformance: `server/startup_reserved_propname.yaml`,
`server/startup_repeated_ancestor_propname.yaml`,
`server/startup_propdef_trailing_cr.yaml`.

---

## 2. Property Listing

### 2.1 properties

**Signature:** `properties(object) → LIST`

**Description:** Returns the names of the properties defined on the object
(not inherited), in definition order. Anonymous objects are accepted.
Built-in properties (§6) are not listed.

**Examples:**
```moo
properties($thing)   => {"description", "aliases"}
```

**Errors (in the order checked):**
- E_TYPE: Argument is not an object
- E_INVARG: Invalid object, or a WAIF
- E_PERM: Object not readable by the caller

---

## 3. Property Information

### 3.1 property_info

**Signature:** `property_info(object, name) → LIST`

**Description:** Returns `{owner, perms}`: the owner and the permission string
of the property's slot on `object` (§8). Anonymous objects are accepted.

**Permission characters:**
| Char | Meaning |
|------|---------|
| r | Anyone may read the property |
| w | Anyone may write the property |
| c | Each descendant's slot is owned by that descendant's owner (§8.3) |

The returned `perms` string is lowercase in the order `r`, `w`, `c`.

**Examples:**
```moo
property_info($thing, "description")   => {#3, "rw"}
```

**Errors (in the order checked):**
- E_TYPE: `object` is not an object
- E_INVARG: Invalid object, or a WAIF
- E_PROPNF: Property not found, or a built-in property
- E_PERM: Property not readable (§8.1)

---

### 3.2 set_property_info

**Signature:** `set_property_info(object, name, info) → 0`

**Description:** Changes a property's owner and perms, and optionally renames
the property. Returns 0. The new owner and perms apply to the slot on `object`
only (§8); the slots of its descendants keep theirs. A `c` in the new perms
does not change the owner given in `info`.

**Parameters:**
- `object`: Target object (numbered; an anonymous object or a WAIF is
  `E_TYPE`)
- `name`: Property name
- `info`: `{owner, perms}` or `{owner, perms, new_name}`, validated as in
  §3.3

**Rename** (three-element `info`):
- Only the object that defines the property can rename it. For a name the
  object merely inherits, the call is `E_INVARG` and neither the name nor the
  owner or perms change.
- If `new_name` differs from the old name other than by case, it must not
  name a built-in property (in any case) or a property defined on the
  object, any ancestor or any descendant; otherwise the call is `E_INVARG` and
  nothing changes. A change of case alone, or the same name, is allowed.
- The definition keeps its place in `properties()`. Every descendant's slot
  (anonymous descendants included) follows the new name with its value,
  owner, perms and clear state. The old name is then free to define again.
- WAIF values of the class and its descendant classes keep their value for a
  renamed `:` property under the new name (see `spec/objects.md` §10.3).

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
- E_PERM: Property not writable (§8.2), or a non-wizard names an owner
  different from the property's current owner. The `w` flag lets a non-owner
  change the perms while keeping the owner.
- E_INVARG: Rename refused (above)

Conformance: `builtins/verb_prop_builtin_precedence.yaml`,
`builtins/owner_change_permission.yaml`,
`builtins/property_rename_and_numbered_object_checks.yaml`.

---

### 3.3 Property Info Validation

`add_property()` and `set_property_info()` validate `info` the same way:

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

**Description:** Adds a new property definition to the object, at the end of
its `properties()`. Returns 0.

**Parameters:**
- `object`: Target object (numbered; anonymous is `E_TYPE`)
- `name`: Property name. Any string is accepted, including `""` and names with
  spaces or punctuation; a name that is not an identifier is reached with
  `obj.(name)`.
- `value`: Initial value
- `info`: `{owner, perms}`, validated as in §3.3. A three-element info list
  is `E_TYPE`.

**Behavior:**
- The name must not already resolve on the object (a built-in name, or a
  definition on the object or any ancestor) and must not be defined on any
  descendant; otherwise the call is `E_INVARG`.
- The object's own slot holds `value`. Every existing descendant, permanent
  or anonymous (including anonymous children of permanent descendants),
  gets a clear slot that reads through to the inherited value.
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
  other than itself
- E_INVARG: Name already defined (above)

---

### 4.2 delete_property

**Signature:** `delete_property(object, name) → 0`

**Description:** Removes a property definition from the object that defines
it. Returns 0.

**Behavior:**
- Only a definition on the object itself is deleted. A name the object only
  inherits is `E_PROPNF`.
- The slot is removed from the object and from every descendant, permanent
  or anonymous, including descendants that hold their own value. Afterwards
  reading the name on any of them is `E_PROPNF`.
- WAIF values of the class lose their value for a deleted `:` property;
  re-adding the property gives them the class value.

**Examples:**
```moo
parent.x = 10;            // parent defines x
child.x = 99;             // child's own value
delete_property(child, "x");    // E_PROPNF: child does not define x
delete_property(parent, "x");   // removes x from parent and child
```

**Errors (in the order checked):**
- E_TYPE: `object` is not a numbered object
- E_INVARG: Invalid object
- E_PERM: Object not writable by the caller. A missing property on an
  unwritable object is `E_PERM`.
- E_PROPNF: Property not defined on the object, or a built-in property

Conformance: `builtins/delete_property_descendants.yaml`,
`builtins/property_definition_anonymous_descendants.yaml`.

---

## 5. Property Inheritance

### 5.1 clear_property

**Signature:** `clear_property(object, name) → 0`

**Description:** Clears the object's own value of a property, so that it reads
the inherited value. Returns 0. Clearing a property that is already clear
succeeds and changes nothing. The slot keeps its owner and perms. Anonymous
objects are accepted.

**Reading a clear property:**
- The value comes from the parent's slot. If that slot is also clear, the
  search continues with the parent's parent, up to the object that defines the
  property, whose own slot is never clear.
- With several parents, each step goes to the first parent, in parent order,
  that is or descends from the object defining the property. Only that parent
  is followed, even when its own slot is clear and a later parent holds a
  value.

**Writing a clear property:** The object gets its own value and the property is
no longer clear. The parent's value does not change.

**Examples:**
```moo
// x is defined on grandparent
parent.x = 50;
child.x = 7;
grandparent.x = 99;
clear_property(child, "x");     // child.x is now 50
clear_property(parent, "x");    // parent.x and child.x are now 99
child.x = 8;                    // parent.x is still 99
```

**Errors (in the order checked):**
- E_TYPE: `object` is not an object
- E_INVARG: Invalid object, or a WAIF
- E_PROPNF: Property not found
- E_PERM: A built-in property, or the slot is not writable by the caller
- E_INVARG: The object defines the property

---

### 5.2 is_clear_property

**Signature:** `is_clear_property(object, name) → INT`

**Description:** Returns 1 if the property is clear on the object (its value
is inherited), otherwise 0. A built-in property is never clear (returns 0). An
inherited slot that has never been written is clear. Anonymous objects are
accepted.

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
| `.last_move` | MAP | Last move record (§7) | Nobody; set by `move()` |

- Anyone else's assignment is `E_PERM`, and so is every assignment, a wizard's
  included, to `.location`, `.contents` and `.last_move`. The object's `w`
  flag does not help.
- A flag accepts a value of any type and is set when the value is true in the
  sense of an `if` condition. Reading it returns 0 or 1.
- `.owner` may be set to any object number, valid or not.
- An assignment that changes `.wizard` writes `WIZARDED: #<object> by programmer
  #<programmer>` (or `DEWIZARDED: ...`) and a traceback to the server log. An
  assignment that leaves it the same writes nothing.
- Anyone can read all of them. When `$server_options.protect_<name>` is true,
  only a wizard can read `<name>`, and the owner's assignment to `.name`, `.r`,
  `.w`, `.f` or `.a` is refused too; both are `E_PERM`. The option takes effect
  at the next `load_server_options()`.

---

## 7. The `last_move` Record

- `.last_move` is `[]` on a numbered object that has never moved, and otherwise
  `["source" -> previous location, "time" -> time() of the move]`.
- On an anonymous object it is 0.
- While the server runs with the `--clear-move` (`-m`) command-line option it
  is 0 on every object created and on every object loaded from a database of
  version 15 or later, and moves do not change it. Objects loaded from an older
  database have `[]`.

---

## 8. Permission Model

Every object has its own slot for each property it defines or inherits, and
each slot has its own owner and perms. Permission checks use the slot on the
object being accessed, not the definer's slot and not the object's owner.

### 8.1 Read Permission

A property is readable if:
- The caller owns the slot (the owner `property_info()` shows on this object)
- The caller is a wizard
- The slot has the `r` permission

### 8.2 Write Permission

A property is writable if:
- The caller owns the slot
- The caller is a wizard
- The slot has the `w` permission

### 8.3 The `c` Flag

`c` decides who owns a slot when the slot is created:

- by `add_property()`, for the defining object's own slot and for every
  existing descendant, permanent or anonymous: with `c` the slot is owned by
  the owner of the object that holds it, without `c` by the owner named in
  `info`;
- by `create()`, for each slot the new object inherits, and by
  `chparent()`/`chparents()`, for each new slot of the moved object and of its
  descendants: the new slot copies the perms of the same property's slot on
  the parent it is inherited through. If those perms have `c`, it is owned by
  the owner of the object that holds it; otherwise by the owner of the
  parent's slot.

Once created, a slot keeps its owner until `set_property_info()` changes that
slot. Changing an object's `.owner`, or the perms of the property on the
parent, does not change it.

Conformance: `builtins/properties.yaml`,
`builtins/property_definition_anonymous_slot_owner.yaml`.
