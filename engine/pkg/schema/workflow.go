package schema

const OpenStartPage = "Open the start page."

// OpensStartPage is the task init writes before anyone adds an expectation.
func (w Workflow) OpensStartPage() bool {
	return w.Description == OpenStartPage && len(w.Expect) == 0 && len(w.Personas) == 0 &&
		(w.Surface == "" || w.Surface == SurfaceWeb)
}

// DefaultWorkflowPersona remembers which tasks did not ask for a user.
func (m *Manifest) DefaultWorkflowPersona(w *Workflow) {
	if m.declared != nil {
		m.declared["workflows."+w.Name+".persona"] = false
	}
	w.Persona = m.Personas[0].Name
}

// AskedForPersona distinguishes the first user from an explicit choice of that user.
func (m *Manifest) AskedForPersona(w Workflow) bool {
	explicit, recorded := m.declared["workflows."+w.Name+".persona"]
	return w.Persona != "" && (!recorded || explicit)
}
