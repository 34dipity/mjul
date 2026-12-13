//go:build soundness

package fixture

import (
	"fmt"
	"testing"
)

func TestDescribe(t *testing.T) { t.Log(fmt.Sprintf("%s", 1)) }
