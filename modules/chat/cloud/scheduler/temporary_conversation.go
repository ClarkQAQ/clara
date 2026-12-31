package scheduler

func (s *Service) CancelTurns(turns []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, turn := range turns {
		if cancel := s.active[turn]; cancel != nil {
			cancel()
		}
	}
}
