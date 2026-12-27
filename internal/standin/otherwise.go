package standin

import "net/url"

// Otherwise sets f to answer the requests to the Permit API and the PDP that no Answer matches,
// for a caller who cannot name every path beforehand. Their credential still has to be one that
// the service takes. When f returns false, the request fails as one that nothing expects. path is
// escaped, as it was sent. f must not call a method of s.
func (s *Services) Otherwise(
	f func(service Service, method, path string, query url.Values, body string) (Answer, bool),
) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.otherwise = f
}
