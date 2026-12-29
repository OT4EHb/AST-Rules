package plugins

import "embed"

// Embedded contains the language and DSL plugins shipped with the CLI.
//go:embed lang dsl
var Embedded embed.FS
