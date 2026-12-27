package arrwatch

import (
	"fmt"
	"slices"
	"testing"

	"github.com/cplieger/arrapi/v4"
)

// TestStepMessages pins step_message: the queue item's status
// lines as the arr sent them, at most 10, a group with no lines kept by its
// title.
func TestStepMessages(t *testing.T) {
	var twelve []string
	for i := range 12 {
		twelve = append(twelve, fmt.Sprintf("line %d", i))
	}
	cases := []struct {
		name   string
		groups []arrapi.StatusMessage
		want   []string
	}{
		{name: "no message", want: nil},
		{name: "one group's lines", groups: []arrapi.StatusMessage{{Title: "Show - 01.mkv", Messages: []string{"Not an upgrade", "Sample"}}}, want: []string{"Not an upgrade", "Sample"}},
		{name: "a group with no lines", groups: []arrapi.StatusMessage{{Title: "No files found are eligible for import"}}, want: []string{"No files found are eligible for import"}},
		{name: "past ten lines", groups: []arrapi.StatusMessage{{Title: "a", Messages: twelve[:6]}, {Title: "b", Messages: twelve[6:]}}, want: twelve[:10]},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := stepMessages(tc.groups); !slices.Equal(got, tc.want) {
				t.Errorf("stepMessages = %q, want %q", got, tc.want)
			}
		})
	}
}
