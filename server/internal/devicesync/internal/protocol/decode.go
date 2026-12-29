package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

// Decode rejects extra fields and trailing JSON on both paired and unpaired requests.
func Decode(raw []byte, value any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(value); err != nil || dec.Decode(new(any)) != io.EOF {
		return errors.New("invalid_request")
	}
	return nil
}
