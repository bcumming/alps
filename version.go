// Package alps has the version of alps. The program is in cmd/alps.
package alps

import (
	_ "embed"
	"strings"
)

// A package can only embed files below its own directory, which is why this is
// here and not in cmd/alps.
//
//go:embed VERSION
var version string

// Version is the content of the file VERSION, such as 0.1.0 or 0.1.0-dev.
func Version() string { return strings.TrimSpace(version) }
