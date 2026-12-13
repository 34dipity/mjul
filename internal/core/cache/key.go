package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"

	"github.com/P4suta/mjul/internal/core/identity"
)

func Key(fields ...string) string {
	digest := sha256.Sum256(identity.EncodeFields(fields...))
	return hex.EncodeToString(digest[:])
}

func Reusable(stored, current []string) bool { return slices.Equal(stored, current) }
