package main

import (
	"math"
	"testing"
)

// Regression: a pty reporting 0x0 made bare `mach` fail with "terminal
// dimensions must be between 1 and 65535" instead of opening a shell.
func TestTerminalDimensionsDefaultsZeroSize(t *testing.T) {
	for _, tc := range []struct {
		rows, columns         int
		wantRows, wantColumns uint32
	}{
		{0, 0, 24, 80},
		{0, 132, 24, 132},
		{50, 0, 50, 80},
		{-1, -1, 24, 80},
		{40, 120, 40, 120},
		{1 << 20, 1 << 20, math.MaxUint16, math.MaxUint16},
	} {
		rows, columns := terminalDimensions(tc.rows, tc.columns)
		if rows != tc.wantRows || columns != tc.wantColumns {
			t.Errorf("terminalDimensions(%d, %d) = %dx%d, want %dx%d", tc.rows, tc.columns, rows, columns, tc.wantRows, tc.wantColumns)
		}
	}
}
