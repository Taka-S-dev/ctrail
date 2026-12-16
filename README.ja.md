# ctrail

[English](README.md) | 日本語

gtags・ctags・ripgrep を通して C/C++ のコードを読む道具です。不具合の調査と影響範囲の
調査のために、AI エージェントからも人の手からも使えます。Go の実行ファイル 1 つで、
コマンドとしても、同じ問いを MCP のツールとしても使えます。

```
$ ctrail callers rx_parse --depth 3
callers of rx_parse (gtags, depth 3)
  rx_read  net/rx.c:17  (def 15): int n = rx_parse(len);
    handle  app/main.c:5  (def 3): return rx_read(len);
      main  app/main.c:10  (def 8): handle(3);
    rx_ops  net/rx.c:25: static struct ops rx_ops = { .read = rx_read };  [pointer table]
      rx_dispatch  net/rx.c:29  (def 27): return rx_ops.read(len);  [via pointer]

$ ctrail impact RX_BUSY
impact of RX_BUSY (define; net/rx.h:2): 4 function(s) in 3 level(s)
depth 1: 1
  rx_parse  net/rx.c:7  uses RX_BUSY at 11
depth 2: 1
  rx_read  net/rx.c:15  calls rx_parse at 17
...
```

呼ばれたときだけ動きます。常駐せず、GUI もありません。出力は最初に読むための短い文章で、
`--json` を付けると全部のデータが、`--format loc` でエディタが読める飛び先の一覧が出ます。

## 入れ方

