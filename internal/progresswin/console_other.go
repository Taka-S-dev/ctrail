//go:build !windows

package progresswin

import "os/exec"

// newConsoleCmd は Windows でだけ使う（ほかの OS は端末のプログラムで窓を開く）。
func newConsoleCmd(exe string, args []string) *exec.Cmd { return exec.Command(exe, args...) }
