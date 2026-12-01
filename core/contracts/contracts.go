// Package contracts exposes the versioned data contracts embedded in the
// netfleetd binary. The JSON files remain the canonical source files.
package contracts

import _ "embed"

//go:embed default-probes-v1.json
var DefaultProbesV1 []byte

//go:embed control-api-v1.schema.json
var ControlAPIV1Schema []byte

//go:embed probes-v1.schema.json
var ProbesV1Schema []byte
