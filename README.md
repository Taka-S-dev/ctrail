# ctrail

English | [日本語](README.ja.md)

Read C/C++ code through gtags, ctags and ripgrep — for bug hunting and impact analysis, by an
AI agent or by hand. One Go binary: a command line, and the same questions as MCP tools.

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

It runs only when called: nothing stays resident, and there is no GUI. Output is short text
meant to be read first; `--json` gives the full data, and `--format loc` a jump list for an
editor.

## Install

Download the archive for your OS from
[Releases](https://github.com/Taka-S-dev/ctrail/releases) and put `ctrail` on `PATH`.
With Go installed, this builds it instead:

```sh
go install github.com/Taka-S-dev/ctrail@latest
```

It calls these programs, so put them on `PATH`:

| Program | Used for | Without it |
|---|---|---|
| [ripgrep](https://github.com/BurntSushi/ripgrep) (`rg`) | text search, `logsite`, `sym`, fallbacks | a command that needs it stops with "ripgrep (rg) is not installed or not on PATH"; other answers that may be missing parts (pointer targets, wrapper macros, `#if` notes) end with a warning; `includes` and `includers` walk the tree themselves |
| [GNU Global](https://www.gnu.org/software/global/) (`gtags`, `global`) | definitions, callers, references, structure map | slower text-based fallbacks, capped caller lists |
| [Universal Ctags](https://ctags.io/) (`ctags`) | symbol name search, kinds, struct members and types | no `sym`, `members`, `value` or `hooks`; `typeof` and `targets` cannot follow a member (`a->b`) to its struct; `enum` and definitions come from gtags or text |

On Windows: `scoop bucket add extras`, then `scoop install ripgrep global universal-ctags`.

## Use

```sh
cd path/to/c-project
ctrail status        # are the indexes there and fresh?
ctrail index         # build GTAGS and tags (--update to refresh gtags)
ctrail def ssl3_read_bytes
ctrail callees ssl3_get_record
ctrail path main rx_parse
ctrail impact hand_state
```

| Command | Answers |
|---|---|
| `status` | the root, whether the indexes exist and are fresh, the source files changed since indexing, what to do next; `--coverage` counts the source-like files the indexes leave out (`.pgc`, `.pc`, `.l`, `.y`, `.def`, `.inc`, C files gtags skipped) per extension and directory, with how to include them; `--watch` keeps showing the progress of index builds at the root, whoever runs them |
| `index [--update]` | builds or updates the gtags and ctags indexes, both at once, with progress on stderr; a rebuild is made aside and swapped in, so the old index answers until then and survives a stopped build. When an agent or the MCP server builds (not when you type it in a terminal), a new terminal window opens showing the progress and closes a few seconds after the end (it stays open on a failure); `CTRAIL_PROGRESS_WINDOW=0` or `"progress_window": false` in `.ctrail/config.json` turns that off |
| `context NAME\|FILE:LINE` | one function in one answer: signature, comment, body (a long one keeps its key lines across the whole function: critical sections, locks, WAL and journal calls, error sites, gotos, returns and interesting calls, with the skipped line counts), the calls most worth following ranked first, where its pointer calls go, callers, types; a part that was cut or could not be read is marked partial or failed, not shown as empty (JSON `sections`); `--max-chars` shrinks the body first and keeps the top calls and callers; `context A B C` (up to 5 names) gives each of them, led by the call paths linking each name to the next |
| `def NAME...` | where each name is defined (gtags → ctags → rg), functions first; `--at FILE:LINE` for what the name means there, `--info` for signature and comment. When both indexes miss a name, the files where the index sees it are read: a function after a macro call with no `;` is found (engine `text`), and a name made by a macro call such as `DEF_SCSI_QCMD(f)` points at that call (kind `macro_use`; `expand` it) |
| `sym PATTERN` | symbols whose name matches a regex (`^` and `$` anchor it) |
| `search PATTERN` | text search, hits in path and line order (so `--offset` pages are stable); a pattern with Japanese or other non-ASCII text is also looked for in Shift-JIS and EUC-JP files (the hit says `read as sjis`), each hit with its enclosing function and `#if` blocks; `--group func\|file\|dir` counts every hit per function, file or directory instead, `--files` lists only the files with counts |
| `refs NAME` | every use, not only calls, each marked as a member or variable use when the name is both; `--assign` for writes (also through `WRITE_ONCE`, `atomic_set`, `memcpy` and macros or short functions that write their argument; an address passed to a function whose body is not read is listed apart as "may write"), `--read` for reads, `--group value,func` to count, `--type T` for one struct's member, `--receiver EXPR` for uses through one receiver (`MyProc->x`, also `MyProc->vxid.x`), `--global` for the variable only, `--held` for the locks held at each line (as `locks` reads them). `--type T.m` names the member `m` of `T` (for an unnamed nested struct; `--type T` also covers it). When a filter leaves nothing, the hint says how many uses there were and which receivers or types they had |
| `callers NAME` | who calls it, walking up (`--depth`), through pointer tables and wrapper macros; `--arg N` shows what each call passes (with the value once macros are computed), `--value V` keeps the calls whose argument matches V as text, a regex or the same value (`--arg 2 --value BUFFER_LOCK_EXCLUSIVE` also keeps `GIN_EXCLUSIVE`), `--held` the locks held at each call (with `--depth 2` or more, also the locks the callers above hold), `--group func\|file\|dir` counts every direct call per function, file or directory instead of listing them; the first line gives the number of calls, functions and files, and says when the list is capped (over 1000 calling functions it holds the first 1000 by path, a sample; `--group` reads them all). For a function-pointer variable (a hook), the calls made through it. Calls in yacc grammar actions count (the row names the rule); a struct tag of the same name, a `#define` body that only mentions it and an unregister call are not taken as calls or registrations; a `static` is reachable from a `.c` file that `#include`s it or that it `#include`s. Each row links the call line, with the caller's definition line as `(def N)`; `EXPORT_SYMBOL(f)` and similar export lines are noted once, not listed as callers; above a pointer table, only the functions that call the member holding the function are walked further up: one that only returns, compares or measures the table stays a row without callers, and one that uses only other members of it is left out and counted |
| `callees NAME\|FILE:LINE[-END]` | what it calls (or a range of lines calls), each with its definition and how sure that is; `*` marks the ones worth reading (not logging or error-message helpers or short getters); calls through function pointers come with the functions they can reach |
| `targets MEMBER\|FILE:LINE` | which functions a call through a function-pointer member or variable can reach, including arrays of functions (`tbl[i](x)`) and tables whose rows are macros |
| `path FROM TO` | one call path between two functions (`--depth`, default 4, max 10; a larger value says it was capped), through function pointers when needed, rated by its weakest hop; `--all` for several different paths (`--max`, default 3, max 10). A name found nowhere in the index is reported before any search. A system call can be named `sys_NAME`, `__x64_sys_NAME` or `SYSCALL_DEFINE3(NAME)` (also in `def`, `body`, `context` and `stack`) |
| `impact NAME\|--diff FILE` | what a change (or a whole unified diff) can reach: users, then their callers, level by level (a pointer table does not take a level: every call through each member that holds the function is followed, and only those: a use of the table through another member, or of the table itself, is counted and listed but not walked, and a member nothing in the tree calls through says so; `--diff` walks the same way from each change and names the parent of each row); a name the index does not know is answered at once with close names; `--signature` for what a change of a function's signature has to touch (declarations, every call with its argument count, calls through the table member that holds it, places that store it, function-pointer types that match, macros with how often each is used) |
| `body NAME\|FILE:LINE` | the whole function around a name or one line, or only some of its switch cases (`--at`) |
| `locks NAME\|FILE:LINE` | the locks a function takes and releases, the locks held at each call, returns that leave a lock held and releases of a lock not taken on that path. `START_CRIT_SECTION`/`END_CRIT_SECTION` and `HOLD_INTERRUPTS`/`RESUME_INTERRUPTS` count as held states; `buf = F(...)` where `F` returns with `buf` locked counts as taking it (one level). `lockdep_assert_held(&l)`, `__must_hold(&l)` and `Assert(LWLockHeldByMe(l))` count as held from there on, marked `asserted` (also in `callers --held`, which then names the lock the function expects). Calls to macros, getters and common primitives are left out of the call list (counted; `--all` keeps them) |
| `exits NAME\|FILE:LINE` | every `return` and `goto` with its condition, the cleanup under each label, and acquires (malloc, get, open, lock, ...) a path may return without releasing (PostgreSQL pairs such as `AllocateFile`/`FreeFile` and `table_open`/`table_close` are built in, as are `Allocate*`/`Free*` and `Open*`/`Close*` by name); flags on the same acquire and label are grouped, the comment above a label is shown, and each `[when]` repeats only what it adds to the row above; `--pair ACQ:REL` adds pairs |
| `raises NAME\|FILE:LINE` | the error and abort sites reachable through its callees (`--depth`, default 2), by level (PANIC, BUG, abort, FATAL, ERROR, WARN, assert, ...), each with its call chain; calls through function pointers are followed to their targets for a few calls (the others are listed), the more likely callees are read first, and "unrecognized ..." default branches come last in each level; with `--level ERROR` (or FATAL, PANIC), sites whose level is a variable are kept |
| `hooks [DIR\|FILE]` | the global and static function-pointer variables declared there, with every call through them and every place they are set or saved |
| `symbols FILE` | the functions in a file with their line ranges, then its structs, typedefs, macros, globals and prototypes |
| `read FILE[:START[-END]]` | lines of a file, decoded (Shift-JIS, EUC-JP, UTF-16; a file that mixes them with UTF-8 is read line by line) |
| `logsite "TEXT"` | from a pasted log line, error message or format string to the source lines that print it, best first; Japanese messages and Shift-JIS / EUC-JP sources work too. A level written in the line (`ERROR:`) ranks the sites that print at that level above those that print at another (a `FATAL` exit of a tool); `--group dir\|file\|func` counts the places per folder, file or function when many print the same text |
| `message NAME` | from a message ID or an error constant to its value, its text in the resource and language files (`.rc`, `.mc`, `.resx`, `.properties`, `.json`, `.po`, ...; with the language when the file says it), the text reached through a table row such as `{ ERR_X, MSG_Y }`, and the lines that pass, set, return or compare it |
| `stack [TEXT]` | from a pasted backtrace (gdb, sanitizer, Valgrind, kernel oops, WinDbg / Visual Studio, addr2line, or plain names; stdin when no TEXT) to each frame's definition, checking that each frame calls the next: directly, through a wrapper macro (also two levels deep, such as an error-report macro), a function pointer (including one passed by name, as to `INDIRECT_CALL_2` or a hook's callback argument, or registered at run time through a function that stores its argument in a member), or one or two functions missing from the stack (probably inlined); the links it cannot connect are listed at the end, and `next:` names the frame to read first (past an error-report function entered through a macro) |
| `ifdef FILE:LINE` | the `#if` blocks around a line (an `#else` shows the condition it is taken under); in a Kbuild tree also the Makefile lines that decide whether the whole file is built; with a build profile, whether each one is on, off or not decided |
| `states VAR` | a state variable as a transition table, including states set through `WRITE_ONCE` or a macro that assigns its argument (`--type T` for one struct's member) |
| `members TYPE` | the members of a struct or union in declaration order, typedefs followed, with their `#if`, bit widths and array sizes; `--layout` estimates each member's offset and size (`--abi lp64\|ilp32\|llp64`) |
| `typeof FILE:LINE EXPR` | the struct type of `s->method` (or any variable or member chain) at a line |
| `macro NAME...` | the integer value of `#define`s, with the macros it went through; a function-like macro shows its parameters and body |
| `expand EXPR\|FILE:LINE` | an expression or the statement at a line with its macros expanded the way the preprocessor does (`--steps` for each step, `--use NAME=FILE[:LINE]` to pick one of several `#define`s, `--depth N` to expand only N levels, `--keep NAME,...` to leave some macros as they are); also `macro --expand` |
| `enum TYPE\|MEMBER` | the members of an enum with their values, `#if` conditions and comments |
| `value N` | which enum members and `#define`s equal N (`--prefix TLS_ST_` for one family); `--bits` reads N as flags: the single-bit constants that make it up (`value 0x403 --bits --prefix O_` gives `O_WRONLY \| O_RDWR \| O_APPEND`), masks that fit and the bits left over |
| `includes FILE` / `includers FILE` | what a file `#include`s / what includes it, up to the source files a header change reaches (`includers` walks until nothing new appears unless `--depth N`; `--sources` lists only source files, `--dir D` only those under D, `--count` only the numbers) |
| `unused [DIR\|FILE]` | static functions nothing in their own file uses (dead code, forgotten handlers); `--global` for non-static functions nothing in the tree uses |
| `cycles [DIR\|FILE]` | recursion (functions calling themselves or each other) with the call lines; `--includes` for `#include` cycles |
| `hubs [DIR\|FILE]` | the functions with the most callers and callees (calls through function-like macros defined under DIR count); `--headers` for the headers most source files include |
| `structure [DIR]` | which parts of the tree reference which (`--build` first); `--depth N` folds the whole-tree map at a fixed directory depth, `DIR --files` lists the files inside DIR one by one, `--from A --to B` lists the symbols that make up one `A>B` edge with where each is defined and which files use it |
| `mcp` | the same questions as MCP tools over stdio |

Rows in the lists say when a call runs (`[when case X; if !err]`), which `#if` it sits under
(and whether that is likely compiled in or out, when the flag is defined nowhere in the tree;
"set by configure" when a configure template such as `config.h.in` lists it, and "the config
may be missing" for a `CONFIG_X` on a tree whose Kconfig files `source` files that are not
there; with a build profile, what the profile decides instead),
and, for a name defined in several files, which definition a call reaches. `NAME@FILE` picks
one of several same-named static functions.

A command that could not search (cancelled, timed out, an invalid regex, ripgrep failing)
fails with exit code 1 and the reason, including ripgrep's error output (up to 4 KB); an empty
answer always means nothing was found. A list cut by a limit says so (JSON `truncated`).

Exit codes: 0 when the command answered, including "nothing found" and an unknown name (in every
command the answer says the name is not in the index, with close names when there are any); 1 when it could not search (the
reason is on stderr as `error: ...`); 2 for a usage error (a missing argument, an unknown flag, or
a value a flag does not take, such as `--kind function`), checked before any work starts.
Writing into a pipe that closed early (`ctrail --json callers x | head -1`) is not an error.

Flag names follow one convention: `--limit N` caps the rows (`--top` and `--max` still work
where they were), and `--dir DIR` narrows to a folder (the commands that take a `DIR` argument,
`unused`, `cycles`, `hooks`, `hubs` and `structure`, accept `--dir` too). In JSON, an answer that
reports its time as `elapsed` (`"1.569s"`) also has `elapsed_ms` (a number).

In a terminal, a question that takes more than a second shows a line on stderr with the time so
far, erased before the answer; nothing is shown when the output goes to a pipe or a program.

### C++ qualified names

`ns::foo`, `Class::method` and `::foo` work in `def`, `body`, `callees`, `callers` and
`context`: definitions are picked by the class, namespace or struct ctags records for them
(`def --json` rows carry it as `scope`), and `NAME@FILE` still applies. `callers` leaves out
calls written with another scope and counts them in the hint; unqualified calls stay.
`refs` searches only the last name and says the scope is not checked. Member calls such as
`w.draw()` are not found as callers of `Widget::draw`, `callees` may take `ns::foo(1)` for a
global `foo`, and overloads, templates, operators and destructors are not told apart.

### Build profile

By default `#if` conditions are only shown. Tell it what your build defines and it evaluates
them:

```sh
ctrail callers ext4_sync_fs --config .config            # a Linux .config
ctrail refs MaxBackends --config src/include/pg_config.h # a header of #define lines
ctrail path main foo --define USE_SSL --undef WIN32 --only-built
```

`--define NAME[=VALUE]` and `--undef NAME` can be repeated; `--config FILE` reads a Linux
`.config` (`y`, `m` as `CONFIG_X_MODULE`, `is not set`, strings and numbers) or a header of
`#define` lines (`autoconf.h`, `pg_config.h`, including `/* #undef X */`). A relative `FILE` is
read from the current directory when it is there, else from the root; the answer names the
file it used. A default goes in
`.ctrail/config.json` as `{"profile": {"config": [...], "define": [...], "undef": [...]}}`;
`--no-profile` ignores it.

Each row then says "built by the profile", "compiled out by the profile" or "profile does not
decide" (JSON `built`: `yes`, `no` or `unknown`). Names the profile does not give stay
unknown; nothing unknown is taken as false. It is used by `callers`, `callees`, `path`
(`--all` too), `impact` (`--diff` too), `refs`, `ifdef`, `expand`, `macro`, `enum`, `value`,
`raises`, `exits` and `hooks`. `--only-built` drops compiled-out rows from `callers`, `callees`, `path`, `impact`
and `refs`, and says how many it left out; `path` never takes a compiled-out call. `expand`
uses the profile to choose among several `#define`s, and `expand`, `macro`, `enum` and `value`
use the values it gives (`expand MaxHeapTuplesPerPage --define BLCKSZ=8192` puts 8192 in) and
skip `#define`s it compiles out; `raises`, `exits` and `hooks` only mark
their rows. MCP inputs: `defines`, `undefs`, `config`, `only_built`, `no_profile`.

In a Kbuild tree (Linux, or any tree whose `Makefile`/`Kbuild` files use `obj-y` /
`obj-$(CONFIG_X)`), the profile also decides whole files: `ext4-$(CONFIG_FS_VERITY) += verity.o`
means every line of `fs/ext4/verity.c` needs `CONFIG_FS_VERITY`, and `obj-$(CONFIG_X) += dir/`
covers a whole directory. Rows in such a file get `[file built only with CONFIG_X (Makefile:LINE)]`
when the profile turns the file off or does not decide it, and `--only-built` drops a file the
profile leaves out. A `CONFIG_X` set to `m` counts as built; `--undef CONFIG_X` alone counts as
off. A file the Makefile does not list, or a line it cannot read (`$(subst ...)`, `ifeq` on
something other than a `CONFIG_` option), stays undecided. Other build systems (autotools,
CMake, plain Makefiles) are not read for this.

`callers`, `callees`, `path`, `impact`, `states`, `includes` and `includers` (and `cycles`)
print a graph with `--format dot` or `--format mermaid` (MCP `format`) instead of text.
`path F F` looks for a way from F back to itself, so it answers whether F is recursive.

With `--json`, an object answer gets a `warnings` field while the index is stale (array
answers keep their shape; the warning still goes to stderr), and a DOT or Mermaid graph ends
with the warning as a `//` or `%%` comment line. `--max-chars` is 0 (no limit) or at least
300; smaller values are refused. A cut text answer keeps its first lines and its hint lines,
and ends by counting the rows left out per directory (`31 in src/backend/storage/ (12 files)`)
and naming the flags of that command that narrow it. With `--max-chars`, `--json` keeps valid
JSON by dropping list items from the end, deepest lists first, and adds an `output_cut` field
with the number dropped per list; a graph keeps the edges nearest the root and says what it
left out in a comment.

When stdout is a pipe (an agent calling the command from a shell) and neither `--max-chars`
nor `CTRAIL_MAX_CHARS` is set, a text answer is cut at 24,000 characters, as over MCP, and
stderr says so; a terminal or a file gets everything, and so do `--json` and graphs.
`--max-chars 0` or `CTRAIL_MAX_CHARS=0` prints everything through a pipe too. A value over a
command's maximum (`callers --depth 9`, `sym --limit 500`, `search --context 20`) is lowered
and stderr says to what.

`--format loc` (on refs, search, sym, def, callers, callees, path, impact, exits, locks,
raises, logsite, stack, unused, hubs, includes, cycles and states) prints one
`FILE:LINE:COL: text` line per row, which an editor can load as a jump list (in Vim,
`:cexpr system('ctrail refs foo --format loc')`). Paths are relative to the root named on the
first line; lines that are not locations start with `#`; a caller row points at the call line.

The root is the current folder or the nearest one above it with `GTAGS`, `tags` or `.ctrail`;
only if there is none, the nearest with `.git`. Pass `--root DIR` (or set `CTRAIL_ROOT`) to
choose. Paths in the output are relative to it, and you can pass them back as they are. On the
command line, when you stand in a folder inside the root, a relative path (and `.`) is read from
that folder first, as your shell completes it, then from the root; when both have it, the current
folder wins and a note on stderr says so. MCP tools always read paths from the root. Paths that differ only in case are the same file on
Windows and macOS, and different files on Linux.

## With an AI agent

As a command: agents with a shell can call `ctrail` directly. [skills/ctrail/SKILL.md](skills/ctrail/SKILL.md)
tells an agent which command answers which question and how far to trust each answer; copy the
whole `skills/ctrail` folder (`SKILL.md` and the `references/` files it points to) into your
agent's skills folder.

As an MCP server, for example in Claude Code:

```sh
claude mcp add ctrail -- ctrail mcp
```

or in any client's MCP settings:

```json
{ "mcpServers": { "ctrail": { "command": "ctrail", "args": ["mcp"] } } }
```

The server finds the root from the folder it starts in (or `--root`). Its tools have the
command names, except that `impact --diff` is `impact_diff` (it takes the patch text as
`diff` or a patch file under the root as `diff_file`, and the build profile options) and
that the structure map is built with `index` `only: "structure"` (`structure --build` in the
CLI). Every tool is marked read-only (MCP tool annotations) except `index`, which writes the
index files without touching the sources, so a client can let the query tools run without
asking. The input schemas list the allowed values and ranges, so a wrong value (a `depth`
past its maximum, an unknown `kind`) is refused with the valid arguments instead of being
rounded or answered empty. Paths (`file`, `diff_file`, `dir`, `scope`, `focus`) must stay
under the root after links are followed, and a `diff_file` must be a regular file of at most
16 MB; the CLI has no such limit. Hints and errors name the tools' arguments (`dir`,
`index {"update":true}`) rather than CLI flags. Text answers are cut at 24,000 characters,
keeping the hint lines (`max_chars` changes it: 0 for no limit as in the CLI, else at least
300, and the index warning counts toward it). `json: true` returns compact JSON under the
same limit (list items dropped from the end and counted in `output_cut`), and a `format`
graph keeps the edges nearest the root. `context` with `words` splits the limit between the
functions, so each keeps its signature, top calls and callers. `search` returns 100 hits
unless `limit` says otherwise (0 for all). A call that carries a `progressToken` gets a
progress notification every 2 seconds while it runs. A search that could not run comes back
as a tool error, not as an empty answer.

## What it can and cannot see

- Calls are found by name in the source, without compiling it. Calls through function
  pointers are followed where the functions are put into a member or a pointer variable by
  name or by position in a table of a known type (also a table filled by `#include`-ing a list header under a
  local `#define`), and through local pointers; calls through wrapper macros are
  followed two levels deep. A pointer copied from another variable, a table built at run
  time and calls made by token pasting are not seen.
- Linkage decides which of several same-named functions a call reaches: a static one only
  from its own file. When several external definitions exist, the choice is a guess and is
  marked with `?`. A static function is seen as static even when `static` sits lines above
  its name (attributes, a return-type line, comments). One defined in a header is the sure
  target only when the caller's file is seen to include that header; otherwise it is a
  candidate. Only a sure include counts: one inside a branch known to be false (`#if 0`, or
  false under the profile) does not count at all, and one under a condition that is not known,
  one resolved by guess among same-named headers, or a chain of includes that could not all be
  followed leaves the static a candidate, with the reason. `includes` still lists every
  `#include` whatever its condition. `callees` applies the same rule: a single definition that is static in another
  file, or static in a header the caller is not seen to include, is `low` and not followed
  (`not visible`, with the reason), however few candidates there are.
- `path` rates each hop by how well the next definition is pinned down, not by whether the
  call runs: a path is a chain in the code, not proof that it executes. `low` also covers a
  function-pointer hop joined by member name when the holder's type is unknown, a function
  passed to a function outside the tree (`get_tree_bdev(fc, fill_super)`: taken as calling it
  back), and two calls on one path under `#if X` and `#if !X`. `path` tries direct calls
  first and prefers the shortest chain with the fewest pointer hops. It ends with a
  `searched:` line (functions, levels from each end, time, and whether a budget stopped it).
  With no path, or only a pointer path, it lists where the search could not go on: pointer
  calls with no known target, calls to functions or macros not defined in the tree, macros
  that build the called name with `##`, and functions passed to outside functions. If FROM
  has no definition, it says so instead of searching.
- C/C++ files are told by extension, the same for every command: sources `.c .cc .cpp .cxx
  .c++`, headers `.h .hh .hpp .hxx .h++` (case ignored), and `.inc .inl .ipp .tcc` fragments,
  which are read for `#include` but not counted when judging whether the index is stale.
- `includes` and `includers` resolve a header name that matches several files in the tree by
  the `-I` order when it is known: `"include": ["include", "arch/x86/include"]` in
  `.ctrail/config.json`, else the `-I` flags of `compile_commands.json` at the root or in
  `build/`, else a known layout (a Linux kernel tree: `include` before `include/uapi`; a tree
  with `src/include`). `status` says which. Otherwise the nearest one is taken and listed as
  guessed (JSON `guessed`, with the candidates not chosen in `others`). The `-D`/`-U` flags
  every entry of `compile_commands.json` shares become the default build profile. An
  `#include` inside a `/* */` comment is not read.
- `impact --diff` reads deleted and renamed files (git and svn diffs): the functions, macros
  and types in a deleted file are searched by name in the rest of the tree, and the hint says
  the deleted bodies themselves are no longer there to read (JSON `deleted`, `renamed`).
- `#if` conditions are reported, and evaluated only against a build profile you give. The
  evaluation reads the file's own `#define`/`#undef`, `#elif`/`#else` chains and
  `IS_ENABLED()` and friends, but not `#define`s in other headers, and Kconfig `select` and
  `depends on` are not followed: what the profile does not say stays unknown.
- `locks` and `exits` read one function's text in order, path by path, without compiling
  it; they are heuristics and say so in the output. `locks` matches locks by the text of their
  argument (no aliasing), sees a lock taken inside a callee only when the callee's name looks
  like a lock call or the callee returns with it locked (one level), walks loops once and reads only the first branch of an `#if`. `exits` can
  miss paths that jump backward. `raises` looks for error calls in the callees it reaches by
  name (up to 200 functions or 20 seconds); it follows only a few calls through function
  pointers (the others are listed) and does not walk into the error machinery itself
  (`errstart`, `ERR_new`).
- `members --layout` is an estimate from natural alignment (SysV bitfields; MS ones for
  `llp64`), with `packed` and `aligned(N)` read but not `#pragma pack`, and the first branch
  of each `#if` assumed. A member whose size it cannot tell (a type built by a macro) leaves
  the total size unknown and says why; the members after it get `+N` offsets, counted from
  the end of that member.
- `expand` expands with the `#define`s in the tree; when a macro has several, it lists them
  with their `#if` and marks the one it used: the one the profile keeps, else one in the same
  file, else one whose `#if` is not likely off. That choice is a guess without a profile;
  `--use` overrides it. Macros with no `#define` in the tree (`INT_MAX` from the system
  headers) stay as they are.
- `unused --global` needs the gtags index. Entry points, exported names and names listed in
  `.def`/`.map`/export files are left out with counts; names used from assembler, linker
  scripts, `##` pasting or strings are listed as "maybe".
- `unused` (both forms) follows `##` through macros that pass their arguments to other macros
  (up to 4 levels) and names the macro and the line that builds the name on a "maybe" row.
  A row whose definition sits under `#if` shows the condition, and says "compiled out" when
  it is `#if 0`, a flag set nowhere in the tree (`#ifdef NOT_USED`), or off in the profile.
- `hooks` sees only what is in the tree: a plugin that sets a hook from outside is not seen.
- `message` reads the text next to a name as it is written; a text picked at run time, or an ID
  computed from a base, is not found. IDs listed under "after a check" are only near in the source.
- `logsite` matches the fixed parts of a log text against the format strings in the source;
  it does not run the program. When many places print the same text, it says so and asks
  for more of the log.
- `stack` reads names, files and lines from the trace; it does not read addresses, symbols
  or debug info, so a frame with only an address stays unnamed. `NOT SEEN` means no call was
  found in the text, not that the stack is wrong: inlined functions, tail calls and
  callbacks stored where the text does not show all look like that.
- `enum` and `value` need the ctags index. ctags stores no value for a `#define`, so without
  `--prefix`, `value` matches only `#define`s written as a plain number.
- ctags and gtags index a function whose return type is a type-making macro
  (`STACK_OF(X509) *f(void)`) under the macro's name. `def STACK_OF` still answers with the
  `#define`, and `f` is found through the ctags index; with only gtags, `f` is not found.
- An index older than the sources can point at old line numbers and miss code added since.
  `def` and the caller and reference lists match index lines against the current files
  and move them when the line is found again (`healed`), and answers that rely on the
  index end with a warning while it is stale, naming the gtags or the ctags index (`status`
  reports `freshness` for each: fresh, stale or unknown, and lists the source files changed
  since indexing). When files cited in an answer changed after indexing, the warning names
  them ("2 of the 14 files in this answer changed ...: net/rx.c, app/main.c") and says the
  rest are as indexed; when none of them changed, it says so. When the line no longer holds the
  function, `body`, `context` and `callees` look it up again by name in its file, and fail
  with a request to update the index rather than read another function. Code added after
  indexing still needs `ctrail index --update`.
- Answers follow an index rebuilt by another process within about a second, and a rebuild
  by `ctrail index` at once. A file whose size changed under the same modification time
  is read again.

## Files it writes

- `GTAGS`, `GRTAGS`, `GPATH` and `tags` at the root, when you run `index`.
- `.ctrail/` at the root for derived caches (macro names, the structure map). It contains
  a `.gitignore` of `*`, so git ignores it. Delete it at any time.
- `.ctrail/indexing.json` while and after an index build: `pid`, `started`, `updated`
  (renewed at least every 2 seconds while it runs), `done`, `progress` (per index: `phase`,
  `done` and `total` files, `approx` when the total is an estimate, `elapsed_ms`) and
  `result`. Any program can read it to show the progress; `updated` older than 10 seconds
  without `done` means the build stopped.
- `ctrail/` in your user cache folder (`%LocalAppData%` on Windows, `~/Library/Caches` on
  macOS, `~/.cache` on Linux): how gtags can be started on this machine (directly, through a
  file, or through bash) and, per root, whether the indexes were fresh when last checked
  (`stale-*.json`). Nothing in it is needed; delete it at any time.
- `.ctrail/config.json` (optional, yours to write) excludes paths from every question:
  `{"exclude": ["third_party/", "build/"]}`, in `.gitignore` syntax. The same file can hold
  a default build `"profile"` and extra lock functions for `locks` under `"locks"`
  (`[{"func": "my_lock", "op": "acquire"}, {"func": "my_unlock", "op": "release"}]`; `op` is
  `acquire`, `release`, `try` or `release-all`, and an entry may add `class` (locks that pair
  up), `arg` (which argument names the lock, default 1, 0 for none) and `"success": "zero"`
  for a try-lock that returns 0 on success), the `-I` search order under `"include"` (a list of
  folders) and `"progress_window": false`.
  If the file cannot be read or is not valid JSON, the command and the MCP server stop with
  an error (with the line and column) instead of answering without the exclusions. An unknown
  key (`"exlude"`, with a "did you mean"), a value of the wrong type or a `locks` entry that
  cannot be used is not applied; each command says so on stderr, and `status` lists it.

## Environment

| Variable | Meaning |
|---|---|
| `CTRAIL_ROOT` | the root, when `--root` is not given |
| `CTRAIL_MAX_CHARS` | the default of `--max-chars` (0 = no limit, else at least 300); a value that is not a number is an error that names the variable |
| `CTRAIL_PROGRESS_WINDOW` | `0` (or `off`, `false`, `no`) never opens the index progress window |
| `CTRAIL_CTAGS` | the ctags program to use (default: Universal Ctags on `PATH` or in scoop's shims) |
| `CTRAIL_DEBUG` | any value: log the engine's steps to stderr |

`ctrail -h` lists them too.

Index entries that point outside the root, to a network or device path, or out through a
link are ignored and never opened. It sends nothing over the network.

## Design

How it is built and why: [docs/DESIGN.md](docs/DESIGN.md) (in Japanese).

## License

MIT
