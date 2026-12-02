package render

import (
	"fmt"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Fit は文章を max 文字までに収める。頭から収まる行を残し、末尾の hint と warning の行は
// 必ず残す（何が足りないかを言う行のため）。切ったら、切った行の数と、切った行がどの
// ディレクトリにあったかの数と、絞り方を足す。max が 0 以下なら切らない。
func Fit(text string, max int) string { return FitAdvice(text, max, "") }

// FitAdvice は Fit と同じで、切った知らせの終わりに advice（そのコマンドに本当にある
// 絞り方、例えば "narrow with --dir or --glob"）を書く。空なら一般的な言い方にする。
// 全部を出す別の形（JSON など）は勧めない。上限なしで、もっと長くなるため。
func FitAdvice(text string, max int, advice string) string {
	// 数えるのは文字（日本語のコメントを含む答えで、バイトで数えると予算の 3 分の 1 で切れる）
	n := utf8.RuneCountInString
	if max <= 0 || n(text) <= max {
		return text
	}
	if advice == "" {
		advice = "narrow the question (a directory, a file, a FILE:LINE)"
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	var tail []string
	body := lines
	for len(body) > 0 {
		l := body[len(body)-1]
		if strings.HasPrefix(l, "hint:") || strings.HasPrefix(l, "warning:") {
			tail = append([]string{l}, tail...)
			body = body[:len(body)-1]
			continue
		}
		break
	}
	// 知らせの行と、切った行のある所の数（大きな予算のときだけ数行）の分を先に取っておく
	summaryRoom := max / 8
	if summaryRoom > 480 {
		summaryRoom = 480
	}
	budget := max - 170 - summaryRoom
	for _, t := range tail {
		budget -= n(t) + 1
	}
	var kept []string
	used := 0
	clipped := false
	for _, l := range body {
		if used+n(l)+1 > budget {
			// 小さな予算でも、見出しと最初の行は（切ってでも）残す。行が 1 つも無いと、
			// 件数も何の答えかも分からない
			if left := budget - used - 1; len(kept) < 2 && left >= 40 {
				kept = append(kept, string([]rune(l)[:left-1])+"…")
				used += left + 1
				clipped = true
			}
			break
		}
		kept = append(kept, l)
		used += n(l) + 1
	}
	cutLines := body[len(kept):]
	if clipped {
		// 途中で切った行も、見せきれなかった行として数える
		cutLines = body[len(kept)-1:]
	}
	notice := fmt.Sprintf("... output cut at %d characters: %d more line(s) not shown", max, len(cutLines))
	summary := cutSummary(cutLines, summaryRoom)
	if len(summary) > 0 {
		notice += "; where they are:"
	}
	kept = append(kept, notice)
	kept = append(kept, summary...)
	kept = append(kept, "... "+advice)
	out := strings.Join(append(kept, tail...), "\n") + "\n"
	if n(out) > max {
		// 予算が知らせの行より小さい。予算を超えないことを先にする
		out = string([]rune(out)[:max])
	}
	return out
}

// reRowLoc は行の中の場所（path/file.c:123）。拡張子のあるパスだけを見る（12:30 などを拾わない）。
var reRowLoc = regexp.MustCompile(`(?:^|[\s(\[])([\w.+\-/\\]*[\w+\-]\.[A-Za-z]\w{0,3}):(\d+)`)

// cutSummary は、切った行に出てくる場所をディレクトリごとに数え、room 文字に収まる数行に
// する（例: "  31 line(s) in src/backend/storage/ (12 files)"）。次の問いで --dir に
// そのまま渡せるよう、行の多いディレクトリから並べ、5 行に収まる深さでまとめる。
func cutSummary(lines []string, room int) []string {
	if room < 60 {
		return nil
	}
	type hit struct{ file string }
	var hits []hit
	for _, l := range lines {
		if m := reRowLoc.FindStringSubmatch(l); m != nil {
			hits = append(hits, hit{file: strings.ReplaceAll(m[1], `\`, "/")})
		}
	}
	if len(hits) == 0 {
		return nil
	}
	// 深さ d でのディレクトリ（d 段まで。ファイルがそれより浅ければそのディレクトリ）
	dirAt := func(f string, d int) string {
		dir := path.Dir(f)
		if dir == "." {
			return "./"
		}
		parts := strings.Split(dir, "/")
		if len(parts) > d {
			parts = parts[:d]
		}
		return strings.Join(parts, "/") + "/"
	}
	maxDepth := 1
	for _, h := range hits {
		if d := strings.Count(path.Dir(h.file), "/") + 1; d > maxDepth {
			maxDepth = d
		}
	}
	type group struct {
		key   string
		lines int
		files map[string]bool
	}
	groupsAt := func(d int) []*group {
		at := map[string]*group{}
		var gs []*group
		for _, h := range hits {
			k := dirAt(h.file, d)
			g := at[k]
			if g == nil {
				g = &group{key: k, files: map[string]bool{}}
				at[k] = g
				gs = append(gs, g)
			}
			g.lines++
			g.files[h.file] = true
		}
		sort.SliceStable(gs, func(i, j int) bool { return gs[i].lines > gs[j].lines })
		return gs
	}
	// 枝分かれする最初の段から、5 つ以内に収まる限り深くする（全部が src/ の下、のような
	// 1 つだけのまとまりは次の問いの役に立たない）。深い段で多すぎれば上位 5 つを並べる
	const most = 5
	d := 1
	gs := groupsAt(d)
	for d < maxDepth && len(gs) == 1 {
		d++
		gs = groupsAt(d)
	}
	for d < maxDepth {
		next := groupsAt(d + 1)
		if len(next) > most {
			break
		}
		d, gs = d+1, next
	}
	if len(gs) < 3 && d < maxDepth {
		// 2 つまでしか無ければ、もう 1 段深い所の上位を並べる方が、次に絞る先が分かる
		gs = groupsAt(d + 1)
	}
	// ファイルが 1 つだけのまとまりは、そのファイルの名前にする（--dir でなくそのまま開ける）
	var out []string
	used := 0
	shown := 0
	for i, g := range gs {
		if i == most {
			break
		}
		where := g.key
		files := ""
		if len(g.files) == 1 {
			for f := range g.files {
				where = f
			}
		} else {
			files = " (" + strconv.Itoa(len(g.files)) + " files)"
		}
		l := fmt.Sprintf("  %d in %s%s", g.lines, where, files)
		if used+len(l)+1 > room-40 {
			break
		}
		out = append(out, l)
		used += len(l) + 1
		shown += g.lines
	}
	if rest := len(hits) - shown; rest > 0 && len(out) > 0 {
		out = append(out, fmt.Sprintf("  %d more in %d other place(s)", rest, len(gs)-len(out)))
	}
	return out
}
