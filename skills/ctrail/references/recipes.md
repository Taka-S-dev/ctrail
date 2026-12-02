# Recipes

Read this for the longer step-by-step versions of the recipes in SKILL.md.

## Bug hunting

When the report has a log or error message, start with `logsite "TEXT"`, not grep: it gives
the lines that print it, best first, each with its function, the `when` conditions and `#if`.
Many places tied for the best score mean the same text is printed from several sites: ask for
the lines logged with it (detail, context) and run `logsite` on those, count them per folder
with `--group dir`, or narrow with `--dir`. Keep the level (`ERROR:`) in the pasted line: sites
that print at another level rank lower.

When the report has a backtrace (gdb `bt`, a sanitizer report, a kernel oops, a Windows call
stack), paste it into `stack` first (hop markers: references/rows.md). A NOT SEEN hop is where
to look; `next:` names the frame to read first.

1. `context F` for the function in the report (or `def` + `body`).
2. Follow the `*` callees with `context` or `body`; for a call through a function pointer,
   `targets FILE:LINE` lists the functions that member can hold (`.m = f`, `p->m = f`, and
   tables filled by position). A target reported as a parameter means "follow the callers of
   that function", with `callers G --arg N`.
3. `callers` (depth 1, then again on the caller you care about) to see how it is reached;
   `path ENTRY F` when you know the entry point. `path` also crosses function pointers when
   no direct chain exists, and otherwise lists where the direct calls end. Entry-to-storage
   chains are often longer than the default 4 hops: raise `--depth` (up to 10) or scope with
   `--dir` rather than walking `callers` up by hand.
4. For a bad value: `refs VAR --assign` or `refs VAR --group value,func` finds every write,
   each with the conditions it runs under. `macro NAME` turns flag names into numbers you can
   compare with a log, and `value N --prefix P` turns a number from a log back into a name
   (`--bits` splits a flags value into its single-bit names and says what bits are left);
   `callers F --arg N` shows who passes NULL or which lengths, and `--value V` keeps only the
   calls passing V (text, regex, or the same macro value, so aliases count).
5. For a hang or a lock warning, `locks F` and `callers F --held`; for "under which lock is this
   field written", `refs NAME --assign --type T --held`; for a leak or a missing cleanup on an
   error path, `exits F`; for "where can this fail", `raises F`.
6. Read each candidate function once. Group `search` hits by their `[func@line]` first.

## Impact analysis

1. `impact X` (default depth 3, up to 6), or `impact --diff FILE` for a whole patch. It works
   for functions, macros, globals, types and struct members (`--type T` for one struct's
   member): for a non-function it starts from the functions that use it.
2. Read the levels from the top: depth 1 is what touches `X` directly. Rows carry the `when`
   and `#if` markers.
3. A function in a pointer table is followed only through calls to the member that holds it;
   other uses of the table are counted, not walked (details: references/rows.md).
4. `entries` are functions nothing calls within reach: public API, callbacks or `main`.
5. For a signature change, `impact F --signature` lists what has to change with it.
6. For a header, a macro or a struct layout, `includers FILE` gives the source files that
   recompile, which bounds what can change even where calls are not visible.

## Unfamiliar tree

`structure` (after `structure --build`; ask before building on a large tree), then
`structure DIR`, `hubs DIR` and `symbols FILE`; details in references/commands.md.
