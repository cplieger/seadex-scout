package wire

import (
	"slices"
	"testing"
)

func TestLabelTablesNameEveryCode(t *testing.T) {
	sizes := map[string]int{
		"Verdict": len(verdictLabels), "Action": len(actionLabels), "Arr": len(arrLabels),
		"HiddenReason": len(hiddenReasonLabels), "LastChange": len(lastChangeLabels), "ReleaseNote": len(releaseNoteLabels), "Scope": len(scopeLabels),
	}
	for _, tb := range LabelTables() {
		t.Run(tb.Enum, func(t *testing.T) {
			if n, ok := sizes[tb.Enum]; !ok || n != len(tb.Codes) {
				t.Errorf("%d labels for %d codes", n, len(tb.Codes))
			}
			for i, w := range tb.Words {
				if w == "" {
					t.Errorf("%s has no word", tb.Codes[i])
				}
				if slices.Index(tb.Words, w) != i {
					t.Errorf("%s and %s share the word %q", tb.Codes[slices.Index(tb.Words, w)], tb.Codes[i], w)
				}
			}
		})
	}
	if len(LabelTables()) != len(sizes) {
		t.Errorf("%d tables, want %d", len(LabelTables()), len(sizes))
	}
}
