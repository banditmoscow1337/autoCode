package ir

import "github.com/banditmoscow1337/autoCode/internal/strictjson"

// Decode validates the complete declared representation before normalization.
func Decode(data []byte) (*Program, error) {
	var spec ProgramSpec
	if err := strictjson.Decode(data, &spec); err != nil {
		return nil, fail(EncodingError, "json", "%v", err)
	}
	return New(spec)
}
