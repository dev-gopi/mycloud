// Package openapi exposes the versioned OpenAPI contract embedded in the API
// binary.
package openapi

import _ "embed"

// Spec is the public REST API contract served at /openapi.yaml.
//
//go:embed openapi.yaml
var Spec []byte
