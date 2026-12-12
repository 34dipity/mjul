//go:build !windows

package fixture

import _ "embed"

//go:embed fixture.go
var Source string

func Add(a, b int) int { return a + b }
