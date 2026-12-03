package agent

import "clara/pkg/tool"

func (s *Service) webTools() []tool.Tool {
	if s.WebSearch == nil {
		return nil
	}
	return s.WebSearch.Tools(s.WebFetchEnabled)
}
