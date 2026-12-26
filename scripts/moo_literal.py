"""Parse the literals toliteral() writes, WAIFs and anonymous objects included."""

from __future__ import annotations

import re


class LiteralError(ValueError):
    pass


_ATOM = re.compile(r'"(?:[^"\\]|\\.)*"|#-?\d+|\*anonymous\*|E_[A-Z_]+|true|false|'
                   r'-?(?:\d+\.?\d*(?:[eE][-+]?\d+)?|inf|nan)', re.S)


def parse_literal(text: str):
    """A MOO value as toliteral() or eval prints it, as nested tuples:
    ("list", items), ("map", ((key, value), ...)), ("waif", class, owner), or
    ("atom", spelling). Raises LiteralError on anything else."""
    pos = 0

    def skip(token: str):
        nonlocal pos
        if not text.startswith(token, pos):
            raise LiteralError(f"expected {token!r} at {pos}")
        pos += len(token)

    def value():
        nonlocal pos
        if text.startswith("[[class = ", pos):
            skip("[[class = ")
            cls = value()
            skip(", owner = ")
            owner = value()
            skip("]]")
            return ("waif", cls, owner)
        if text.startswith("{", pos):
            skip("{")
            items = []
            while not text.startswith("}", pos):
                if items:
                    skip(", ")
                items.append(value())
            skip("}")
            return ("list", tuple(items))
        if text.startswith("[", pos):
            skip("[")
            entries = []
            while not text.startswith("]", pos):
                if entries:
                    skip(", ")
                key = value()
                skip(" -> ")
                entries.append((key, value()))
            skip("]")
            return ("map", tuple(entries))
        m = _ATOM.match(text, pos)
        if not m or not m.group(0):
            raise LiteralError(f"no value at {pos}")
        pos = m.end()
        return ("atom", m.group(0))

    result = value()
    if pos != len(text):
        raise LiteralError(f"trailing text at {pos}")
    return result
