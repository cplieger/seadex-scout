package settings

import (
	"bytes"
	"encoding/json"
	"io"
)

// maxPartBytes bounds one part's JSON body.
const maxPartBytes = 64 << 10

// DecodePart decodes data as part name's value, refusing an unknown field,
// a second JSON value or a body over maxPartBytes with *InvalidError, then
// validates it with Validate.
func DecodePart(name PartName, data []byte) (Part, error) {
	malformed := func(msg string) error {
		return &InvalidError{Part: name, Fields: []FieldError{{Code: CodeMalformed, Message: msg}}}
	}
	i := partIndex(name)
	if i < 0 {
		return nil, malformed("no such settings part")
	}
	if len(data) > maxPartBytes {
		return nil, malformed("the body is over 64 KiB")
	}
	p, ok := newPart(i)
	if !ok {
		return nil, malformed("no such settings part")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(p); err != nil {
		return nil, malformed("not a JSON object of the part's fields")
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, malformed("data after the JSON object")
	}
	return Validate(p)
}

func partIndex(name PartName) int {
	for i, n := range Parts() {
		if n == name {
			return i
		}
	}
	return -1
}
