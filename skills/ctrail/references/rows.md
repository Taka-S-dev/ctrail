# Reading the rows

Read this when a row carries a marker you do not recognise. Rows in `callers`, `callees`,
`refs`, `path` and `impact` carry these:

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
  lines unknown. An `#else` row shows the condition it is taken under: `[#if CONFIG_X (else)]`
  is the `#else` of `#ifndef CONFIG_X`, built when `CONFIG_X` is set.
- `[file built only with CONFIG_X (Makefile:LINE)]` — in a Kbuild tree with a profile, the
  Makefile line the whole file depends on.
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
- `[as member]` / `[as var]` (refs) — when the name is defined both as a struct member and as a
  variable, how this line uses it. Use `--global` or `--type T` to keep one of them.
- `[via NAME]` (refs `--assign`) — the write is made through a call or macro (`WRITE_ONCE`,
  `ItemPointerSet`).
- `through pointers` (callees) — each call through a member or pointer variable with the
  number of functions it can reach and up to 5 names, found the way `targets` finds them.
- `via pointer fp` (callees) — called through a local pointer; the functions assigned to it.
  `set from ...` names the call or member the pointer was filled from.
  `parameter #N` — called through a parameter: run `callers F --arg N` for what is passed.
- `not visible` (callees) — a same-named definition the caller cannot reach (static in another
  file, or in a header it is not seen to include); JSON `why`, `not_visible`.

## `path`

`path` rates each hop `high`/`medium`/`low` and the path by its weakest hop. `high` means
the next definition is pinned down, not that the call runs: a path is a chain in the code,
not proof it executes. `low` also marks a pointer hop joined by member name with an unknown
holder type, a function passed to a function outside the tree (`get_tree_bdev(fc, f)`,
assumed to call it back), and two calls under `#if X` and `#if !X` on one path. With no
path (or only a pointer path) it lists where the search stopped: pointer calls with no known
target (run `targets FILE:LINE` on them), calls to functions or macros not defined in the
tree, `##`-built names, and functions passed to outside functions. The `searched:` line
says how far it went; "stopped by the visits (or time) budget" or "followed only in part"
means a path may still exist. If FROM has no definition it says so and searches nothing: try
`callers TO --depth 3`.

## `impact`

Depth 1 is what touches `X` directly; rows carry the `when` and `#if` markers above. A
function in a pointer table is followed through the table's member to the code calling
through it, for every member that holds it; the table does not take a level of its own.
Uses of the table through other members, or of the table itself (`&ops` compared or stored),
are not walked; a `table ...: not followed` line counts them, and
`[called through .m: no call site in the tree]` means the caller is outside the tree.
`[called only through pointers]` marks a function with no direct callers. `impact --diff`
walks the same way from each change, and each row names its parent. `entries` are functions
nothing calls within reach: public API, callbacks or `main`.

## `stack`

Each frame is mapped to its definition (a same-named static is picked by the frame's file or
by the caller), and each hop is marked `direct call`, `through macro` (also two levels, such as
`ereport` -> `errfinish`), `through pointer ->m` (also a function registered at run time, such
as a softirq handler), `passes it as a function pointer` (named as an argument, as in
`INDIRECT_CALL_2(...)` or a hook's okfn), `through G (inlined?)` (G, or `G -> H`, is not in
the stack) or `NOT SEEN`. A hop marked `registered at run time ... assumed, not matched`
(a work item or a thread function handed to `INIT_WORK` or `kthread_create`, then called
through a pointer) is likely, not verified. A NOT SEEN hop is where to look: a tail call, a callback stored
where the text does not show, or a stack from another build. Frames marked `?` in an oops are
left out of the links. `next:` names the frame to read first, past an error-report function
entered through a macro (`ereport` -> `errfinish`).

## `message`

`text:` rows come from resource and language files. `text reached through a table row` pairs the
name with what is in the same `{ }`. `text IDs on the lines after a check` are only near in the
source: read the lines before saying one leads to the other. `matched by the number` may belong to
another header's numbering.

## `logsite`

`matched whole format` is a full match; `matched N/M format chars` is partial (the message
may be built in pieces, or come from another version). Many places tied for the best score
mean the same text is printed from several sites.
