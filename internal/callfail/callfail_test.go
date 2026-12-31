package callfail_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/cplieger/animap/mapread"
	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/seadex-scout/internal/callfail"
)

func TestOf(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want callfail.Failure
	}{
		"no error":              {nil, callfail.Failure{}},
		"a status":              {fmt.Errorf("fetch: %w", httpclient.NewStatusError(503, 0)), callfail.Failure{Sentence: httpclient.NewStatusError(503, 0).Describe()}},
		"a status of GitHub's":  {fmt.Errorf("release: %w", &mapread.StatusError{Code: 500}), callfail.Failure{Sentence: httpclient.NewStatusError(500, 0).Describe()}},
		"a deadline":            {context.DeadlineExceeded, callfail.Failure{Cause: "timeout", Sentence: httpclient.CauseTimeout.Describe()}},
		"an error of the app's": {errors.New("window too large"), callfail.Failure{}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := callfail.Of(tc.err); got != tc.want {
				t.Errorf("Of(%v) = %+v, want %+v", tc.err, got, tc.want)
			}
		})
	}
}
