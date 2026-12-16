---
name: ctrail
description: Investigate a C/C++ codebase with the ctrail CLI (or its MCP tools) — which source line printed a log message, where a symbol is defined, who calls it, what it calls, how A reaches B, where a call through a function pointer goes, who writes a field, which locks are held, which error paths skip a cleanup, what a change or a whole diff can reach — backed by gtags, ctags and ripgrep. Use it for bug hunting and impact analysis on C/C++ trees instead of grepping and reading whole files.
---

# ctrail

`ctrail` answers questions about a C/C++ tree from its gtags and ctags indexes, with ripgrep
as the fallback. Every answer is a `file:line` relative to the root; pass paths back exactly
as printed. `ctrail mcp` serves the same questions as MCP tools with the command names
(`impact --diff` is `impact_diff`, taking `diff` or a patch file under the root as
`diff_file`); MCP hints and errors name the tools' arguments. `ctrail COMMAND -h` lists every
flag of a command.

## Start here

1. `ctrail status`. It finds the root (the current folder or the nearest above it with
   `GTAGS`, `tags` or `.ctrail`, else the nearest with `.git`; `--root DIR` overrides) and says
   whether each index exists and is fresh (JSON `freshness`: `fresh`, `stale`, `unknown`).
   - Missing: `ctrail index` builds both. A first build of a large tree takes minutes: run it
     in the background if your shell allows and keep working. A window showing its progress
     opens on the person's screen (`CTRAIL_PROGRESS_WINDOW=0` stops that);
     `.ctrail/indexing.json` holds the same numbers.
   - Stale (sources newer than the index; it misses code added since): `ctrail index --update`,
     or say it is stale whenever you report a location.
2. One function: `context F` — signature, comment, the body (a long one keeps its key lines:
   locks, critical sections, error sites, gotos, returns, interesting calls), the calls worth
   following, where its pointer calls go, its callers with their conditions, and the structs in
   its signature, in one answer. Several functions from one report: `context A B C` (up to 5).
3. Code under `#ifdef CONFIG_X` / `USE_SSL`: pass the build's config instead of guessing
   (`--config .config`, `--config src/include/pg_config.h`, `--define X`, `--undef Y`).

## Which command

| Question | Command |
|---|---|
| Which line printed this log text? | `logsite "PASTED LINE"` (before any grep) |
| What does this message ID / error constant say, and who raises it? | `message NAME` |
| A backtrace / oops | `stack` with the trace on stdin |
| Read one function / several | `context F` / `context A B C`; just the code: `body F` |
| Where is it defined? What is `x` here? | `def F` (`--info`); `def x --at FILE:LINE` |
| Unsure of the name | `sym 'regex'` |
| Who calls `F`? With what? | `callers F` (depth 1 first); `--arg 2 [--value V]`; `--group dir` |
| What does `F` call? | `callees F` (`*` = worth following); `callees FILE:START-END` |
| Where does `s->ops->read()` go? | `targets FILE:LINE` (or `targets read --type OPS`) |
| How does `A` reach `B`? | `path A B` (`--depth` up to 10, `--all`), not `callers --depth` |
| Who writes / reads a field or global? | `refs NAME --assign` / `--read`; `--type T`; `--receiver 'MyProc'` (exact; `'MyProc*'` for a prefix); `--group value,func` |
| Locks held / taken | `callers F --held`; `locks F`; `refs NAME --assign --held` |
| Leak on an error path? | `exits F` |
| Which errors can `F` end in? | `raises F` (2 levels; `--depth` up to 5) |
| What breaks if `X` changes? | `impact X`; `impact F --signature`; `impact --diff FILE` |
| What does a header change reach? | `includers FILE --count` |
| Struct, enum, constant, macro | `members T [--layout]`, `enum T`, `value 7 --prefix P [--bits]`, `macro NAME`, `expand FILE:LINE` |
| Is this line built? | `ifdef FILE:LINE --config FILE` |
| Text search | `search TEXT` (`--group dir` for many hits) |
| A new tree | `structure` (needs `structure --build` once), `hubs DIR`, `symbols FILE` |

All questions, flags, C++ names, MCP names and the structure map: references/commands.md.

## Size and limits

- Through a pipe (and over MCP) text answers are cut at 24,000 characters, keeping the hint
  lines; `--max-chars N` or `CTRAIL_MAX_CHARS` changes it (0 = no limit, else at least 300).
  A cut answer counts the left-out rows per directory: pass one to `--dir` next. Prefer
  `--group dir|file|func` (`callers`, `search`, `logsite`; `refs --group value,func`) to
  asking for everything.
