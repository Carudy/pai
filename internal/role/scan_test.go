package role

import (
	"strings"
	"testing"

	"github.com/Carudy/pai/internal/chat"
	"github.com/Carudy/pai/internal/tool"
)

// Scan's output is bounded by bytes, not only by match and context counts. limit
// and context bound lines; 100 matches with 10 context lines each is thousands of
// raw file lines, and scan was the one observation-producing tool with no cap.
func TestRenderScanAppliesTheByteBudget(t *testing.T) {
	big := strings.Repeat("x", 500)
	hits := make([]tool.ScanHit, 0, 100)
	for i := 0; i < 100; i++ {
		before := make([]string, 10)
		after := make([]string, 10)
		for j := range before {
			before[j], after[j] = big, big
		}
		hits = append(hits, tool.ScanHit{File: "a.go", Line: i + 1, Text: big, Before: before, After: after})
	}
	res := tool.ScanResult{Program: "rg", Hits: hits, Files: 1}

	out := renderScan(res, "pattern", chat.Truncate{MaxBytes: 4000, HeadLines: 80, TailLines: 40})
	if len(out) > 12000 {
		t.Fatalf("scan output is %d bytes; the budget was not applied", len(out))
	}
	if !strings.Contains(out, "[scan result]") {
		t.Error("the header must survive the cut")
	}
}
