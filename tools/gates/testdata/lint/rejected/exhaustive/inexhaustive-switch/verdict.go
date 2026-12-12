package verdict

type Verdict int

const (
	Killed Verdict = iota
	Survived
	Timeout
)

func Name(v Verdict) string {
	switch v {
	case Killed:
		return "killed"
	case Survived:
		return "survived"
	default:
		return ""
	}
}
