package actweight

// Family is the family of a command, read with the text of its here-documents. Only tests use it.
func Family(cmd, workdir string) (string, bool) {
	name, _, ok := family(weighed(cmd, workdir))
	return name, ok
}

// OldNormalize is PreviousNormalize without the here-document case. Only tests use it.
func OldNormalize(cmd, workdir string) (string, bool) {
	return joined(weighed(cmd, workdir))
}