[Releases](https://github.com/Taka-S-dev/ctrail/releases) から OS に合うアーカイブを
ダウンロードし、`ctrail` を `PATH` の通った場所に置きます。Go があれば、次の 1 行でも
作れます。

```sh
go install github.com/Taka-S-dev/ctrail@latest
```

次のプログラムを呼ぶので、`PATH` に入れておきます。

| プログラム | 使う所 | 無いとき |
|---|---|---|
| [ripgrep](https://github.com/BurntSushi/ripgrep)（`rg`） | テキスト検索、`logsite`、`sym`、索引が無いときの代わり | それが要るコマンドは「ripgrep (rg) is not installed or not on PATH」で止まる。一部が欠けうる答え（関数ポインタの行き先、包むマクロ、`#if` の注記）には終わりに注意が付く。`includes` と `includers` は自分でツリーを歩く |
| [GNU Global](https://www.gnu.org/software/global/)（`gtags`、`global`） | 定義・呼び出し元・参照・構造の地図 | 文字で探す遅い方法になり、呼び出し元の一覧に上限が付く |
| [Universal Ctags](https://ctags.io/)（`ctags`） | シンボル名の検索、種類の判定、struct のメンバーと型 | `sym`・`members`・`value`・`hooks` が使えない。`typeof` と `targets` はメンバー（`a->b`）から struct へ辿れない。`enum` と定義は gtags か文字から引く |

Windows なら `scoop bucket add extras` のあと `scoop install ripgrep global universal-ctags`。

## 使い方

```sh
cd path/to/c-project
ctrail status        # 索引があるか、古くないか
ctrail index         # GTAGS と tags を作る（--update で gtags を差分更新）
ctrail def ssl3_read_bytes
ctrail callees ssl3_get_record
ctrail path main rx_parse
ctrail impact hand_state
```

| コマンド | 答えること |
|---|---|
| `status` | ルート、索引の有無と鮮度、索引の後に変わったソース、次に何をすればよいか。`--coverage` は索引に入らないソースらしいファイル（`.pgc`、`.pc`、`.l`、`.y`、`.def`、`.inc`、gtags が飛ばした C のファイル）を拡張子とディレクトリごとに数え、入れ方を添える。`--watch` はルートの索引づくり（誰が始めたものでも）の進み具合を出し続ける |
| `index [--update]` | gtags と ctags の索引を同時に作る・更新する。進み具合を標準エラーに出す。作り直しは別の場所で作ってから差し替えるので、それまでは古い索引で答え、途中で止めても古い索引が残る。エージェントや MCP サーバーが作るとき（人が端末で打ったときは除く）は、新しいターミナルの窓を開いて進み具合を出し、終わって数秒で閉じる（失敗したときは開いたまま）。`CTRAIL_PROGRESS_WINDOW=0` か `.ctrail/config.json` の `"progress_window": false` で開かなくなる |
| `context NAME\|FILE:LINE` | 1 つの関数を 1 回で: シグネチャ、コメント、本体（長いものは関数全体から要の行を残す: クリティカルセクション、ロック、WAL・ジャーナルの呼び出し、エラーの所、goto、return、読む価値のある呼び出し。省いた行数も示す）、読む価値の高い順の呼び出し先、関数ポインタの行き先、呼び出し元、型。途中で切った部分や引けなかった部分は、空ではなく partial・failed と示す（JSON の `sections`）。`--max-chars` では本体から縮め、上位の呼び出し先と呼び出し元を残す。`context A B C`（5 個まで）はそれぞれの関数を、続く名前どうしをつなぐ呼び出しの経路を先に付けて返す |
| `def NAME...` | 名前の定義の場所（gtags → ctags → rg）。関数の定義が先。`--at FILE:LINE` でその行での意味、`--info` でシグネチャとコメント。どちらの索引にも無い名前は、索引がその名前を見ているファイルを読んで探す。`;` の無いマクロの呼び出しの次の関数も見つかり（エンジンは `text`）、`DEF_SCSI_QCMD(f)` のようなマクロの呼び出しが作る名前は、その呼び出しの行を示す（種類は `macro_use`。`expand` で中身が見える） |
| `sym PATTERN` | 名前が正規表現に合うシンボル（`^` と `$` で端を固定できる） |
| `search PATTERN` | テキスト検索。ヒットはパスと行の順（`--offset` のページが毎回同じ）。日本語など ASCII でない文字は Shift-JIS と EUC-JP のファイルでも探す（ヒットに `read as sjis` と付く）。ヒットごとに囲む関数と `#if` を付ける。`--group func\|file\|dir` は全部のヒットを関数・ファイル・ディレクトリごとに数え、`--files` はファイルと数だけを並べる |
| `refs NAME` | 呼び出しに限らない全部の使用。名前がメンバーでも変数でもあるときは、どちらとしての使用かの印付き。`--assign` で書き込みだけ（`WRITE_ONCE`、`atomic_set`、`memcpy` や、引数へ書き込むマクロ・短い関数を通した書き込みも含む。本体を読まない関数へアドレスを渡す行は「書くかもしれない」として別に出す）、`--read` で読みだけ、`--group value,func` で数える、`--type T` で 1 つの struct のメンバーだけ、`--receiver EXPR` で 1 つの受け手を通す使用だけ（`MyProc->x`。`MyProc->vxid.x` も）、`--global` で変数だけ、`--held` で各行で持っているロック（`locks` と同じ読み方）。`--type T.m` は `T` のメンバー `m` の型（名前の無い入れ子の struct 用。`--type T` でもその中を含む）。絞って何も残らないときは、絞る前の使用の数と、見えた受け手や型を hint で言う |
| `callers NAME` | 誰が呼んでいるか。上へ辿る（`--depth`）。関数ポインタの表とラッパーマクロも通す。`--arg N` で各呼び出しが渡す引数（マクロを計算した値も）、`--value V` でその引数が V に合う呼び出しだけ（文字、正規表現、計算した値が同じもの。`--arg 2 --value BUFFER_LOCK_EXCLUSIVE` なら `GIN_EXCLUSIVE` も残る）、`--held` で各呼び出しの所で持っているロック（`--depth 2` 以上なら、上の段の呼び出し元が持っているロックも）、`--group func\|file\|dir` で行を並べる代わりに直接の呼び出しを全部、関数・ファイル・ディレクトリごとに数える。最初の行に呼び出し・関数・ファイルの数が出て、一覧を上限で切ったときはそう書く（呼び出し元の関数が 1000 を超えると、パスの順で先頭の 1000 だけの抜き出しになる。`--group` は全部を読む）。関数ポインタの変数（フック）なら、それを通して呼んでいる所。yacc の文法のアクションの中の呼び出しも数える（行には規則の名前が出る）。同じ名前の構造体のタグ、名前を使うだけの `#define` の本体、登録を外す呼び出し（unregister）は、呼び出しにも登録にも数えない。`static` は、それを `#include` する `.c` や、それが `#include` する `.c` からも呼べるとみる。各行は呼び出しの行を指し、呼び出し元の関数の定義の行を `(def N)` で添える。`EXPORT_SYMBOL(f)` などの書き出しの行は呼び出し元に並べず、1 回だけ書き添える。関数ポインタの表から上へ辿るのは、関数の入っているメンバーを呼ぶ関数だけ。表を返す・比べる・大きさを見るだけの関数は行に残して上へ辿らず、表の別のメンバーしか使わない関数は外して数を言う |
| `callees NAME\|FILE:LINE[-END]` | 何を呼んでいるか（行の範囲も可）。それぞれの定義と、その確かさ。`*` は読みに行く価値のあるもの（ログやエラーの文の組み立て、短い取り出しの関数は外す）。関数ポインタを通す呼び出しには、届きうる関数を付ける |
| `targets MEMBER\|FILE:LINE` | 関数ポインタのメンバーか変数を通る呼び出しが、どの関数に届きうるか。関数の配列（`tbl[i](x)`）と、行をマクロで書いた表も読む |
| `path FROM TO` | 2 つの関数の間の呼び出しの経路を 1 本（`--depth` は既定 4、最大 10。大きい値は上限に切ったと言う）。要れば関数ポインタも通し、一番弱い段で確かさを示す。`--all` で違う経路をいくつか（`--max` は既定 3、最大 10）。索引のどこにも無い名前は、探す前にそう答える。システムコールは `sys_NAME`、`__x64_sys_NAME`、`SYSCALL_DEFINE3(NAME)` の名前でも指せる（`def`、`body`、`context`、`stack` でも） |
| `impact NAME\|--diff FILE` | 変えたとき（または差分全体）の影響が届く所。使っている関数、その呼び出し元、と段ごとに（関数ポインタの表は段に数えず、関数が入っているメンバーごとに、それを通して呼ぶ所を全部辿る。辿るのはそれだけで、表の別のメンバーを通す使用や表そのものの使用は数と場所を出して辿らず、ツリーの中にそのメンバーを通して呼ぶ所が無ければそう書く。`--diff` は変更ごとに同じ辿り方をし、各行にすぐ下の段の名前を出す）。索引に無い名前は、すぐに近い名前を添えて答える。`--signature` で、関数のシグネチャを変えるときに直す所（宣言、引数の数付きの全部の呼び出し、関数を入れた表のメンバーを通す呼び出し、関数を入れている所、型の合う関数ポインタ、マクロとそれぞれが使われている数） |
| `body NAME\|FILE:LINE` | 名前か 1 つの行を囲む関数の全体。`--at` で switch の一部の case だけ |
| `locks NAME\|FILE:LINE` | 関数が取るロックと放すロック、各呼び出しの所で持っているロック、ロックを持ったまま抜ける return、その道では取っていないロックを放す所。`START_CRIT_SECTION`/`END_CRIT_SECTION` と `HOLD_INTERRUPTS`/`RESUME_INTERRUPTS` も持っている状態として追い、`buf = F(...)` の `F` が `buf` をロックしたまま返すなら、そこで取ったとみなす（1 段だけ）。`lockdep_assert_held(&l)`・`__must_hold(&l)`・`Assert(LWLockHeldByMe(l))` は、そこから先で持っている証として `asserted` の印を付けて数える（`callers --held` では、関数が呼ぶ側に求めるロックとしても出す）。マクロ・値を読むだけの関数・よくある関数の呼び出しは呼び出しの一覧から外す（数は言う。`--all` で残す） |
| `exits NAME\|FILE:LINE` | 全部の `return` と `goto` とその条件、各ラベルの後の後片付け、確保（malloc・get・open・ロックなど）を放さずに抜けるかもしれない道（postgres の `AllocateFile`/`FreeFile`、`table_open`/`table_close` などの組と、名前の形の `Allocate*`/`Free*`、`Open*`/`Close*` も組み込み）。同じ確保・同じラベルの印は 1 行にまとめ、ラベルの上のコメントを出し、`[when]` は上の行に足した条件だけを書く。`--pair ACQ:REL` で組を足す |
| `raises NAME\|FILE:LINE` | 呼び出し先を辿って届くエラーと異常終了の所（`--depth` は既定 2）を重さごとに（PANIC・BUG・abort・FATAL・ERROR・WARN・assert など）。それぞれに呼び出しの道筋。関数ポインタを通す呼び出しも、いくつかまでは行き先へ辿る（辿らなかったものは一覧にする）。読む価値の高い呼び出し先から読み、switch の default の「unrecognized ...」は各重さの最後に回す。`--level ERROR`（FATAL、PANIC も）では、重さが変数の所も残す |
| `hooks [DIR\|FILE]` | そこで宣言された関数の外の関数ポインタの変数と、それを通す呼び出し、入れる所、控える所の全部 |
| `symbols FILE` | ファイルの中の関数と行の範囲。続けて struct・typedef・マクロ・大域変数・プロトタイプ |
| `read FILE[:START[-END]]` | ファイルの一部（文字コードを直して）（Shift-JIS・EUC-JP・UTF-16。UTF-8 と混ざったファイルは行ごとに読む） |
| `logsite "TEXT"` | 貼り付けたログの行・エラーの文・書式の文字列から、それを出すソースの行へ。合う順に。日本語のメッセージや Shift-JIS / EUC-JP のソースも探せる。行に重さ（`ERROR:`）が書いてあれば、その重さで出す所を、別の重さで出す所（道具の `FATAL` の終わり方）より上に並べる。`--group dir\|file\|func` は、同じ文を出す所が多いとき、フォルダ・ファイル・関数ごとに数える |
| `message NAME` | メッセージの番号やエラーの定数の名前から、値、リソースと言語のファイル（`.rc`、`.mc`、`.resx`、`.properties`、`.json`、`.po` など）にある文（ファイルに書いてあれば言語も）、`{ ERR_X, MSG_Y }` のような表の行を通って届く文、その名前を渡す・入れる・返す・比べる行へ |
| `stack [TEXT]` | 貼り付けたバックトレース（gdb、サニタイザー、Valgrind、カーネルの oops、WinDbg / Visual Studio、addr2line、名前の並び。TEXT が無ければ標準入力）の各フレームを定義に当て、外側のフレームが内側を呼んでいるかを確かめる。直接、ラッパーのマクロ（エラーを報告するマクロのような 2 段のマクロも）、関数ポインタ（`INDIRECT_CALL_2` やフックのコールバックの引数に名前で渡すもの、引数をメンバーへ入れる関数で実行時に登録するものも）、スタックに無い 1〜2 個の関数を挟んで（インライン化されたもの）のどれかを示し、つながらなかった段を最後にまとめる。`next:` は最初に読むフレーム（マクロを通して入ったエラー報告の関数は飛ばす）を示す |
| `ifdef FILE:LINE` | 行を囲む `#if`（`#else` はその枝に入る条件で出す）。Kbuild のツリーでは、ファイルまるごとがビルドされるかを決める Makefile の行も。ビルドの設定があれば、それぞれが有効か無効か決まらないか |
| `states VAR` | 状態変数の遷移表。`WRITE_ONCE` や引数へ代入するマクロを通した遷移も含む（`--type T` で 1 つの struct のメンバーだけ） |
| `members TYPE` | struct・union のメンバーを書かれた順に（typedef は辿る）。`#if`、ビット幅、配列の大きさ付き。`--layout` で各メンバーの位置と大きさの見積もり（`--abi lp64\|ilp32\|llp64`） |
| `typeof FILE:LINE EXPR` | その行での `s->method` など（変数かメンバーの並び）の struct の型 |
| `macro NAME...` | `#define` の整数の値と、途中で使ったマクロ。関数形式のマクロは引数と本体を出す |
| `expand EXPR\|FILE:LINE` | 式か、行の文のマクロを、プリプロセッサと同じやり方で展開する（`--steps` で 1 段ずつ、`--use NAME=FILE[:LINE]` で複数の `#define` から 1 つを選ぶ、`--depth N` で N 段までだけ展開する、`--keep NAME,...` で一部のマクロを展開しないで残す）。`macro --expand` でも同じ |
| `enum TYPE\|MEMBER` | enum のメンバーと値、`#if` の条件、コメント |
| `value N` | N と等しい enum のメンバーと `#define`（`--prefix TLS_ST_` で 1 つの仲間に絞る）。`--bits` で N をフラグとして読み、N を作る 1 ビットの定数（`value 0x403 --bits --prefix O_` なら `O_WRONLY \| O_RDWR \| O_APPEND`）、収まる 2 ビット以上の定数、埋まらないビットを返す |
| `includes FILE` / `includers FILE` | ファイルが `#include` しているもの／それを `#include` しているもの。ヘッダーを変えたときに届くソースまで（`includers` は `--depth N` が無ければ新しいファイルが出なくなるまで辿ります。`--sources` でソースファイルだけ、`--dir D` で D の下だけを並べ、`--count` で数だけを出します） |
| `unused [DIR\|FILE]` | 自分のファイルの中で使われていない static 関数（消し忘れ、登録し忘れのハンドラー）。`--global` で、ツリーのどこからも使われていない static でない関数 |
| `cycles [DIR\|FILE]` | 再帰（自分や互いを呼び合う関数）を呼び出しの行と一緒に。`--includes` で `#include` の輪 |
| `hubs [DIR\|FILE]` | 呼び出し元と呼び出し先の多い関数（DIR の中で `#define` した関数形のマクロ越しの呼び出しも数える）。`--headers` で、取り込むソースの多いヘッダー |
| `structure [DIR]` | ツリーのどの部分がどの部分を参照しているか（先に `--build`）。`--depth N` で全体図をディレクトリの深さ N で畳む。`DIR --files` で DIR の中をファイルごとに並べる。`--from A --to B` で、`A>B` の 1 本を作っているシンボルを、定義の場所と使っているファイルと一緒に並べる |
| `mcp` | 同じ問いを MCP のツールとして stdio で出す |

一覧の各行には、いつ実行されるか（`[when case X; if !err]`）、どの `#if` の中か（フラグが
ツリーのどこにも定義されなければ、たぶん有効か無効かも。`config.h.in` のような configure の雛形に
名前があれば「set by configure」、Kconfig が読み込むファイルが欠けたツリーの `CONFIG_X` なら
「the config may be missing」。ビルドの設定があれば、その答え）、同じ名前の定義が複数あるときは
どれに届くかが付きます。`NAME@FILE` で、同じ名前の static 関数のうち 1 つを指せます。

探せなかったとき（取り消し、時間切れ、正しくない正規表現、ripgrep の失敗）は、理由と
ripgrep のエラー出力（4 KB まで）を出して終了コード 1 で終わります。空の答えは、いつも
「見つからなかった」の意味です。上限で切った一覧はそう言います（JSON の `truncated`）。

終了コード: 答えたときは 0（「見つからなかった」と、知らない名前も含む。どのコマンドでも
索引にその名前が無いことと、あれば近い名前を答えます）。探せなかったときは 1（理由を stderr に
`error: ...` で出します）。使い方の誤り（引数が足りない、知らないフラグ、`--kind function` の
ようにフラグが取らない値）は 2 で、仕事を始める前に確かめます。
先に閉じたパイプへの書き込み（`ctrail --json callers x | head -1`）は誤りにしません。

フラグの名前は揃えています。行の上限は `--limit N`（前からの `--top` と `--max` も使えます）、
フォルダで絞るのは `--dir DIR` です（`DIR` を引数に取る `unused`、`cycles`、`hooks`、`hubs`、
`structure` も `--dir` を受けます）。JSON で時間を `elapsed`（`"1.569s"`）で答えるものは、
`elapsed_ms`（数）も付けます。

端末で 1 秒より長くかかる問いは、stderr の 1 行にかかった時間を出し、答えの前に消します。
出力がパイプやプログラムへ行くときは何も出しません。

### C++ の修飾名

`ns::foo`、`Class::method`、`::foo` は `def`・`body`・`callees`・`callers`・`context` で
使えます。定義は ctags が記録する class・namespace・struct の囲みで選び（`def --json` の
行の `scope`）、`NAME@FILE` も一緒に使えます。`callers` は別の囲みで書いた呼び出しを外して
hint で数を言い、修飾の無い呼び出しは残します。`refs` は最後の名前だけで探し、囲みは
確かめていないと言います。`w.draw()` のようなメンバーの呼び出しは `Widget::draw` の
呼び出し元としては見えず、`callees` は `ns::foo(1)` を大域の `foo` とみなすことがあり、
オーバーロード・テンプレート・演算子・デストラクタは区別しません。

### ビルドの設定

既定では `#if` の条件は示すだけです。ビルドで何を定義するかを渡すと、条件を評価します。

```sh
ctrail callers ext4_sync_fs --config .config            # Linux の .config
ctrail refs MaxBackends --config src/include/pg_config.h # #define の並んだヘッダー
ctrail path main foo --define USE_SSL --undef WIN32 --only-built
```

`--define NAME[=VALUE]` と `--undef NAME` は何度でも渡せます。`--config FILE` は Linux の
`.config`（`y`、`CONFIG_X_MODULE` としての `m`、`is not set`、文字列と数）か、`#define` の
並んだヘッダー（`autoconf.h`、`pg_config.h`。`/* #undef X */` も読む）を読みます。相対の `FILE` は、
今のディレクトリにあればそれを、無ければルートからの道として読み、どちらを使ったかを答えに
書きます。既定の設定は
`.ctrail/config.json` に `{"profile": {"config": [...], "define": [...], "undef": [...]}}`
と書きます。`--no-profile` で使わなくなります。

各行には「built by the profile」（有効）・「compiled out by the profile」（無効）・「profile
does not decide」（決まらない）が付きます（JSON の `built` は `yes`・`no`・`unknown`）。
設定に無い名前は分からないままで、分からないものを偽とはみなしません。使うのは `callers`・
`callees`・`path`（`--all` も）・`impact`（`--diff` も）・`refs`・`ifdef`・`expand`・`macro`・
`enum`・`value`・`raises`・`exits`・`hooks` です。`--only-built` を付けると、`callers`・`callees`・`path`・`impact`・
`refs` から無効な行を落とし、落とした数を言います。`path` は無効な呼び出しを決して通りません。
`expand` は複数の `#define` から選ぶのに設定を使います。`expand`・`macro`・`enum`・`value` は
設定が与える値を使い（`expand MaxHeapTuplesPerPage --define BLCKSZ=8192` なら 8192 が入る）、
設定で無効な `#define` は使いません。`raises`・`exits`・`hooks` は行に印を
付けるだけです。MCP の入力は `defines`・`undefs`・`config`・`only_built`・`no_profile` です。

Kbuild のツリー（Linux や、`Makefile`・`Kbuild` で `obj-y`・`obj-$(CONFIG_X)` を使うツリー）では、
ファイルまるごとも設定で決めます。`ext4-$(CONFIG_FS_VERITY) += verity.o` なら `fs/ext4/verity.c`
のどの行にも `CONFIG_FS_VERITY` が要り、`obj-$(CONFIG_X) += dir/` はディレクトリまるごとに
掛かります。そのファイルの行は、設定でファイルが無効になるか決まらないとき
`[file built only with CONFIG_X (Makefile:LINE)]` が付き、`--only-built` は設定で外れるファイルの
行を落とします。`m` の `CONFIG_X` はビルドされるとみなし、`--undef CONFIG_X` だけを渡せば
無効とみなします。Makefile に名前の無いファイルや、読めない行（`$(subst ...)`、`CONFIG_` で
ない名前の `ifeq`）は決まらないままです。ほかのビルドの仕組み（autotools、CMake、ふつうの
Makefile）はここでは読みません。

`callers`・`callees`・`path`・`impact`・`states`・`includes`・`includers`（と `cycles`）は、
`--format dot` か `--format mermaid`（MCP では `format`）で、文章の代わりにグラフの記述を
出します。`path F F` は F から F へ戻る道を探すので、F が再帰するかが分かります。

`--json` では、索引が古い間、オブジェクトの答えに `warnings` の欄が付きます（配列の答えは
形を変えず、注意は stderr にも出ます）。DOT と Mermaid のグラフは、注意を `//` か `%%` の
コメントの行にして終わります。`--max-chars` は 0（切らない）か 300 以上で、それより小さい
値は断ります。切った文章の答えは、頭の行と hint の行を残し、最後に、出さなかった行の数を
ディレクトリごとに数え（`31 in src/backend/storage/ (12 files)`）、そのコマンドにある絞り込みの
フラグを挙げます。`--max-chars` を付けた `--json` は、読める JSON のまま、深い一覧から後ろの
要素を落とし、一覧ごとの落とした数を `output_cut` の欄に書きます。グラフは根に近い辺から
残し、落としたものをコメントの行で言います。

標準出力がパイプのとき（エージェントがシェルから呼ぶとき）は、`--max-chars` も
`CTRAIL_MAX_CHARS` も無ければ、文章の答えを MCP と同じ 24,000 文字で切り、そのことを
stderr にも書きます。端末とファイルへの出力、`--json`、グラフは切りません。パイプでも全部が
欲しければ `--max-chars 0` か `CTRAIL_MAX_CHARS=0` です。コマンドの上限を超える値
（`callers --depth 9`、`sym --limit 500`、`search --context 20`）は上限まで下げ、いくつにしたかを
stderr に書きます。

`--format loc`（refs、search、sym、def、callers、callees、path、impact、exits、locks、raises、
logsite、stack、unused、hubs、includes、cycles、states）は、行ごとに `FILE:LINE:COL: text` の
1 行を出します。エディタが飛び先の一覧として読めます（Vim なら
`:cexpr system('ctrail refs foo --format loc')`）。パスは最初の行に書いたルートからの相対で、
場所でない行は `#` で始まります。呼び出し元の行は呼び出しの行を指します。

ルートは、今のフォルダから上へ辿って最初に `GTAGS`・`tags`・`.ctrail` のどれかがある所で、
どれも無いときだけ最初に `.git` がある所です。
`--root DIR`（または環境変数 `CTRAIL_ROOT`）で選べます。出力のパスはルートからの相対で、
そのまま渡し返せます。コマンドラインでは、ルートの中のフォルダにいるとき、相対パス（と `.`）を
シェルの補完どおりまずそのフォルダから読み、無ければルートから読みます。両方にあれば今いる
フォルダのほうを取り、stderr にそう書きます。MCP のツールはいつもルートから読みます。大文字と小文字だけが違うパスは、Windows と macOS では
同じファイル、Linux では別のファイルです。

## AI エージェントと使う

コマンドとして: シェルを使えるエージェントは `ctrail` をそのまま呼べます。
[skills/ctrail/SKILL.md](skills/ctrail/SKILL.md) に、どの問いにどのコマンドを使うか、
答えをどこまで信じてよいかを書いてあります。`skills/ctrail` のフォルダごと（`SKILL.md` と、
そこから読む `references/` のファイル）エージェントのスキルのフォルダに写して使います。

MCP サーバーとして（例: Claude Code では）:

```sh
claude mcp add ctrail -- ctrail mcp
```

ほかのクライアントでは、MCP の設定に:

```json
{ "mcpServers": { "ctrail": { "command": "ctrail", "args": ["mcp"] } } }
```

サーバーは起動したフォルダからルートを探します（`--root` でも指定できます）。ツールの名前は
コマンドと同じで、`impact --diff` だけが `impact_diff` です（差分の文を `diff` に、ルートの下の
パッチのファイルを `diff_file` に渡せ、ビルドの設定も受けます）。構造の地図は `index` に
`only: "structure"` を渡して作ります（CLI では `structure --build`）。ツールには読むだけという印
（MCP のツールの注釈）を付けています。索引のファイルを書く `index` だけは付けませんが、ソースには
触れません。クライアントは問い合わせのツールを確認なしで通せます。入力の形には選べる値と範囲を
書いてあるので、誤った値（最大を超える `depth`、知らない `kind`）は、丸めたり空の答えにしたり
せず、正しい引数の一覧を添えて断ります。パス（`file`、`diff_file`、`dir`、`scope`、`focus`）は、
リンクをたどった先もルートの下に限り、`diff_file` は 16 MB までのふつうのファイルに限ります
（CLI にはこの制限はありません）。hint や誤りの文は、CLI の書き方ではなくツールの引数の
名前（`dir`、`index {"update":true}`）で書きます。文章の答えは、hint の行を残して
24,000 文字で切ります（`max_chars` で変えられます。CLI と同じく 0 は切らず、ほかは 300 以上で、
索引の注意もその内に数えます）。`json: true` は同じ上限の内で詰めた JSON を返し（一覧の後ろを
落として `output_cut` で数を言う）、`format` のグラフは根に近い辺から残します。`words` を渡した
`context` は上限を関数ごとに割るので、どの関数もシグネチャ・上位の呼び出し先・呼び出し元を
残します。`search` は `limit` を書かなければ 100 件を返します（0 で全部）。`progressToken` を
付けた呼び出しには、答えが出るまで 2 秒ごとに進み具合の知らせを送ります。探せなかったときは、
空の答えではなくツールのエラーを返します。

## 見えるもの・見えないもの

- 呼び出しは、コンパイルせずにソースの中の名前で探します。関数ポインタ経由の呼び出しは、
  メンバーやポインタの変数に名前で入れたもの、型の分かる表に位置で並べたもの（その場で
  `#define` したマクロで並びのヘッダーを `#include` して埋める表も）、関数の中の
  ポインタまで辿ります。ラッパーマクロ越しの呼び出しは 2 段まで辿ります。別の変数から
  コピーしたポインタ、実行のときに組み立てる表、`##` で作る呼び出しは見えません。
- 同じ名前の関数が複数あるとき、呼び出しがどれに届くかはリンケージで決めます（static は
  そのファイルの中からだけ）。外部の定義が複数あるときは推測なので `?` を付けます。
  `static` が名前の何行か上にあっても（属性、戻り値の型の行、コメントを挟んでも）static と
  読みます。ヘッダーに定義した static 関数が確かな行き先になるのは、呼ぶ側のファイルが
  そのヘッダーを取り込むのが見えるときだけで、そうでなければ候補です。数えるのは確かな
  取り込みだけです。偽と決まる枝（`#if 0`、設定で偽になる枝）の中の `#include` は数えず、
  分からない条件の中のもの、同じ名前のヘッダーから推測で選んだもの、辿りきれなかった
  取り込みを通るものは、理由を付けて候補にとどめます。`includes` の一覧は条件に関わらず
  全部の `#include` を並べます。`callees` も同じ規則で
  見ます。定義が 1 つしか無くても、ほかのファイルの static や、呼ぶ側が取り込むのが見えない
  ヘッダーの static なら、`low` にして辿りません（`not visible` と理由を付けます）。
- `path` の確かさは、次の関数の定義がどれだけ絞れたかで、その呼び出しが実行されるかでは
  ありません。経路はコードの上のつながりで、実行される証明ではありません。`low` には、
  持ち主の型が分からないまま関数ポインタのメンバーを名前でつないだ段、ツリーの外の関数に
  渡した関数への段（`get_tree_bdev(fc, fill_super)`。外の関数が呼び返すとみなします）、
  1 本の経路の 2 つの呼び出しが `#if X` と `#if !X` の中にあるものも入ります。`path` は
  直接の呼び出しから先に探し、一番短く、関数ポインタの段が一番少ない経路を選びます。最後の
  `searched:` の行に、どこまで探したか（関数の数、両端からの段の数、時間、上限で止めたか）を
  出します。経路が無いときや、関数ポインタを通る経路しか無いときは、探索が先へ進めなかった
  所を並べます: 行き先の分からない関数ポインタの呼び出し、ツリーに定義の無い関数やマクロの
  呼び出し、呼ぶ名前を `##` で組み立てるマクロ、外の関数に渡した関数。FROM の定義が無ければ、
  探さずにそう言います。
- C/C++ のファイルは拡張子で見分け、どのコマンドでも同じです: ソースは `.c .cc .cpp .cxx
  .c++`、ヘッダーは `.h .hh .hpp .hxx .h++`（大文字小文字は区別しない）、取り込みの断片の
  `.inc .inl .ipp .tcc` は `#include` を読みますが、索引が古いかの判定には数えません。
- `includes` と `includers` は、ツリーに同じ名前のファイルが複数あるヘッダーを、`-I` の順が
  分かればその順で結びます。順は `.ctrail/config.json` の `"include": ["include",
  "arch/x86/include"]`、無ければルートか `build/` の `compile_commands.json` の `-I`、無ければ
  よくある形（Linux カーネルのツリーは `include` を `include/uapi` より先、`src/include` の
  あるツリーはそれ）から決め、どれを使ったかを `status` が示します。分からなければ一番近い
  ものに結び、推測として示します（JSON の `guessed`。選ばなかった候補は `others`）。
  `compile_commands.json` のどの項目にも同じ値で出てくる `-D`/`-U` は既定のビルドの設定に
  なります。`/* */` のコメントの中の `#include` は読みません。
- `impact --diff` は、消したファイルと名前を変えたファイルも読みます（git と svn の差分）。
  消したファイルの関数・マクロ・型は、残りのツリーで名前で探し、消した本体そのものはもう
  読めないことを hint で言います（JSON の `deleted`・`renamed`）。
- `#if` の条件は示し、渡されたビルドの設定に対してだけ評価します。評価ではそのファイルの
  `#define`・`#undef`、`#elif`・`#else` の続き、`IS_ENABLED()` などを読みますが、ほかの
  ヘッダーの `#define` と、Kconfig の `select`・`depends on` は辿りません。設定が言わない
  ことは分からないままです。
- `locks` と `exits` は、コンパイルせずに 1 つの関数の文字を順に、道ごとに読む推測で、
  出力にもそう書きます。`locks` はロックを引数の文字で見分け（別名は追いません）、呼び出し先の
  中で取るロックは名前がロックの呼び出しに見えるときか、ロックしたまま返す関数のとき（1 段だけ）
  だけ見え、ループは 1 回だけ回り、`#if` は
  最初の側だけを読みます。`exits` は後ろへ戻る飛び先の道を見落とすことがあります。`raises` は
  名前で辿れる呼び出し先（200 関数か 20 秒まで）の中のエラーの呼び出しを探します。関数ポインタを
  通す呼び出しはいくつかまでしか辿らず（残りは一覧にします）、エラーを出す仕組みそのもの
  （`errstart`、`ERR_new`）の中へは進みません。
- `members --layout` は自然な整列からの見積もりです（ビットフィールドは SysV、`llp64` では
  MS の詰め方）。`packed` と `aligned(N)` は読みますが `#pragma pack` は読まず、`#if` は
  それぞれ最初の側とみなします。大きさの分からないメンバー（マクロが作る型など）があると全体の
  大きさは出さずに理由を言い、その後ろのメンバーには、そのメンバーの終わりからの位置を `+N` で付けます。
- `expand` はツリーの `#define` で展開します。マクロに `#define` が複数あるときは、`#if` と
  一緒に全部挙げ、使ったものに印を付けます。選ぶ順は、設定が残すもの、同じファイルのもの、
  `#if` がたぶん無効でないもの、です。設定が無いときの選び方は推測で、`--use` で変えられます。
  ツリーに `#define` の無いマクロ（システムのヘッダーの `INT_MAX` など）はそのまま残します。
- `unused --global` には gtags の索引が要ります。入口の関数、外へ出す名前、`.def`・`.map`
  などの書き出しのファイルに載る名前は、数だけ言って外します。アセンブラ、リンカーの
  スクリプト、`##` でつなぐ名前、文字列の中の名前から使われるものは「maybe」として分けます。
- `unused`（どちらの形も）は、マクロが引数を別のマクロへ渡して `##` でつなぐ形も 4 段まで
  たどり、「maybe」の行に名前を作るマクロとその行を添えます。定義が `#if` の中にある行には
  条件を添え、`#if 0`、ツリーのどこでも設定されないフラグ（`#ifdef NOT_USED`）、設定で無効、
  のどれかなら「compiled out」（コンパイルされない）と言います。
- `hooks` が見るのはツリーの中だけです。ツリーの外のプラグインがフックに入れる所は見えません。
- `message` は、名前の隣に書かれた文をそのまま読みます。実行のときに選ぶ文や、基準の番号から
  計算する番号は見つかりません。「after a check」の番号は、ソースの上で近くにあるだけです。
- `logsite` は、ログの文の決まった部分をソースの書式の文字列と突き合わせるだけで、
  プログラムは動かしません。同じ文を出す所がたくさんあるときはそう言い、前後のログの行を
  求めます。
- `stack` がトレースから読むのは名前・ファイル・行だけです。アドレス、シンボル、デバッグ情報は
  読まないので、アドレスしかないフレームは名前の無いままです。`NOT SEEN` は呼び出しが
  テキストに見つからなかったということで、スタックが間違っているとは限りません。
  インライン化された関数、末尾呼び出し、テキストに見えない所で入れたコールバックはどれも
  そう見えます。
- `enum` と `value` には ctags の索引が要ります。ctags は `#define` の値を持たないので、
  `--prefix` を付けないと、`value` が合わせるのは数をそのまま書いた `#define` だけです。
- 型を作るマクロを戻り値に書いた関数（`STACK_OF(X509) *f(void)`）を、ctags も gtags も
  マクロの名前の関数として載せます。`def STACK_OF` はそれでも `#define` を答え、`f` は
  ctags の索引から見つけます。gtags だけのときは `f` は見つかりません。
- ソースより古い索引は、古い行番号を指し、その後に足したコードを見落とします。`def` と
  呼び出し元・参照の一覧は、索引の行を今のファイルと突き合わせ、同じ行が見つかればそこへ
  動かします（`healed`）。索引が古い間は、索引に頼る答えの最後に、gtags と ctags のどちらが
  古いかを言う注意が付きます（`status` はそれぞれの `freshness` を fresh・stale・unknown で
  返し、索引の後に変わったソースの数と名前も挙げます）。答えに出たファイルが索引の後に
  変わっていれば、注意はそのファイルを名前で挙げ（「この答えの 14 個のファイルのうち 2 個が
  …: net/rx.c, app/main.c」）、ほかは索引のままだと言います。どれも変わっていなければ、
  そう添えます。索引の行にもう関数が無いとき、`body`・`context`・`callees` はそのファイルで
  名前から引き直し、それでも無ければ別の関数を読まずに、索引の更新を求めて失敗します。
  後から足したコードを拾うには `ctrail index --update` が要ります。
- 別のプロセスが作り直した索引には 1 秒ほどで、`ctrail index` で作り直したときはすぐに
  答えが追い付きます。更新時刻が同じまま大きさの変わったファイルは読み直します。

## 書き込むファイル

- `index` を実行したとき、ルートに `GTAGS`・`GRTAGS`・`GPATH`・`tags`。
- ルートの `.ctrail/` に派生キャッシュ（マクロ名の表、構造の地図）。中に `*` だけの
  `.gitignore` を置くので git には載りません。いつ消しても構いません。
- 索引づくりの間と後の `.ctrail/indexing.json`: `pid`、`started`、`updated`（作っている間は
  少なくとも 2 秒ごとに進む）、`done`、`progress`（索引ごとの `phase`、読んだファイルの数
  `done` と全体 `total`、全体が見積もりなら `approx`、`elapsed_ms`）、`result`。どのプログラムも
  これを読めば進み具合を出せます。`done` が無いまま `updated` が 10 秒より古ければ、
  索引づくりは止まっています。
- ユーザーのキャッシュフォルダ（Windows は `%LocalAppData%`、macOS は `~/Library/Caches`、
  Linux は `~/.cache`）の `ctrail/` に、この PC で gtags をどう起動できるか（直接・ファイル
  経由・bash 経由）の判定と、ルートごとに索引が最後に見たとき新しかったかの控え
  （`stale-*.json`）。無くても動きます。いつ消しても構いません。
- `.ctrail/config.json`（任意、利用者が書く）で、全部の問いからパスを外せます:
  `{"exclude": ["third_party/", "build/"]}`。書き方は `.gitignore` と同じです。
  同じファイルに、既定のビルドの設定（`"profile"`）と、`locks` に足すロックの関数（`"locks"`:
  `[{"func": "my_lock", "op": "acquire"}, {"func": "my_unlock", "op": "release"}]`）も書けます。
  `op` は `acquire`、`release`、`try`、`release-all` のどれかで、項目には `class`（対にする
  ロックの種類）、`arg`（ロックを指す引数の番号。既定 1、0 は引数を見ない）、成功で 0 を返す
  try-lock なら `"success": "zero"` も書けます。`"include"`（-I の順のフォルダの並び）と
  `"progress_window": false` も書けます。
  このファイルが読めないか JSON として壊れているときは、除外なしで答えずに、コマンドも
  MCP サーバーもエラー（行と桁つき）で止まります。知らない鍵（`"exlude"`。「もしかして」も
  出します）、型の違う値、使えない `locks` の項目は効きません。各コマンドがそれを stderr に
  書き、`status` も並べます。

## 環境変数

| 変数 | 意味 |
|---|---|
| `CTRAIL_ROOT` | `--root` が無いときのルート |
| `CTRAIL_MAX_CHARS` | `--max-chars` の既定（0 は切らない。それ以外は 300 以上）。数でない値は、変数の名前を出してエラーにします |
| `CTRAIL_PROGRESS_WINDOW` | `0`（または `off`、`false`、`no`）で、索引づくりの進み具合の窓を開かない |
| `CTRAIL_CTAGS` | 使う ctags（既定は `PATH` か scoop のシムにある Universal Ctags） |
| `CTRAIL_DEBUG` | 何か値があれば、エンジンの手順を stderr に出す |

`ctrail -h` にも出ます。

ルートの外、ネットワークや装置のパス、リンクを通ってツリーの外へ出る所を指す索引の
項目は無視し、開きません。ネットワークには何も送りません。

## 設計

作りとその理由: [docs/DESIGN.md](docs/DESIGN.md)。

## ライセンス

MIT
