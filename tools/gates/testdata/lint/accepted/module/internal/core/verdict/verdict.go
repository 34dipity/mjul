package verdict

import (
	"strings"
	"time"
)

type Verdict int

const (
	Killed Verdict = iota
	Survived
)

func Name(v Verdict) string {
	switch v {
	case Killed:
		return strings.ToLower("Killed")
	case Survived:
		return strings.ToLower("Survived")
	}
	return ""
}

func Limit(d time.Duration) time.Duration { return 2 * d }
