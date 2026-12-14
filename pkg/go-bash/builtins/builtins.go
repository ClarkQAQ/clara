// Package builtins is the meta-package that side-effect-imports every
// Phase 10 built-in. Each command's init() calls
// command.RegisterBuiltin, populating the package-level slice that
// gobash.New consumes when constructing a *Bash.
//
// Hosts that want the full default registry should not import this
// package directly — the gobash root package blank-imports it via
// builtins_init.go. Hosts that want a CUSTOM subset (e.g. only `echo`
// and `printf`) should set BashOptions.Commands to filter.
//
// Hosts that want NO built-ins at all must construct a *Bash and
// then drop entries from Bash.Registry() manually; the blank import
// here is not conditional.
//
// Cited surface: the spec ("Lazy loading" — Go has no dynamic
// import, so we replace it with side-effect registration).
package builtins

import (
	// Phase 10 Wave A: trivial commands.
	_ "clara/pkg/go-bash/builtins/basename"
	_ "clara/pkg/go-bash/builtins/clear"
	_ "clara/pkg/go-bash/builtins/dirname"
	_ "clara/pkg/go-bash/builtins/echo"
	_ "clara/pkg/go-bash/builtins/expr"
	_ "clara/pkg/go-bash/builtins/falsecmd"
	_ "clara/pkg/go-bash/builtins/hostname"
	_ "clara/pkg/go-bash/builtins/printf"
	_ "clara/pkg/go-bash/builtins/pwd"
	_ "clara/pkg/go-bash/builtins/seq"
	_ "clara/pkg/go-bash/builtins/sleep"
	_ "clara/pkg/go-bash/builtins/truecmd"
	_ "clara/pkg/go-bash/builtins/which"
	_ "clara/pkg/go-bash/builtins/whoami"
	_ "clara/pkg/go-bash/builtins/yes"

	// Phase 10 Wave B: file operations.
	_ "clara/pkg/go-bash/builtins/chmod"
	_ "clara/pkg/go-bash/builtins/cp"
	_ "clara/pkg/go-bash/builtins/du"
	_ "clara/pkg/go-bash/builtins/file"
	_ "clara/pkg/go-bash/builtins/ln"
	_ "clara/pkg/go-bash/builtins/ls"
	_ "clara/pkg/go-bash/builtins/mkdir"
	_ "clara/pkg/go-bash/builtins/mktemp"
	_ "clara/pkg/go-bash/builtins/mv"
	_ "clara/pkg/go-bash/builtins/readlink"
	_ "clara/pkg/go-bash/builtins/rm"
	_ "clara/pkg/go-bash/builtins/rmdir"
	_ "clara/pkg/go-bash/builtins/split"
	_ "clara/pkg/go-bash/builtins/stat"
	_ "clara/pkg/go-bash/builtins/touch"
	_ "clara/pkg/go-bash/builtins/tree"

	// Phase 10 Wave C: text processing.
	_ "clara/pkg/go-bash/builtins/base64"
	_ "clara/pkg/go-bash/builtins/cat"
	_ "clara/pkg/go-bash/builtins/column"
	_ "clara/pkg/go-bash/builtins/comm"
	_ "clara/pkg/go-bash/builtins/cut"
	_ "clara/pkg/go-bash/builtins/diff"
	_ "clara/pkg/go-bash/builtins/expand"
	_ "clara/pkg/go-bash/builtins/find"
	_ "clara/pkg/go-bash/builtins/fold"
	_ "clara/pkg/go-bash/builtins/head"
	_ "clara/pkg/go-bash/builtins/join"
	_ "clara/pkg/go-bash/builtins/md5sum"
	_ "clara/pkg/go-bash/builtins/nl"
	_ "clara/pkg/go-bash/builtins/od"
	_ "clara/pkg/go-bash/builtins/paste"
	_ "clara/pkg/go-bash/builtins/rev"
	_ "clara/pkg/go-bash/builtins/sha1sum"
	_ "clara/pkg/go-bash/builtins/sha256sum"
	_ "clara/pkg/go-bash/builtins/sort"
	_ "clara/pkg/go-bash/builtins/strings"
	_ "clara/pkg/go-bash/builtins/tac"
	_ "clara/pkg/go-bash/builtins/tail"
	_ "clara/pkg/go-bash/builtins/tee"
	_ "clara/pkg/go-bash/builtins/tr"
	_ "clara/pkg/go-bash/builtins/unexpand"
	_ "clara/pkg/go-bash/builtins/uniq"
	_ "clara/pkg/go-bash/builtins/wc"
	_ "clara/pkg/go-bash/builtins/xargs"

	// Phase 10 Wave D: pattern engines.
	_ "clara/pkg/go-bash/builtins/awk"
	_ "clara/pkg/go-bash/builtins/egrep"
	_ "clara/pkg/go-bash/builtins/fgrep"
	_ "clara/pkg/go-bash/builtins/grep"
	_ "clara/pkg/go-bash/builtins/jq"
	_ "clara/pkg/go-bash/builtins/rg"
	_ "clara/pkg/go-bash/builtins/sed"

	// Phase 10 Wave E: data formats.
	_ "clara/pkg/go-bash/builtins/media"
	_ "clara/pkg/go-bash/builtins/sqlite3"
	_ "clara/pkg/go-bash/builtins/xan"
	_ "clara/pkg/go-bash/builtins/yq"

	// Phase 10 Wave F: archive / compression.
	_ "clara/pkg/go-bash/builtins/gunzip"
	_ "clara/pkg/go-bash/builtins/gzip"
	_ "clara/pkg/go-bash/builtins/tar"
	_ "clara/pkg/go-bash/builtins/zcat"

	// Phase 10 Wave G: environment / shell.
	_ "clara/pkg/go-bash/builtins/alias"
	_ "clara/pkg/go-bash/builtins/bash"
	_ "clara/pkg/go-bash/builtins/date"
	_ "clara/pkg/go-bash/builtins/env"
	_ "clara/pkg/go-bash/builtins/help"
	_ "clara/pkg/go-bash/builtins/history"
	_ "clara/pkg/go-bash/builtins/printenv"
	_ "clara/pkg/go-bash/builtins/sh"
	_ "clara/pkg/go-bash/builtins/time"
	_ "clara/pkg/go-bash/builtins/timeout"
	_ "clara/pkg/go-bash/builtins/unalias"

	// Phase 10 Wave H: network.
	_ "clara/pkg/go-bash/builtins/curl"
	_ "clara/pkg/go-bash/builtins/htmltomarkdown"

	// Phase 11: interpreter built-ins. Many command names below are
	// shadowed by mvdan/sh's native built-ins (cd, export, unset,
	// declare, read, :, true, false, pwd, set, shopt, exit, return,
	// break, continue, source, ., eval, hash, trap, readarray,
	// mapfile, dirs, pushd, popd, [, test, wait, getopts). For
	// shadowed entries the registered version is reachable only via
	// /bin/<name>; see DECISIONS.md (Phase 11) for the per-command
	// decision (override vs. accept shadow).
	_ "clara/pkg/go-bash/builtins/breakcmd"
	_ "clara/pkg/go-bash/builtins/cd"
	_ "clara/pkg/go-bash/builtins/colon"
	_ "clara/pkg/go-bash/builtins/compgen"
	_ "clara/pkg/go-bash/builtins/complete"
	_ "clara/pkg/go-bash/builtins/compopt"
	_ "clara/pkg/go-bash/builtins/continuecmd"
	_ "clara/pkg/go-bash/builtins/declare"
	_ "clara/pkg/go-bash/builtins/dirs"
	_ "clara/pkg/go-bash/builtins/eval"
	_ "clara/pkg/go-bash/builtins/exit"
	_ "clara/pkg/go-bash/builtins/export"
	_ "clara/pkg/go-bash/builtins/getopts"
	_ "clara/pkg/go-bash/builtins/hash"
	_ "clara/pkg/go-bash/builtins/jobs"
	_ "clara/pkg/go-bash/builtins/let"
	_ "clara/pkg/go-bash/builtins/local"
	_ "clara/pkg/go-bash/builtins/mapfile"
	_ "clara/pkg/go-bash/builtins/popd"
	_ "clara/pkg/go-bash/builtins/pushd"
	_ "clara/pkg/go-bash/builtins/read"
	_ "clara/pkg/go-bash/builtins/readonly"
	_ "clara/pkg/go-bash/builtins/returncmd"
	_ "clara/pkg/go-bash/builtins/set"
	_ "clara/pkg/go-bash/builtins/shopt"
	_ "clara/pkg/go-bash/builtins/source"
	_ "clara/pkg/go-bash/builtins/test"
	_ "clara/pkg/go-bash/builtins/trap"
	_ "clara/pkg/go-bash/builtins/umask"
	_ "clara/pkg/go-bash/builtins/unset"
	_ "clara/pkg/go-bash/builtins/wait"
)
