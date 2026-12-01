package vm

import "testing"

func TestCheckpointRetainsQueuedForkExceptionLineAcrossSaves(t *testing.T) {
	const source = `for i in [1..3]
  fork (0)
    try
      ;
      ;
    except (E_ARGS)
      fork (0)
        return 42;
      endfork
    except (E_PERM, @{})
    endtry
    return length(i);
  endfork
  suspend(0);
endfor
return 0;`
	difference, skip := checkpointResumeDifference(t, source, checkpointSuspendedVM, sourceFuzzTicks, false)
	if difference != "" || skip != "" {
		t.Fatalf("difference %q, skip %q; want neither", difference, skip)
	}
}
