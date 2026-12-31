// Package callfail tells why a call to another service failed in httpclient's words, the
// same in every app.
package callfail

import (
	"errors"

	"github.com/cplieger/animap/mapread"
	"github.com/cplieger/go/httpclient/v2"
)

// Failure is why one call failed: a sentence for a person and, where one is known, the
// short name of its cause. The zero value is no failure httpclient knows.
type Failure struct {
	Cause    string `json:"cause,omitempty"`
	Sentence string `json:"sentence,omitempty"`
}

// Of is why the call that ended in err failed. It is zero for nil and for an error
// httpclient does not know, such as an answer the app itself could not read, whose own
// reason says more than "the cause is not known".
func Of(err error) Failure {
	if e, ok := errors.AsType[*mapread.StatusError](err); ok { // it has no words of its own
		err = httpclient.NewStatusError(e.Code, 0)
	}
	s := httpclient.Describe(err)
	if s == httpclient.CauseUnknown.Describe() {
		s = ""
	}
	return Failure{Cause: httpclient.CauseWord(err), Sentence: s}
}
