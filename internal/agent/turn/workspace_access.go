package turn

func (j Job) RemoteWorkspaceAllowed() bool {
	return j.Kind == "clara" || j.Kind == "ordinary"
}
