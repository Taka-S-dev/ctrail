// Package progresswin opens a new terminal window that shows the progress of an index build
// (`ctrail status --watch --until-done`), so a person can see what an agent's build is doing
// without typing anything. It is best effort: when no window can be opened, nothing happens.
package progresswin

import (
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// Disabled は窓を開かない理由を返す（開いてよければ ""）。
//   - 環境変数 CTRAIL_PROGRESS_WINDOW が 0 / off / false / no
//   - ルートの .ctrail/config.json の "progress_window": false
//   - テストの中、CI の中、SSH の先、画面の無い Linux
func Disabled(root string) string {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("CTRAIL_PROGRESS_WINDOW"))) {
	case "0", "off", "false", "no":
		return "CTRAIL_PROGRESS_WINDOW is off"
	}
	if testing.Testing() {
		return "running under go test"
	}
	if os.Getenv("CI") != "" {
		return "running in CI"
	}
	if runtime.GOOS != "windows" && (os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "") {
		return "running over SSH"
	}
	if runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return "no display"
	}
	if configOff(root) {
		return `"progress_window": false in .ctrail/config.json`
	}
	return ""
}

// configOff は .ctrail/config.json が窓を止めているか。"progress_window" は JSON の false の
// ほか、引用符の付いた "false"、"off"、"no"、"0" も止める（書き方の違いで窓が開かないように）。
// 設定の残りが壊れていても、この鍵だけは読む。
func configOff(root string) bool {
	data, err := os.ReadFile(filepath.Join(root, ".ctrail", "config.json"))
	if err != nil {
		return false
	}
	var cfg struct {
		ProgressWindow json.RawMessage `json:"progress_window"`
	}
	if json.Unmarshal(data, &cfg) != nil || cfg.ProgressWindow == nil {
		return false
	}
	on, ok := search.ConfigBool(cfg.ProgressWindow)
	return ok && !on
}

// Open は root の索引づくりの進み具合を出す窓を開く。since より前に始まった索引づくりは
// 窓に出さない。開けなかったとき（と開かない設定のとき）は、その理由を返す。
func Open(root string, since time.Time) string {
	if why := Disabled(root); why != "" {
		slog.Debug("progress-window", "skipped", why)
		return why
	}
	exe, err := os.Executable()
	if err != nil {
		return err.Error()
	}
	args := []string{"--root", root, "status", "--watch", "--until-done", "--since", strconv.FormatInt(since.UnixMilli(), 10)}
	for _, cmd := range candidates(exe, args) {
		err := cmd.Start()
		slog.Debug("progress-window", "cmd", cmd.Args, "err", err)
		if err == nil {
			go cmd.Wait() // 開く側のプロセス（start、osascript など）はすぐ終わる。待って片付ける
			return ""
		}
	}
	return "no terminal window could be opened"
}

const title = "ctrail index"

// candidates は OS ごとの、窓を開くコマンドの候補（前から試す）。
func candidates(exe string, args []string) []*exec.Cmd {
	switch runtime.GOOS {
	case "windows":
		var cs []*exec.Cmd
		if wt, err := exec.LookPath("wt.exe"); err == nil {
			// Windows Terminal は ; を自分の区切りに使うので逃がす
			a := []string{"-w", "new", "new-tab", "--title", title, wtEscape(exe)}
			for _, s := range args {
				a = append(a, wtEscape(s))
			}
			cs = append(cs, exec.Command(wt, a...))
		}
		// Windows Terminal が無ければ、新しいコンソールで直接起動する（cmd.exe の start は通さない:
		// ルートのパスの & や | を命令として読んでしまう）
		cs = append(cs, newConsoleCmd(exe, args))
		return cs
	case "darwin":
		script := `tell application "Terminal" to do script "` + appleQuote(shellJoin(append([]string{exe}, args...))) + `"`
		return []*exec.Cmd{exec.Command("osascript", "-e", script, "-e", `tell application "Terminal" to activate`)}
	default:
		// 引数をそのまま実行するプログラムの引数として渡すと分かっている端末だけを使う。
		// x-terminal-emulator（中身は環境ごとに違う）や konsole の -e は、引数を 1 つの文字列に
		// つないでシェルのように読み直すことがあり、ルートのパスの記号が命令として読まれる
		full := append([]string{exe}, args...)
		var cs []*exec.Cmd
		for _, t := range []struct {
			bin string
			pre []string
		}{
			{"gnome-terminal", []string{"--title", title, "--"}},
			{"xfce4-terminal", []string{"--title", title, "-x"}},
			{"kitty", nil},
			{"alacritty", []string{"-e"}},
			{"xterm", []string{"-T", title, "-e"}},
		} {
			if p, err := exec.LookPath(t.bin); err == nil {
				cs = append(cs, exec.Command(p, append(append([]string{}, t.pre...), full...)...))
			}
		}
		return cs
	}
}

func wtEscape(s string) string { return strings.ReplaceAll(s, ";", `\;`) }

// shellJoin は sh で読める 1 行にする（' で囲む）。
func shellJoin(args []string) string {
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(q, " ")
}

// appleQuote は AppleScript の "..." の中に入れられるようにする。
func appleQuote(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `"`, `\"`)
}
