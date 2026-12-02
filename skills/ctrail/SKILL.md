---
name: ctrail
description: Investigate a C/C++ codebase with the ctrail CLI (or its MCP tools) — which source line printed a log message, where a symbol is defined, who calls it, what it calls, how A reaches B, where a call through a function pointer goes, who writes a field, which locks are held, which error paths skip a cleanup, what a change or a whole diff can reach — backed by gtags, ctags and ripgrep. Use it for bug hunting and impact analysis on C/C++ trees instead of grepping and reading whole files.
---

# ctrail

`ctrail` answers questions about a C/C++ tree from its gtags and ctags indexes, with
ripgrep as the fallback. Every answer is a `file:line` relative to the root; pass paths back
exactly as printed. The same questions are MCP tools when it runs as `ctrail mcp`, with
the command names (`impact --diff` is the `impact_diff` tool, which takes `diff_file`, a
patch file under the root, so the patch need not be pasted; `structure --build` is
`index` with `only: "structure"`). MCP hints and errors name the tools' arguments.

## Start here

Run `ctrail status` first. It finds the root (the current folder or the nearest above it with
`GTAGS`, `tags` or `.ctrail`, else the nearest with `.git`; override with `--root DIR`) and says:

- whether the gtags and ctags indexes exist — if not, `ctrail index` builds both (a first
  build of a large tree takes minutes: run it in the background if your shell allows, and
  keep working; a terminal window opens on the person's screen showing its progress, and
  `.ctrail/indexing.json` holds the same numbers if you want to report them);
- whether the gtags or the ctags index is **stale** (sources newer than the index; JSON
  `freshness` is `fresh`, `stale` or `unknown` for each). A stale index misses code added
  after it was built. Run `ctrail index --update`, or say it is stale whenever you report
  a location.

While an index is stale, every answer that relies on it ends with a `warning:` line naming
that index (with `--json` also on stderr, and in a `warnings` field when the answer is an
object). `def` matches index lines against the current files: `healed` means the line moved
and was found again by its text; `moved?` means it no longer matches and could not be
placed, so read around it before trusting it. `body`, `context` and `callees` look a moved
function up again by name in its file, and fail asking for an index update rather than read
a different function. When files in the answer changed after indexing, the warning names
them: re-read those files (or update the index) and trust the rest; when it says the files
in the answer have not changed, the stale part of the tree is elsewhere.

To understand one function, start with `context F`: signature and comment, the body (long
ones keep the key lines across the whole function — critical sections, locks, WAL and journal
calls, error sites, gotos, returns and the interesting calls — and count and name the skipped
ranges), the calls worth following ranked most interesting first, where its calls through
function pointers go, its callers with the conditions they call it under, and the structs in
its signature — in one answer.

When the build matters (code under `#ifdef CONFIG_X`, `USE_SSL`), pass the build's config
instead of guessing: `--config .config`, `--config include/generated/autoconf.h` or
`--config src/include/pg_config.h`, or `--define X` / `--undef Y`; or set it once in
`.ctrail/config.json` as `{"profile": {"config": ["..."]}}`. See "Build profile" below.

## Picking a command

