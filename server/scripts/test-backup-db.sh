#!/usr/bin/env bash
# Offline test for `scripts/backup-db.sh restore`, against stub
# pg_dump/pg_restore in a temp directory. No database is needed.
#
#   bash scripts/test-backup-db.sh [path/to/backup-db.sh]
set -uo pipefail
REPO=$(cd "$(dirname "$0")/.." && pwd)
SCRIPT=${1:-$REPO/scripts/backup-db.sh}
T=$(mktemp -d)
trap 'rm -rf "$T"' EXIT
mkdir -p "$T/bin" "$T/bk"
cat > "$T/bin/pg_dump" <<'EOF'
#!/usr/bin/env bash
out=""; while [ $# -gt 0 ]; do [ "$1" = "--file" ] && { out=$2; shift; }; shift; done
[ "${STUB_DUMP:-ok}" = ok ] || { echo "pg_dump: error: connection refused" >&2; exit 1; }
printf 'PGDMP current' > "$out"; echo "pg_dump $out" >> "$CALLS"
EOF
cat > "$T/bin/pg_restore" <<'EOF'
#!/usr/bin/env bash
if [ "$1" = "--list" ]; then grep -q PGDMP "$2" || { echo "pg_restore: error: not an archive" >&2; exit 1; }; exit 0; fi
echo "pg_restore $*" >> "$CALLS"
EOF
chmod +x "$T/bin/"*
printf 'PGDMP backup' > "$T/good.dump"
printf 'garbage' > "$T/bad.dump"
URL='postgres://trims:s3cret@db.internal:5432/trims?sslmode=require'

fails=0
check() { # name, want_restore (yes|no), want_exit, dump file, env...
  local name=$1 want=$2 wantexit=$3 file=$4; shift 4
  local out code got=no first=yes
  : > "$T/calls"
  out=$(env CALLS="$T/calls" BACKUP_DIR="$T/bk" DATABASE_URL="$URL" "$@" PATH="$T/bin:$PATH" \
    bash "$SCRIPT" restore "$file" < /dev/null 2>&1); code=$?
  grep -q '^pg_restore --clean' "$T/calls" && got=yes
  # The target must be dumped before --clean drops anything.
  if [ $got = yes ]; then head -1 "$T/calls" | grep -q '^pg_dump ' || first=no; fi
  if [ $got = "$want" ] && [ $code -eq "$wantexit" ] && [ $first = yes ] && ! grep -q s3cret <<<"$out"; then
    echo "PASS $name (exit $code)"
  else
    echo "FAIL $name: restore=$got (want $want) exit=$code (want $wantexit) dumped-first=$first"
    sed 's/^/    /' <<<"$out"; sed 's/^/    call: /' "$T/calls"; fails=$((fails+1))
  fi
}
check "no terminal and no RESTORE_CONFIRM: refused" no 1 "$T/good.dump"
check "RESTORE_CONFIRM=yes: dumps the target, then restores" yes 0 "$T/good.dump" RESTORE_CONFIRM=yes
check "safety dump fails: nothing is dropped" no 1 "$T/good.dump" RESTORE_CONFIRM=yes STUB_DUMP=fail
check "file is not a dump: refused" no 1 "$T/bad.dump" RESTORE_CONFIRM=yes

# The prompt, under a pseudo-terminal (util-linux `script`).
if command -v script >/dev/null 2>&1; then
  for ans in restore no; do
    : > "$T/calls"
    printf '%s\n' "$ans" | env CALLS="$T/calls" BACKUP_DIR="$T/bk" DATABASE_URL="$URL" PATH="$T/bin:$PATH" \
      script -qec "bash '$SCRIPT' restore '$T/good.dump'" /dev/null > "$T/tty.out" 2>&1
    restored=no; grep -q '^pg_restore --clean' "$T/calls" && restored=yes
    if { [ $ans = restore ] && [ $restored = yes ]; } || { [ $ans = no ] && [ $restored = no ]; }; then
      echo "PASS answer '$ans' at the prompt (restored: $restored)"
    else
      echo "FAIL answer '$ans' at the prompt (restored: $restored)"; sed 's/^/    /' "$T/tty.out"; fails=$((fails+1))
    fi
    if grep -q s3cret "$T/tty.out"; then echo "FAIL the prompt printed the password"; fails=$((fails+1)); fi
  done
else
  echo "SKIP prompt tests: util-linux script is not installed"
fi
echo "failures: $fails"
exit $fails
