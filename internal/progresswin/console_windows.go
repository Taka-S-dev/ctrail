package progresswin

import (
	"os/exec"
	"syscall"
)

// createNewConsole は CreateProcess の CREATE_NEW_CONSOLE。
const createNewConsole = 0x00000010

// newConsoleCmd は exe を新しいコンソールの窓で直接起動するコマンド。cmd.exe を通さないので、
// 引数（ルートのパス）の & や | が命令として読まれることは無い。
func newConsoleCmd(exe string, args []string) *exec.Cmd {
	c := exec.Command(exe, args...)
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNewConsole}
	return c
}
