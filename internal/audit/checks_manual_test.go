package audit

import "testing"

func TestManualLinesUnderTheirBlocks(t *testing.T) {
	seen := map[Block]bool{}
	for _, r := range checkManual(newEnv(t, t.TempDir(), nil)) {
		if r.Status != Manual {
			t.Errorf("not manual: %+v", r)
		}
		seen[r.Block] = true
	}
	for _, b := range []Block{Block2, Block3, Block4, Block6, Block7, Block8, Block9, Block10, Block11, Submission} {
		if !seen[b] {
			t.Errorf("no manual line for %s", b.Title())
		}
	}
}
