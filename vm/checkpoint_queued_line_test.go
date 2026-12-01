package vm

import "testing"

func TestCheckpointRetainsQueuedForkExceptionLineAcrossSaves(t *testing.T) {
	cases := []struct {
		name       string
		source     string
		checkpoint checkpointFunc
	}{
		{"repeated queued saves", `for i in [1..3]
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
return 0;`, checkpointSuspendedVM},
		{"same physical line", `fork (0) try except (E_PERM, @{}) endtry return length(1); endfork suspend(0); return 0;`, checkpointSuspendedVM},
		{"comments and blank lines", `fork (0)
  /* source comment */

  try
  except (E_PERM, @{})
  endtry
  return length(1);
endfork
suspend(0);
return 0;`, checkpointSuspendedVM},
		{"nested fork", `fork (0)
  fork (0)
    try
    except (E_PERM, @{})
    endtry
    return length(1);
  endfork
  suspend(0);
endfork
suspend(0);
return 0;`, checkpointSuspendedVMInBarnForm},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			difference, skip := checkpointResumeDifference(t, tc.source, tc.checkpoint, sourceFuzzTicks, false)
			if difference != "" || skip != "" {
				t.Fatalf("difference %q, skip %q; want neither", difference, skip)
			}
		})
	}
}
