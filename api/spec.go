// Package api embeds the OpenAPI contract.
package api

import _ "embed"

// Spec is the OpenAPI 3.0 document served at /openapi.yaml and used by the
// contract tests to validate every request and response.
//
//go:embed openapi.yaml
var Spec []byte
