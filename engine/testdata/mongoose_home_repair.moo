repaired = {};
for p in (players())
  if (ticks_left() < 100000)
    suspend(0);
  endif
  try
    h = `p.home ! E_PROPNF => $nothing';
  except error (E_INVIND)
    raise(error[1], error[2], {"home read", p, valid(p), error});
  endtry
  if (typeof(h) == OBJ && valid(h) && h != $player_start && !`h:accept(p) ! E_VERBNF => 0' && $player_start:accept(p))
    p.home = $player_start; repaired = {@repaired, p};
  endif
endfor
return {length(repaired), repaired};
