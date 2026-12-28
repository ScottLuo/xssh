//go:build windows

package clipboard

// platformAdapters uses PowerShell's clipboard cmdlets. The writer reads the
// complete Unicode payload from stdin; no clipboard text is placed in args.
func platformAdapters(runner Runner) []Adapter {
	return []Adapter{&commandAdapter{
		runner: runner,
		read: Command{
			Name: "powershell",
			Args: []string{"-NoProfile", "-NonInteractive", "-Command", "Get-Clipboard -Raw"},
		},
		write: Command{
			Name: "powershell",
			Args: []string{"-NoProfile", "-NonInteractive", "-Command", "Set-Clipboard -Value ([Console]::In.ReadToEnd())"},
		},
	}}
}
