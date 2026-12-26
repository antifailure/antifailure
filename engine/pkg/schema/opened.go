package schema

// OpenedService names the service a run opens, which is the first web service the
// manifest declares, and is empty when there is none.
//
// The list of pages and the address both ask here. Each used to find a first web
// service of its own, in a list of its own order, and with two web services the pages
// of one could be looked for at the address of the other.
func (m *Manifest) OpenedService() string {
	if m == nil {
		return ""
	}
	for _, s := range m.Services {
		if s.Kind == ServiceWeb {
			return s.Name
		}
	}
	return ""
}
