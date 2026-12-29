package market

import _ "embed"

// The bundled example uses an isolated, offline-only source. Its private
// key is not distributed. New examples can be signed with a new key.
//
//go:embed example.json
var Example string

func ExampleSource() Source {
	return Source{ID: "example", Key: "ca95e9a4131509a1840bc94ff8dd8fc0da82ee4178d024ef3ae21da326d354bb"}
}
