package vm

import "testing"

func TestSliceMemoAcrossNativeCheckpoint(t *testing.T) {
	source := `
l = {1, 2, 3, 4, 5, 6, 7, 8, 9, 10,
     11, 12, 13, 14, 15, 16, 17, 18, 19, 20,
     21, 22, 23, 24, 25, 26, 27, 28, 29, 30,
     31, 32, 33, 34, 35, 36, 37, 38, 39, 40};
x = l[4..37];
x = l[4..37];
suspend(0);
y = l[4..37];
l[4] = -1;
return {x[1], y[1], l[4], length(y)};
`
	difference, skip := checkpointResumeDifference(t, source, checkpointSuspendedVM, sourceFuzzTicks, false)
	if skip != "" || difference != "" {
		t.Fatalf("difference %q, skip %q; want neither", difference, skip)
	}
}
