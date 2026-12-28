//go:build darwin

package clipboard

// platformAdapters preserves the macOS clipboard through pbpaste/pbcopy.
func platformAdapters(runner Runner) []Adapter {
	return []Adapter{&commandAdapter{
		runner: runner,
		read: Command{
			Name: "pbpaste",
		},
		write: Command{
			Name: "pbcopy",
		},
	}}
}