| Question | Command |
|---|---|
| Which line printed this log / error text? | `logsite "TEXT"` — paste the line as it is, before any grep |
| A crash came with a backtrace / oops | `stack` with the trace on stdin (or as one argument) — each frame's definition and whether each frame calls the next |
| Everything needed to read `F` | `context F` |
| The report names several functions | `context A B C` — each one, led by the call paths linking them (one call instead of several `context` and `path`) |
| Where is `F` defined? | `def F` (several at once: `def A B C`; `--info` adds signature and comment) |
| What does `x` mean on this line? | `def x --at FILE:LINE` (a parameter or local there wins) |
| I don't know the exact name | `sym 'recipe.*(save\|write)'` (`^` and `$` anchor it) |
| Who calls `F`? | `callers F` (start at depth 1) |
| Who passes what to `F`? | `callers F --arg 2` (each call's 2nd argument, counted by value) |
| What does `F` call? | `callees F` — `*` marks the ones worth following |
| What does this branch / case call? | `callees FILE:START-END` (also when `F` is defined by a macro) |
| Where does a call through `s->ops->read(...)` go? | `callees F` already names up to 5 targets per call; `targets FILE:LINE` for all of them, or `targets read --type OPS` |
| What is stored in this hook variable / who calls through it? | `targets HOOK` / `callers HOOK` |
| How does `A` reach `B`? | `path A B` — not `callers --depth N`; `path A B --all` for other routes (up to `--max`, default 3) |
| Who uses / writes / reads this field, global or macro? | `refs NAME` / `refs NAME --assign` / `refs NAME --read`; `--receiver 'MyProc'` for uses through one receiver (embedded members such as `MyProc->vxid.lxid` included, `MyProc->next->x` not); `--type T` for the member of one struct (`refs state --assign --type OSSL_STATEM`), `--global` for the variable without same-named members |
| Which value is set by whom? | `refs NAME --group value,func` (with `--type T` for one struct's member) |
| What fields does this struct have? | `members TYPE` (declaration order, typedefs followed; `fp` = function pointer) |
| Offsets / size of a struct, padding | `members TYPE --layout` (`--abi ilp32` or `llp64`); an estimate |
| What type is `s->method` here? | `typeof FILE:LINE 's->method'` (quote it: `>` is a shell redirect) |
| What is the value of this flag / constant? | `macro NAME...` |
| What does this macro-heavy line really say? | `expand FILE:LINE` or `expand 'EXPR'` (`--steps`; the `#define` used is marked when there are several) |
| What values does this enum have? | `enum TYPE` (or `enum MEMBER` for the enum it belongs to) |
| The log says `state=7`: which constant is that? | `value 7 --prefix TLS_ST_` |
| What breaks if I change `X`? | `impact X` (`--type T` for a struct member) |
| I change the parameters of `F`: what must change with it? | `impact F --signature` (prototypes, every call with its argument count, calls through the table member holding `F`, places that store `F`, matching function-pointer types, macros with their use counts) |
| Is any static function dead? | `unused DIR` (a listed function: no use seen; "may be used" rows can still be used; neither proves deleting is safe) |
| Is any exported function unused in the whole tree? | `unused --global` (needs gtags; check the "maybe" rows) |
| What can this patch break? | `impact --diff FILE` (a unified diff; `-` reads stdin; git, svn and diff -u all work) |
| What does a header change reach? | `includers FILE` (walks to the end and counts the source files reached; `--count` for the numbers only, `--sources` to list only .c files); `includes FILE` the other way |
| Read one function | `body F` or `body FILE:LINE` (one line: the whole function around it; for a range use `read`) |
| Read a file in Shift_JIS / EUC-JP | `read FILE:START-END` — your own file reader may garble it silently |
| Read one case of a huge switch | `body F --at 120,340` |
| Which locks does `F` take, and is one left held? | `locks F` |
| Which locks are held when `F` is called (`F` ends in `_locked`)? | `callers F --held` |
| Who writes this field, and under which lock? | `refs NAME --assign --type T --held` |
| Does an error path leak memory, a reference or a handle? | `exits F` (`--pair my_get:my_put` for your own pairs) |
| How can `F` fail? Which errors can it end in? | `raises F` (`--level ERROR,PANIC`; `--depth` up to 5) |
| Which hooks (function-pointer variables) exist here, and who sets them? | `hooks DIR` |
| What is in this file? | `symbols FILE` (functions, then structs, typedefs, macros, globals, prototypes) |
| Where does this text appear? | `search TEXT` — hits carry `[func@line]`; quote `"->next"` (text starting with `->` is an argument; put `--` before other text starting with `-`) |
| The text has thousands of hits: where do they cluster? | `search TEXT --group dir` (or `func`, `file`); `--files` for the file names with counts |
| Is this line compiled in? | `ifdef FILE:LINE --config FILE` (each `#if` on, off or undecided, with the names that decide it; in a Kbuild tree also the Makefile lines that build the whole file); without a profile it only reports the guard |
| A state machine | `states VAR` (`--type T` when the member name is shared, like `state`; states set through `WRITE_ONCE(s->st, X)` or a macro that assigns its argument are seen, but a setter macro that names the member itself, such as `SET_STATE(s, X)`, is not, so check `refs VAR --assign` too) |
| Where to start reading / what depends on what | `structure`, `structure DIR` (see below) |
| What does part A use from part B? | `structure --from A --to B`, with the labels of an `A>B` edge |
| Is F recursive? Any recursion or include cycle here? | `path F F`; `cycles DIR` (direct calls only); `cycles DIR --includes` |
| Which functions or headers are central here? | `hubs DIR` (fan-in and fan-out); `hubs DIR --headers` |
| Draw it | add `--format dot` or `--format mermaid` to callers, callees, path, impact, states, includes, includers or cycles |

`NAME@FILE` picks one of several same-named functions (static ones in different files) in
`callers`, `callees`, `impact`, `path`, `body`, `def` and `context`. Add `--json` to any
command for the full data; `--max-chars N` cuts a long answer (0 for no limit, else at
least 300; the MCP tools cut at 24,000 characters by default, keeping the hint lines, and
take the same 0 for no limit). Through a pipe the CLI cuts text at 24,000 characters unless
`--max-chars` or `CTRAIL_MAX_CHARS` says otherwise (0 = everything). A cut answer ends with
the left-out rows counted per directory: pass one of them to `--dir` next instead of asking
for everything. `callers NAME --group dir` (or `file`, `func`) counts the callers when there
are many; `--format loc` prints `FILE:LINE:COL: text` rows.

## C++ qualified names

`ns::foo`, `Class::method` and `::foo` work in `def`, `body`, `callees`, `callers` and
`context`, picked by the class, namespace or struct scope in the ctags index (`scope` in
`def --json`); `NAME@FILE` still combines with them. `callers` drops calls written with
another scope and counts them in the hint. `refs` searches the last name only and says the
scope is not checked. Not seen or not told apart: member calls like `w.draw()` as callers of
`Widget::draw`, `ns::foo(1)` vs a global `foo` in `callees`, overloads, templates, operators
and destructors.

## The structure map

`structure` folds the gtags index into "which part of the tree uses which" (`from>to:count`).
The first call needs `structure --build` (MCP: `index` with `only: "structure"`; seconds on a mid-size tree, about a minute on a
kernel-size one; ask the user before building on a large tree); later calls answer at once.

Use it for:

- a first look at an unfamiliar tree: `structure` (`--depth N` folds at a fixed directory
  depth instead of the automatic split)
- module-level "who depends on X": `structure X` (incoming, internal, outgoing; `--files` lists
  the files inside X one by one)
- "what does A use from B": `structure --from A --to B` with the two labels of an `A>B` line,
  asked the same way as the answer it came from (same focus, `--files`, `--depth`). Each
  symbol comes with its defining file and the files using it; pass the names to `def` or
  `callers`. A cut list says how many were left out (`--top` shows more)
- layering checks: an edge that should not exist (a low layer using a high one)

Do not use it to trace one function: use `callers`, `path` or `body`. It is name-based from
the gtags index: dependencies through function pointers are not seen, and same-name symbols
are left out (the answer says how many), as are short names such as `addr` or `flags` that the
using files only have as local variables (named in the answer). MCP: the `structure` tool takes `focus`, `depth`,
`files`, `from`, `to`, `top` and `build`.

## Reading the rows

Rows in `callers`, `callees`, `refs`, `path` and `impact` carry markers:

- `[when case ST_IDLE; if !err]` — the run-time conditions around that line: enclosing
  `if`/`else`/loop/`case`, and `!(x)` for an earlier `if (x) return`.
- `[#if CONFIG_X]` — the preprocessor conditions around it. `(likely compiled out: ...
  defined nowhere in the tree)` or `(likely compiled in: ...)` when the flag has no
  `#define`, no `-D` in a build file and no Kconfig entry; a generated header or the build
  command can still set it, so say "likely". `(set by configure, not decided here: X at
  config.h.in:N)` means a configure template lists X: it is undecided, not off. On a partial
  tree whose Kconfig files `source` missing files, a `CONFIG_X` found nowhere is shown as
  `not defined in the tree (the config may be missing: ...)` with no guess. With a build
  profile the guess is replaced by `built by the profile`, `compiled out by the profile` or
  `profile does not decide`. A `--config` that is a template (`*.h.in`) leaves its `#undef`
  lines unknown.
- `-> FILE` — when a name has several definitions, which one the call reaches (static ones
  only from their own file). A trailing `?` is a guess by directory: the linker decides.
- `[pointer table: struct ops .read]` — the function sits in that table; rows under it marked
  `[calls through .read]` call through the member with a receiver of that type.
- `[via macro CALL_FOO]` — the call is made by a macro whose body calls the function.
- `[calls it through parameter #N]` — under a row that passes the function as an argument
  (`fire(on_event)`, `qsort(..., cmp)`): where the receiving function calls that parameter.
- `[grammar rule action ...]` / `[lexer rule action ...]` (callers) — the call is in the C code of
  a yacc or lex rule; the row is named after the rule (lex: the pattern). The generated parser
  calls it, so it is not walked further up.
- `(#define M)` (callers) — the name only appears in the body of macro `M`: not a call and not a
  registration. `callers M` follows the macro.
- `[passed to unregister_x ...]` (callers) — the function (or the table holding it) is only
  handed to a function that removes it; not a path to a call, not walked.
- `[not walked]` — `callers --depth` stopped walking up (150 functions or 20 s); narrow it.
- `+N more call(s) in this function` (callers) — the same caller calls it again on these lines.
- `[as member]` / `[as var]` (refs) — the name is used as a struct member or as a variable.
  Use `--global` or `--type T` to keep one of them.
- `through pointers` (callees) — each call through a member or pointer variable with the
  number of functions it can reach and up to 5 names, found the way `targets` finds them.
- `via pointer fp` (callees) — called through a local pointer; the functions assigned to it.
  `set from ...` names the call or member the pointer was filled from.
  `parameter #N` — called through a parameter: run `callers F --arg N` for what is passed.
- `path` rates each hop `high`/`medium`/`low` and the path by its weakest hop. `high` means
  the next definition is pinned down, not that the call runs: a path is a chain in the code,
  not proof it executes. `low` also marks a pointer hop joined by member name with an unknown
  holder type, a function passed to a function outside the tree (`get_tree_bdev(fc, f)`,
  assumed to call it back), and two calls under `#if X` and `#if !X` on one path. With no
  path (or only a pointer path) it lists where the search stopped: pointer calls with no known
  target (run `targets FILE:LINE` on them), calls to functions or macros not defined in the
  tree, `##`-built names, and functions passed to outside functions. The `searched:` line
  says how far it went; "stopped by the visits/time budget" or "followed only in part" means
  a path may still exist. If FROM has no definition it says so and searches nothing: try
  `callers TO --depth 3`.

## Bug hunting

When the report has a log or error message, start with `logsite "TEXT"`, not grep: it gives
the lines that print it, best first, each with its function, the `when` conditions and `#if`.
Many places tied for the best score mean the same text is printed from several sites: ask for
the lines logged with it (detail, context) and run `logsite` on those, count them per folder
with `--group dir`, or narrow with `--dir`. Keep the level (`ERROR:`) in the pasted line: sites
that print at another level rank lower.

When the report has a backtrace (gdb `bt`, a sanitizer report, a kernel oops, a Windows call
stack), paste it into `stack` first. Each frame is mapped to its definition (a same-named
static is picked by the frame's file or by the caller), and each hop is marked `direct call`,
`through macro`, `through pointer ->m` (also a function registered at run time, such as a
softirq handler), `passes it as a function pointer` (named as an argument, as in
`INDIRECT_CALL_2(...)` or a hook's okfn), `through G (inlined?)` (G, or `G -> H`, is not in
the stack) or `NOT SEEN`. A NOT SEEN hop is where to look: a tail call, a callback stored
where the text does not show, or a stack from another build. Frames marked `?` in an oops are
left out of the links. `next:` skips an error-report function entered through a macro
(`ereport` -> `errfinish`) and names the frame that raised it.

1. `context F` for the function in the report (or `def` + `body`).
2. Follow the `*` callees with `context` or `body`; for a call through a function pointer,
   `targets FILE:LINE` lists the functions that member can hold (`.m = f`, `p->m = f`, and
   tables filled by position). A target reported as a parameter means "follow the callers of
   that function", with `callers G --arg N`.
3. `callers` (depth 1, then again on the caller you care about) to see how it is reached;
   `path ENTRY F` when you know the entry point. `path` also crosses function pointers when
   no direct chain exists, and otherwise lists where the direct calls end.
4. For a bad value: `refs VAR --assign` or `refs VAR --group value,func` finds every write,
   each with the conditions it runs under. `macro NAME` turns flag names into numbers you can
   compare with a log, and `value N --prefix P` turns a number from a log back into a name
   (`--bits` splits a flags value into its single-bit names and says what bits are left);
   `callers F --arg N` shows who passes NULL or which lengths, and `--value V` keeps only the
   calls passing V (text, regex, or the same macro value, so aliases count).
5. For a hang or a lock warning, `locks F` and `callers F --held`; for a leak or a missing
   cleanup on an error path, `exits F`; for "where can this fail", `raises F`.
6. Read each candidate function once. Group `search` hits by their `[func@line]` first.

## Impact analysis

1. `impact X` (default depth 3), or `impact --diff FILE` for a whole patch. It works for
   functions, macros, globals, types and struct members: for a non-function it starts from
   the functions that use it.
2. Read the levels from the top: depth 1 is what touches `X` directly. Rows carry the `when`
   and `#if` markers above.
3. A function in a pointer table is followed through the table's member to the code calling
   through it, for every member that holds it; the table does not take a level of its own.
   Uses of the table through other members, or of the table itself (`&ops` compared or
   stored), are not walked; a `table ...: not followed` line counts them, and
   `[called through .m: no call site in the tree]` means the caller is outside the tree.
   `impact --diff` walks the same way from each change, and each row names its parent. `[called only through pointers]` marks a function with no direct callers.
4. `entries` are functions nothing calls within reach: public API, callbacks or `main`.
5. For a header, a macro or a struct layout, `includers FILE` gives the source files that
   recompile, which bounds what can change even where calls are not visible.

## How far to trust an answer

- **Calls through function pointers** are followed where the functions are put into a member
  or a pointer variable by name or by position in a table of a known type (including a table
  filled by `#include`-ing a list header under a local `#define`), and through local
  pointers. A pointer copied from another variable, or a table built at run time, is not
  seen. "No callers" still means "no callers seen", not "unused".
- **Closing the pointer caveat.** It is a default, not a verdict; close it when you can:
  - a `static` function is callable only from its own file (and from `.c` files joined to it by
    `#include "part.c"`), so those files are the whole search;
  - an indirect call needs the address taken somewhere (`.op = F`, `ops->op = F`, `&F`), and
    that is text: if `refs F` accounts for every use (definition, prototypes, the direct
    calls) with no address taken, a hidden caller has nowhere to come from;
  - `refs F` and `callers F` agreeing, with neither capped, is independent support.
  When you did that accounting, say "complete"; when you could not, keep the caveat.
- **Macros.** Calls through wrapper macros (two levels) are shown when the function has few
  direct callers; calls generated by token pasting (`##`) are not.
- **`#if` is evaluated only with a profile.** Without one, code under `#ifdef CONFIG_X` is
  listed like any other code, with the condition on the row: report the guard. With one,
  trust `compiled out by the profile` as far as the profile itself: names it does not give
  stay unknown, `#define`s in other headers are not followed, and Kconfig `select` / `depends
  on` are not read. `--only-built` drops compiled-out rows and says how many.
- **`callees` confidence**: `high` — one definition or a clear winner; `medium` — the best of
  several; `low` — no definition, or same-named candidates spread across the tree. Re-check
  `low` with `def NAME --file CALLER_FILE`. Being the only candidate is not enough: a
  definition that is static in another file, or static in a header the caller is not seen to
  include, is `low`, marked `not visible` with the reason (JSON `why`, `not_visible`) and not
  followed. The call may reach a function outside the tree. An include proves visibility
  only when it is sure: under `#if 0` (or a branch the profile makes false) it does not count,
  and under an unknown condition, through a guessed same-named header, or with includes that
  could not all be followed, the static stays a candidate (`medium`, with the reason). Pass
  the build's profile to settle `#ifdef`-guarded includes.
- **Capped lists** say so ("capped", "truncated", "... N more", "output cut"; JSON
  `truncated`). A capped list is a sample: narrow with `--dir`, `--filter` or `--assign`
  (they apply before the cap).
- **Empty vs failed.** A search that could not run (cancelled, timed out, bad regex, ripgrep
  error) fails with the reason; an empty answer means nothing was found. `context` marks a
  part it cut or could not read as `partial` or `failed` (JSON `sections`), so an empty
  callers list there is "none found" only when that section is `ok`.
- **Hints.** An empty answer usually comes with a `hint:` line saying why (no index, a
  macro without a line number, a glob that matched nothing). Read it before concluding.
  "no symbol named 'X' in the index" means the name is not defined anywhere in the tree (a
  typo or an old name), not that X has no callers; it lists up to 5 close names to retry with.
- **Static functions in headers.** One is the sure target only when the caller's file is
  seen to include that header; otherwise it is a candidate, and `path` rates the hop medium
  with the reason.
- **Same-named headers.** `includes`/`includers` follow the `-I` order when it is known
  (`"include"` in `.ctrail/config.json`, `compile_commands.json`, or a Linux kernel or
  `src/include` layout; `status` shows which). Otherwise they link the nearest header and
  list it as guessed (JSON `guessed`, the others in `others`): the build's `-I` order decides.
- **Which index answered.** Functions and macros come from gtags; struct members and many
  struct, union and enum tags exist only in ctags, so `sym`, `members`, `value` and `hooks`
  need the ctags index, and `typeof`, `targets` and `enum` find less without it. When the two
  disagree on a function or a macro, prefer gtags: `def`, `callers` and `refs` read gtags
  first, so the answers you build on are drawn from its lines.
- **Same name, different symbol.** C keeps struct tags and functions apart, so `def X` can
  return both `struct X` and the function `X`. Check `kind` against what you were asked.
- **Excluded paths.** `status` lists the patterns in `.ctrail/config.json`. When an answer
  is empty and an exclusion covers the place you expected, say so; do not work around it with
  your own grep — the user excluded it on purpose.
- **Files outside the indexes.** Code in Pro*C / ECPG (`.pc`, `.pgc`), lex/yacc (`.l`, `.y`),
  X-macro tables (`.def`) and fragments (`.inc`) is often not indexed, so `callers`, `refs`
  and `def` do not see it. `status --coverage` counts such files per extension and directory;
  when the caller may sit in one of them, use `search` there before saying "no callers".
- **Counting with `--group`.** Only `value` counts writes by itself; `func` and `file` count
  every use, reads included. Add `--assign` to count writes per function or file.
- **`--type`** keeps a member's uses whose receiver resolves to that struct (typedefs and
  chains such as `s->statem.state` followed; every use on a line is checked, so a line with
  `a->x + b->x` is kept when either receiver is that struct). Uses whose receiver cannot be
  typed (a cast, a `void *`, a member name passed to a macro or `offsetof`) are left out of the
  list, counted, and listed under "maybe" (`impact --type` names them under "not followed").
- **Writes through calls.** `--assign` counts `WRITE_ONCE`, `atomic_*`, bit operations,
  `memcpy`/`memset` destinations, and macros or short functions whose body writes the argument
  (`ItemPointerSet(&t->t_self, ...)`), tagged `[via NAME]`. An address passed to a function whose
  body is not read (too long, a function pointer, outside the tree) is not counted as a write but
  listed under "may write"; a `const T *` parameter is a read.
- **`unused`** reads a static function's own file, including files it includes from its own
  folder. A listed function means no use was seen there; names built with `##` and uses in
  generated files missing from the tree go under "may be used", and those can still be used.
  Neither proves that deleting the function is safe. A row under `#if` shows the condition;
  "compiled out" (`#if 0`, `#ifdef NOT_USED` with the flag set nowhere, off in the profile)
  means the function is not built at all, which is a different finding from "no use seen".
- **`targets` by position** counts members in the order the struct declares them; a nested
  struct in the body can shift the count, so open a `by position` line before relying on it.
- **`logsite`** matches the fixed parts of the text against format strings in the order
  they appear, checking each value against its `%` specifier; it never runs the code. `matched
  whole format` is a full match; `matched N/M format chars` is partial (the message may be
  built in pieces, or come from another version). A message assembled at run time from
  several strings can match only in part, or not at all.
- **`value`** needs the ctags index, and `enum` finds fewer enums without it. A member after an `#if` that changes the count
  has no value. Without `--prefix`, `value` matches only `#define`s written as a plain number;
  with it, expressions are computed too. A match is "this name equals N", not "this name was
  used": several families can share a number, so pick the prefix from the code that logged it.
- **`locks`** reads one function path by path. Locks are matched by the text of their
  argument (no aliasing), a lock taken inside a callee is seen only when the callee's name
  looks like a lock call or when `x = F(...)` calls an `F` that returns with `x` locked (read
  one level down, marked `returns it locked`), loops are walked once and only the first `#if`
  branch is read. `?` means held on some paths only. Critical sections
  (`START_CRIT_SECTION`) are held states too. Calls to macros and getters are left out of the
  call list unless `--all`. A lock API or another begin/end pair can be added under `"locks"`
  in `.ctrail/config.json` (`"arg": 0` for a pair without an argument). `callers F --held
  --depth 2` also shows the locks held by the callers above. `lockdep_assert_held(&l)`,
  `__must_hold(&l)` and `Assert(LWLockHeldByMe(l))` count as held (`asserted`): a caller of such
  a function with `none seen` either takes the lock higher up or is a finding. `refs NAME
  --held` marks each line with the locks held there. Read the lines before reporting
  a leaked lock.
- **`exits`** pairs acquires with releases by name (malloc/free, get/put, open/close, lock
  pairs, `X_new`/`X_free`). A flagged path is a candidate: it is not flagged when it is the
  acquire's own failure check, returns the variable, hands it on or passes it to a
  `*free`/`*put`/`*release`/`*destroy`/`*close` call, but ownership moved some other way is not
  seen. An allocation stored in a member of an object from outside (a parameter, a global) is
  that object's once stored, unless the function frees that member on its error paths. Read
  the label comment shown under each label (it often says cleanup is skipped on purpose).
  `<as 6216>` in `[when]` means the conditions of that row, then the ones listed after it.
  Paths that jump backward can be missed.
- **`raises`** finds error calls (PANIC, BUG, abort, exit, FATAL, ERROR, WARN, assert, OpenSSL
  errors, ...) in the callees, with the chain and `[when]` of each. It follows a few calls
  through function pointers to their targets (hop `through ->m`) and lists the ones it did not;
  run `raises` on a target from that list. It reads the more likely callees first and stops at
  200 functions or 20 s: an empty level is "not seen", not "cannot happen". "unrecognized ..."
  default branches come last; with `--level ERROR`, sites whose level is a variable stay in.
- **`members --layout`** is an estimate: natural alignment, the first branch of each `#if`,
  `packed`/`aligned(N)` read, `#pragma pack` not. After a member whose size it cannot tell,
  offsets are `+N` from the end of that member; check an offset against the compiler before relying on it.
- **`expand`** uses the `#define`s in the tree. With several, the marked one is a guess unless
  a profile chose it; pick another with `--use NAME=FILE[:LINE]`. For a large macro
  (`list_for_each_entry`), `--depth 1` shows only the first step and `--keep A,B` leaves the
  named macros unexpanded (MCP `depth`, `keep`). A macro with no `#define` in
  the tree (system headers) is left as it is.
- **`unused --global`** reads the gtags reference index: rows in "maybe" (assembler, linker
  scripts, `##`, strings, weak definitions, API-marked headers) need a look, and names used
  from outside the tree (a library's users, plugins) are not seen.
- **`macro`** follows C int (32-bit) and unsigned rules for literals, refuses overflow and
  too-wide shifts, skips casts to integer types, evaluates `#if` only with a profile, flags a name with
  several `#define`s, and gives no value when they disagree; the hint names identifiers with
  no `#define` in the tree (often from a generated header).

## Build profile

`--define NAME[=VALUE]`, `--undef NAME` (repeatable) and `--config FILE` (a Linux `.config`, or a
header of `#define` lines such as `autoconf.h` or `pg_config.h`) work on `callers`, `callees`,
`path`, `impact`, `refs`, `ifdef`, `expand`, `macro`, `enum`, `value`, `raises`, `exits` and
`hooks`. `expand`, `macro`, `enum` and `value` also take the values it gives
(`--define BLCKSZ=8192` makes `BLCKSZ` 8192) and skip `#define`s it compiles out, which settles
a macro defined differently under `#ifndef __KERNEL__`; `--no-profile` ignores
the default from `.ctrail/config.json`. MCP inputs are `defines`, `undefs`, `config`,
`only_built` and `no_profile`. `--only-built` (callers, callees, path, impact, refs) drops
compiled-out rows; `path` never uses a compiled-out call. Use `ifdef FILE:LINE` with the profile
to answer "is this built?" rather than reasoning about the flags yourself. In a Kbuild tree it
also reads the Makefiles: `file built only when` lists the `obj-$(CONFIG_X) += foo.o` /
`foo-$(CONFIG_Y) += bar.o` / `obj-$(CONFIG_Z) += dir/` lines the file depends on, and the answer
includes them (rows show `[file built only with CONFIG_X (Makefile:LINE)]`). An `unknown (...)`
frame, or a note that a directory's Makefile is missing or not checked, means that part was not
read: say "not decided", not "built". In other build systems (autotools, CMake) whole-file
conditions are not read, so `ifdef` only speaks for the `#if` around the line; check the build
file yourself before saying a file is built.
An `#else` row shows the condition it is taken under: `[#if CONFIG_X (else)]` is the `#else` of
`#ifndef CONFIG_X`, built when `CONFIG_X` is set.

## Reporting

- State the limit in the same sentence as the finding, not as a paragraph of caveats:
  "`F` is called from 3 places in `foo.c`; calls through function pointers would not show."
- Never write a `file:line` that did not come out of a tool's answer.
- Do not turn "no direct chain seen" into "unreachable", or "0 results" into "does not
  exist"; say "likely" for the `#if` judgements made without a profile, and name the profile
  when you used one.
- `locks`, `exits` and `raises` give candidates: read the lines before calling one a bug.
- If the index is stale, say so next to the locations.
