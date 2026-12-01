package cli

import (
	"os"
	"syscall"
)

// isNullDevice は f が端末でない文字デバイス（NUL など）か。Windows では、NUL へ向けた
// 出力も文字デバイスとして見えるので、コンソールのモードを読めるか（本物のコンソールか）で
// 分ける。os.SameFile で NUL と比べてはいけない: コンソールも NUL もファイルの番号を
// 持たないので、同じものと見えてしまう。
func isNullDevice(f *os.File, _ os.FileInfo) bool {
	var mode uint32
	return syscall.GetConsoleMode(syscall.Handle(f.Fd()), &mode) != nil
}
