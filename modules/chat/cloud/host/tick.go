package host

func (s *Signals) SignalTick() {
	select {
	case s.TickWake <- struct{}{}:
	default:
	}
}
