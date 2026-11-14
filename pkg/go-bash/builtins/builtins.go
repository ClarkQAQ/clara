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
	_ "clara-cloud/pkg/go-bash/builtins/basename"
	_ "clara-cloud/pkg/go-bash/builtins/clear"
	_ "clara-cloud/pkg/go-bash/builtins/dirname"
	_ "clara-cloud/pkg/go-bash/builtins/echo"
	_ "clara-cloud/pkg/go-bash/builtins/expr"
	_ "clara-cloud/pkg/go-bash/builtins/falsecmd"
	_ "clara-cloud/pkg/go-bash/builtins/hostname"
	_ "clara-cloud/pkg/go-bash/builtins/printf"
	_ "clara-cloud/pkg/go-bash/builtins/pwd"
	_ "clara-cloud/pkg/go-bash/builtins/seq"
	_ "clara-cloud/pkg/go-bash/builtins/sleep"
	_ "clara-cloud/pkg/go-bash/builtins/truecmd"
	_ "clara-cloud/pkg/go-bash/builtins/which"
	_ "clara-cloud/pkg/go-bash/builtins/whoami"
	_ "clara-cloud/pkg/go-bash/builtins/yes"

	// Phase 10 Wave B: file operations.
	_ "clara-cloud/pkg/go-bash/builtins/chmod"
	_ "clara-cloud/pkg/go-bash/builtins/cp"
	_ "clara-cloud/pkg/go-bash/builtins/du"
	_ "clara-cloud/pkg/go-bash/builtins/file"
	_ "clara-cloud/pkg/go-bash/builtins/ln"
	_ "clara-cloud/pkg/go-bash/builtins/ls"
	_ "clara-cloud/pkg/go-bash/builtins/mkdir"
	_ "clara-cloud/pkg/go-bash/builtins/mktemp"
	_ "clara-cloud/pkg/go-bash/builtins/mv"
	_ "clara-cloud/pkg/go-bash/builtins/readlink"
	_ "clara-cloud/pkg/go-bash/builtins/rm"
	_ "clara-cloud/pkg/go-bash/builtins/rmdir"
	_ "clara-cloud/pkg/go-bash/builtins/split"
	_ "clara-cloud/pkg/go-bash/builtins/stat"
	_ "clara-cloud/pkg/go-bash/builtins/touch"
	_ "clara-cloud/pkg/go-bash/builtins/tree"

	// Phase 10 Wave C: text processing.
	_ "clara-cloud/pkg/go-bash/builtins/base64"
	_ "clara-cloud/pkg/go-bash/builtins/cat"
	_ "clara-cloud/pkg/go-bash/builtins/column"
	_ "clara-cloud/pkg/go-bash/builtins/comm"
	_ "clara-cloud/pkg/go-bash/builtins/cut"
	_ "clara-cloud/pkg/go-bash/builtins/diff"
	_ "clara-cloud/pkg/go-bash/builtins/expand"
	_ "clara-cloud/pkg/go-bash/builtins/find"
	_ "clara-cloud/pkg/go-bash/builtins/fold"
	_ "clara-cloud/pkg/go-bash/builtins/head"
	_ "clara-cloud/pkg/go-bash/builtins/join"
	_ "clara-cloud/pkg/go-bash/builtins/md5sum"
	_ "clara-cloud/pkg/go-bash/builtins/nl"
	_ "clara-cloud/pkg/go-bash/builtins/od"
	_ "clara-cloud/pkg/go-bash/builtins/paste"
	_ "clara-cloud/pkg/go-bash/builtins/rev"
	_ "clara-cloud/pkg/go-bash/builtins/sha1sum"
	_ "clara-cloud/pkg/go-bash/builtins/sha256sum"
	_ "clara-cloud/pkg/go-bash/builtins/sort"
	_ "clara-cloud/pkg/go-bash/builtins/strings"
	_ "clara-cloud/pkg/go-bash/builtins/tac"
	_ "clara-cloud/pkg/go-bash/builtins/tail"
	_ "clara-cloud/pkg/go-bash/builtins/tee"
	_ "clara-cloud/pkg/go-bash/builtins/tr"
	_ "clara-cloud/pkg/go-bash/builtins/unexpand"
	_ "clara-cloud/pkg/go-bash/builtins/uniq"
	_ "clara-cloud/pkg/go-bash/builtins/wc"
	_ "clara-cloud/pkg/go-bash/builtins/xargs"

	// Phase 10 Wave D: pattern engines.
	_ "clara-cloud/pkg/go-bash/builtins/awk"
	_ "clara-cloud/pkg/go-bash/builtins/egrep"
	_ "clara-cloud/pkg/go-bash/builtins/fgrep"
	_ "clara-cloud/pkg/go-bash/builtins/grep"
	_ "clara-cloud/pkg/go-bash/builtins/jq"
	_ "clara-cloud/pkg/go-bash/builtins/rg"
	_ "clara-cloud/pkg/go-bash/builtins/sed"

	// Phase 10 Wave E: data formats.
	_ "clara-cloud/pkg/go-bash/builtins/sqlite3"
	_ "clara-cloud/pkg/go-bash/builtins/xan"
	_ "clara-cloud/pkg/go-bash/builtins/yq"

	// Phase 10 Wave F: archive / compression.
	_ "clara-cloud/pkg/go-bash/builtins/gunzip"
	_ "clara-cloud/pkg/go-bash/builtins/gzip"
	_ "clara-cloud/pkg/go-bash/builtins/tar"
	_ "clara-cloud/pkg/go-bash/builtins/zcat"

	// Phase 10 Wave G: environment / shell.
	_ "clara-cloud/pkg/go-bash/builtins/alias"
	_ "clara-cloud/pkg/go-bash/builtins/bash"
	_ "clara-cloud/pkg/go-bash/builtins/date"
	_ "clara-cloud/pkg/go-bash/builtins/env"
	_ "clara-cloud/pkg/go-bash/builtins/help"
	_ "clara-cloud/pkg/go-bash/builtins/history"
	_ "clara-cloud/pkg/go-bash/builtins/printenv"
	_ "clara-cloud/pkg/go-bash/builtins/sh"
	_ "clara-cloud/pkg/go-bash/builtins/time"
	_ "clara-cloud/pkg/go-bash/builtins/timeout"
	_ "clara-cloud/pkg/go-bash/builtins/unalias"

	// Phase 10 Wave H: network.
	_ "clara-cloud/pkg/go-bash/builtins/curl"
	_ "clara-cloud/pkg/go-bash/builtins/htmltomarkdown"

	// Phase 11: interpreter built-ins. Many command names below are
	// shadowed by mvdan/sh's native built-ins (cd, export, unset,
	// declare, read, :, true, false, pwd, set, shopt, exit, return,
	// break, continue, source, ., eval, hash, trap, readarray,
	// mapfile, dirs, pushd, popd, [, test, wait, getopts). For
	// shadowed entries the registered version is reachable only via
	// /bin/<name>; see DECISIONS.md (Phase 11) for the per-command
	// decision (override vs. accept shadow).
	_ "clara-cloud/pkg/go-bash/builtins/breakcmd"
	_ "clara-cloud/pkg/go-bash/builtins/cd"
	_ "clara-cloud/pkg/go-bash/builtins/colon"
	_ "clara-cloud/pkg/go-bash/builtins/compgen"
	_ "clara-cloud/pkg/go-bash/builtins/complete"
	_ "clara-cloud/pkg/go-bash/builtins/compopt"
	_ "clara-cloud/pkg/go-bash/builtins/continuecmd"
	_ "clara-cloud/pkg/go-bash/builtins/declare"
	_ "clara-cloud/pkg/go-bash/builtins/dirs"
	_ "clara-cloud/pkg/go-bash/builtins/eval"
	_ "clara-cloud/pkg/go-bash/builtins/exit"
	_ "clara-cloud/pkg/go-bash/builtins/export"
	_ "clara-cloud/pkg/go-bash/builtins/getopts"
	_ "clara-cloud/pkg/go-bash/builtins/hash"
	_ "clara-cloud/pkg/go-bash/builtins/jobs"
	_ "clara-cloud/pkg/go-bash/builtins/let"
	_ "clara-cloud/pkg/go-bash/builtins/local"
	_ "clara-cloud/pkg/go-bash/builtins/mapfile"
	_ "clara-cloud/pkg/go-bash/builtins/popd"
	_ "clara-cloud/pkg/go-bash/builtins/pushd"
	_ "clara-cloud/pkg/go-bash/builtins/read"
	_ "clara-cloud/pkg/go-bash/builtins/readonly"
	_ "clara-cloud/pkg/go-bash/builtins/returncmd"
	_ "clara-cloud/pkg/go-bash/builtins/set"
	_ "clara-cloud/pkg/go-bash/builtins/shopt"
	_ "clara-cloud/pkg/go-bash/builtins/source"
	_ "clara-cloud/pkg/go-bash/builtins/test"
	_ "clara-cloud/pkg/go-bash/builtins/trap"
	_ "clara-cloud/pkg/go-bash/builtins/umask"
	_ "clara-cloud/pkg/go-bash/builtins/unset"
	_ "clara-cloud/pkg/go-bash/builtins/wait"
)
