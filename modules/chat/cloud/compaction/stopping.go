package compaction

func (s *Service) RetryStopping() {
	s.mu.Lock()
	readyContexts := make(map[string]string)
	for operation, conversation := range s.stoppingContexts {
		if s.contextCancels[operation] == nil {
			readyContexts[operation] = conversation
		}
	}
	s.mu.Unlock()
	for operation, conversation := range readyContexts {
		s.SettleStoppingContext(conversation, operation)
	}
}
