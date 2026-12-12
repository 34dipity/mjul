package schedule

type Phase uint8

const (
	Queued Phase = iota
	Running
	Completed
	Interrupted
)

type Ledger struct {
	phases        []Phase
	active, limit int
}

func New(n, limit int) *Ledger      { return &Ledger{phases: make([]Phase, n), limit: limit} }
func (l *Ledger) State(i int) Phase { return l.phases[i] }
func (l *Ledger) Active() int       { return l.active }
func (l *Ledger) Start(i int) bool {
	if l.phases[i] != Queued || l.active >= l.limit {
		return false
	}
	l.phases[i] = Running
	l.active++
	return true
}
func (l *Ledger) Finish(i int) bool {
	if l.phases[i] != Running {
		return false
	}
	l.phases[i] = Completed
	l.active--
	return true
}
func (l *Ledger) Interrupt(i int) bool {
	switch l.phases[i] {
	case Completed, Interrupted:
		return false
	case Running:
		l.active--
	case Queued:
	}
	l.phases[i] = Interrupted
	return true
}
