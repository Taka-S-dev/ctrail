# ctrail commands in detail

Read this when the short table in SKILL.md does not name the flag you need. `ctrail COMMAND -h`
prints every flag of one command with an example.

## Every question and its command

| Question | Command |
|---|---|
| Which line printed this log / error text? | `logsite "TEXT"` — paste the line as it is, before any grep; `--group dir` when many places print it |
| What does this message ID / error constant say on screen, and where is it raised? | `message NAME` — value, text in the resource and language files, table rows that pair it with another ID, and the lines that pass, set, return or compare it |
| A crash came with a backtrace / oops | `stack` with the trace on stdin (or as one argument) — each frame's definition and whether each frame calls the next |
| Everything needed to read `F` | `context F` — signature and comment, the body (long ones keep the key lines across the whole function: critical sections, locks, WAL and journal calls, error sites, gotos, returns and the interesting calls, and count and name the skipped ranges), the calls worth following ranked most interesting first, where its pointer calls go, its callers with their conditions, the structs in its signature |
| The report names several functions | `context A B C` (up to 5 names) — each one, led by the call paths linking them (one call instead of several `context` and `path`) |
| Where is `F` defined? | `def F` (several at once: `def A B C`; `--info` adds signature and comment) |
| What does `x` mean on this line? | `def x --at FILE:LINE` (a parameter or local there wins) |
| I don't know the exact name | `sym 'recipe.*(save\|write)'` (`^` and `$` anchor it; `--kind func`) |
| Who calls `F`? | `callers F` (start at depth 1) |
| Who passes what to `F`? | `callers F --arg 2` (each call's 2nd argument, counted by value) |
| What does `F` call? | `callees F` — `*` marks the ones worth following |
| What does this branch / case call? | `callees FILE:START-END` (also when `F` is defined by a macro) |
| Where does a call through `s->ops->read(...)` go? | `callees F` already names up to 5 targets per call; `targets FILE:LINE` for all of them, or `targets read --type OPS` |
| What is stored in this hook variable / who calls through it? | `targets HOOK` / `callers HOOK` |
| How does `A` reach `B`? | `path A B` — not `callers --depth N`; `path A B --all` for other routes (up to `--max`, default 3, max 10) |
| Who uses / writes / reads this field, global or macro? | `refs NAME` / `refs NAME --assign` / `refs NAME --read` |
| ... through one receiver | `refs NAME --receiver MyProc`: the receiver is matched exactly as written (spaces dropped, `.` and `->` alike), and members embedded in it are included (`MyProc->vxid.lxid`), a further pointer hop is not (`MyProc->next->x`); `--receiver 'MyProc*'` keeps every receiver whose text starts with `MyProc` (also `MyProcPort`) |
| ... of one struct | `refs NAME --type T` (`refs state --assign --type OSSL_STATEM`); `--type T.m` for a member of the unnamed nested struct `m` (`--type T` covers it too); `--global` for the variable without same-named members |
| Which value is set by whom? | `refs NAME --group value,func` (with `--type T` for one struct's member) |
| What fields does this struct have? | `members TYPE` (declaration order, typedefs followed; `fp` = function pointer) |
| Offsets / size of a struct, padding | `members TYPE --layout` (`--abi ilp32` or `llp64`); an estimate |
| What type is `s->method` here? | `typeof FILE:LINE 's->method'` (quote it: `>` is a shell redirect) |
| What is the value of this flag / constant? | `macro NAME...` (also constants built with function-like macros such as `BIT(1)`) |
| What does this macro-heavy line really say? | `expand FILE:LINE` or `expand 'EXPR'` (`--steps`; the `#define` used is marked when there are several) |
| What values does this enum have? | `enum TYPE` (or `enum MEMBER` for the enum it belongs to) |
| The log says `state=7`: which constant is that? | `value 7 --prefix TLS_ST_` (`--bits` for a flags value) |
| What breaks if I change `X`? | `impact X` (`--type T` for a struct member) |
| I change the parameters of `F`: what must change with it? | `impact F --signature` (prototypes, every call with its argument count, calls through the table member holding `F`, places that store `F`, matching function-pointer types, macros with their use counts) |
| Is any static function dead? | `unused DIR` (a listed function: no use seen; "may be used" rows can still be used; neither proves deleting is safe) |
| Is any exported function unused in the whole tree? | `unused --global` (needs gtags; check the "maybe" rows) |
| What can this patch break? | `impact --diff FILE` (a unified diff; `-` reads stdin; git, svn and diff -u all work) |
| What does a header change reach? | `includers FILE` (walks to the end and counts the source files reached; `--count` for the numbers only, `--sources` to list only .c files); `includes FILE` the other way |
| Read one function | `body F` or `body FILE:LINE` (one line: the whole function around it; for a range use `read`) |
| Read a file in Shift_JIS / EUC-JP | `read FILE:START-END` — your own file reader may garble it silently |
| Read one case of a huge switch | `body F --at 120,340` (line numbers) or `body F --containing TEXT` |
| Which locks does `F` take, and is one left held? | `locks F` |
| Which locks are held when `F` is called (`F` ends in `_locked`)? | `callers F --held` |
| Who writes this field, and under which lock? | `refs NAME --assign --type T --held` |
| Does an error path leak memory, a reference or a handle? | `exits F` (`--pair my_get:my_put` for your own pairs) |
| How can `F` fail? Which errors can it end in? | `raises F` (`--level ERROR,PANIC`; `--depth` default 2, up to 5) |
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
| An editor jump list | `--format loc` prints `FILE:LINE:COL: text` rows |

## Common options

- `NAME@FILE` picks one of several same-named functions (static ones in different files) in
  `callers`, `callees`, `impact`, `path`, `body`, `def` and `context`.
- `--json` on any command gives the full data.
- `--max-chars N` cuts a long answer, keeping the hint lines (0 for no limit, else at least
  300). Through a pipe the CLI cuts text at 24,000 characters unless `--max-chars` or the
  `CTRAIL_MAX_CHARS` environment variable says otherwise; the MCP tools cut at 24,000 by
  default and take `max_chars` (0 = no limit, for text, JSON and graphs alike). A cut answer
  ends with the left-out rows counted per directory: pass one of them to `--dir` next instead
  of asking for everything. Over MCP, `file`, `diff_file`, `dir`, `scope` and `focus` must be
  paths under the root.
- `--group dir` (or `file`, `func`) counts instead of listing: `callers`, `search`, `logsite`;
  `refs` groups by `value`, `func` or `file`, two levels like `value,func`. A plain `callers`
  list over 1,000 calling functions holds only the first 1,000 by path (the header says
  "capped ... a sample"); `callers F --group dir` counts every direct call, so use it (or
  `--dir`/`--glob`) for "which subsystems call F".
- Depth limits: `callers` and `callees` 1–5 (default 1), `raises` 1–5 (default 2), `impact`
  1–6 (default 3), `path` up to 10 hops (default 4), `includes` up to 6, `includers` walks
  until nothing new appears (up to 30). A larger value is lowered to the limit, and the answer
  says so.
- Time and size budgets: `callers --depth` stops walking up at 150 functions or 20 s (rows
  marked `[not walked]`), `raises` at 200 functions or 20 s, `path` at its visits or time
  budget (the `searched:` line says which). A stopped search is not a "no".

## MCP

`ctrail mcp` serves the questions as tools named like the commands. `impact --diff` is the
`impact_diff` tool, which takes `diff` (the text) or `diff_file` (a patch file under the root,
so the patch need not be pasted). The structure map is built with `index` and
`only: "structure"` (`structure --build` in the CLI); the `structure` tool takes `focus`,
`depth`, `files`, `from`, `to` and `top`. Build-profile inputs are `defines`, `undefs`,
`config`, `only_built` and `no_profile`. Hints and errors name the tools' arguments.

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
The first call needs `structure --build` (MCP: `index` with `only: "structure"`; seconds on a
mid-size tree, about a minute on a kernel-size one; ask the user before building on a large
tree); later calls answer at once.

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
using files only have as local variables (named in the answer).
