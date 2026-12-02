# Build profiles

Read this when an answer depends on `#ifdef` / `#if` (code under `CONFIG_X`, `USE_SSL`) or on
whether a file is built at all.

## Giving the profile

`--define NAME[=VALUE]`, `--undef NAME` (repeatable) and `--config FILE` (a Linux `.config`, or
a header of `#define` lines such as `include/generated/autoconf.h` or
`src/include/pg_config.h`) work on `callers`, `callees`, `path`, `impact`, `refs`, `ifdef`,
`expand`, `macro`, `enum`, `value`, `raises`, `exits` and `hooks`. Set one once for the tree in
`.ctrail/config.json` as `{"profile": {"config": ["..."]}}`; `--no-profile` ignores that
default. MCP inputs are `defines`, `undefs`, `config`, `only_built` and `no_profile`.

- `expand`, `macro`, `enum` and `value` also take the values it gives (`--define BLCKSZ=8192`
  makes `BLCKSZ` 8192) and skip `#define`s it compiles out, which settles a macro defined
  differently under `#ifndef __KERNEL__`.
- `--only-built` (callers, callees, path, impact, refs) drops compiled-out rows and says how
  many; `path` never uses a compiled-out call.
- A `--config` that is a template (`*.h.in`) leaves its `#undef` lines unknown.

## What it decides and what it does not

Names the profile does not give stay unknown, `#define`s in other headers are not followed,
and Kconfig `select` / `depends on` are not read. Trust `compiled out by the profile` as far as
the profile itself. Rows then read `built by the profile`, `compiled out by the profile` or
`profile does not decide` instead of the "likely" guesses made without one.

## Is this line / file built?

Use `ifdef FILE:LINE` with the profile rather than reasoning about the flags yourself: each
`#if` around the line is on, off or undecided, with the names that decide it. An `#else` row
shows the condition it is taken under: `[#if CONFIG_X (else)]` is the `#else` of
`#ifndef CONFIG_X`, built when `CONFIG_X` is set. Without a profile `ifdef` only reports the
guard.

In a Kbuild tree it also reads the Makefiles: `file built only when` lists the
`obj-$(CONFIG_X) += foo.o` / `foo-$(CONFIG_Y) += bar.o` / `obj-$(CONFIG_Z) += dir/` lines the
file depends on, and the answer includes them (rows show
`[file built only with CONFIG_X (Makefile:LINE)]`). An `unknown (...)` frame, or a note that a
directory's Makefile is missing or not checked, means that part was not read: say "not
decided", not "built". `profile: active as far as read (not checked: DIR ...)` is also "not
decided". `--define CONFIG_X=m` (or `=y`, `=n`) is read like the same line in `.config`. With a
profile, a row whose file condition repeats the row above prints `[file gate as above]`. In other build systems (autotools, CMake) whole-file conditions are not
read, so `ifdef` only speaks for the `#if` around the line; check the build file yourself
before saying a file is built.