- Depth limits: `callers`/`callees` 5, `raises` 5 (default 2), `impact` 6 (default 3), `path`
  10 hops (default 4). A larger `--depth` is lowered and the answer says so.
- `callers --depth` stops at 150 functions or 20 s (`[not walked]`), `raises` at 200 functions
  or 20 s, `path` at its budget (the `searched:` line says so). A stopped search is not a "no".
- `NAME@FILE` picks one of several same-named static functions; `--json` gives the full data.

## Trust rules

- **Stale index.** Every answer that relies on a stale index ends with a `warning:` line naming
  it, and the files in the answer that changed: re-read those. `def` marks `healed` (the line
  moved and was found again by its text) and `moved?` (no longer matches: read around it).
  `body`, `context` and `callees` fail asking for an update rather than read a different
  function.
- **Not seen is not absent.** "No callers" means none seen: calls through a pointer copied
  elsewhere or a table built at run time, `##`-built names and files outside the indexes
  (`.pc`, `.pgc`, `.l`, `.y`, `.def`, `.inc`; `status --coverage`) are not seen. To close the
  caveat for `F`: if `refs F` accounts for every use with no address taken (`.op = F`, `&F`),
  or `F` is `static` and its file has no such use, say "complete"; otherwise keep the caveat.
- **Guesses are marked.** `maybe` / "may be used" / "may write" rows, a trailing `?`, `low` or
  `medium` confidence, `not visible`, `guessed` headers: candidates, not facts.
- **`#if` without a profile** is reported, not decided: `likely compiled out` / `likely compiled
  in` (the flag is set nowhere in the tree), `set by configure` (undecided, not off). With a
  profile, `compiled out by the profile` holds as far as the profile gives names.
- **Caps.** "capped", "truncated", "... N more", "output cut" (JSON `truncated`) mean a sample:
  narrow with `--dir`, `--filter` or `--assign`, which apply before the cap.
- **Empty vs failed.** A search that could not run fails with the reason (exit code 1); an
  empty answer means nothing found. Read the `hint:` first: "no symbol named 'X' in the index"
  means X is defined nowhere (it lists close names), not that X has no callers. In `context`,
  only an `ok` section's empty list means none.
- **Excluded paths** (`status` lists them) are excluded on purpose: say so, do not grep around.
- **`path`** `high` pins the definitions down; it does not prove the call runs.
- **`locks`, `exits`, `raises`, `unused`** give candidates: read the lines before calling one a
  bug or deleting code.

Details per command (callees confidence, `refs --type`, `logsite`, `value`, `locks`, `exits`,
`raises`, `unused`, layouts, headers, which index answered): references/trust.md.

## Recipes

- **Error message**: `logsite "LINE"` → `context F` on the best site → `callers F` or
  `path ENTRY F`. Many tied sites: `logsite ... --group dir`, or run it on the lines logged
  with it.
- **Backtrace**: `stack` → read the `NOT SEEN` hops and the `next:` frame with `context`.
- **Bad value**: `refs VAR --assign` (or `--group value,func`); `value N --prefix P` for a
  number from a log; `callers F --arg N --value V` for who passes it.
- **Hang / lock warning**: `locks F`, `callers F --held`. **Leak**: `exits F`.
- **Change impact**: `impact X` (depth 1 touches `X` directly); `--signature` for a parameter
  change; `impact --diff FILE` for a patch; `includers FILE` for a header.

Longer step-by-step versions: references/recipes.md.

## Reporting

- State the limit in the same sentence as the finding: "`F` is called from 3 places in
  `foo.c`; calls through function pointers would not show."
- Never write a `file:line` that did not come out of a tool's answer.
- Do not turn "no direct chain seen" into "unreachable", or "0 results" into "does not exist";
  say "likely" for `#if` judgements made without a profile, and name the profile when you
  used one.
- If the index is stale, say so next to the locations.

## References

- references/commands.md — every question with its command and flags, common options, MCP
  names, C++ qualified names, the structure map. Read when the table above is not enough.
- references/rows.md — the row markers (`[when]`, `[#if]`, `[pointer table]`, `[via macro]`,
  `path` ratings, `stack` hops, `impact` table lines). Read when a marker is unclear.
- references/trust.md — how far to trust each command. Read before reporting "none",
  "complete", or a `locks`/`exits`/`raises` finding.
- references/build-profiles.md — `--config`/`--define`, `.ctrail/config.json` profiles,
  `ifdef` and Kbuild Makefiles. Read when `#if` decides the answer.
- references/recipes.md — bug hunting and impact analysis step by step.
