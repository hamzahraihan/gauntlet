#!/bin/sh
# Regression test for .githooks/pre-commit.
#
# A staged path name must reach gofmt as ONE argument. A name like
# "-r x-y -w zz.go" used to be split by xargs into gofmt flags, and gofmt -w
# follows symlinks, so a staged zz.go symlink could rewrite a file outside the
# repository. This test stages exactly that shape in a throwaway repo and
# asserts the outside file stays untouched.
#
# Bounded and offline: temp dir only, gofmt and go are stubs.
# Usage: sh .githooks/pre-commit_test.sh [hook-to-test]
set -eu

hook_dir=$(cd "$(dirname "$0")" && pwd)
hook=${1:-$hook_dir/pre-commit}

tmp=$(mktemp -d "${TMPDIR:-/tmp}/pre-commit-test.XXXXXX")
trap 'rm -rf "$tmp"' 0

repo=$tmp/repo
outside=$tmp/outside
bin=$tmp/bin
mkdir -p "$repo/.githooks" "$outside" "$bin"
cp "$hook" "$repo/.githooks/pre-commit"
chmod +x "$repo/.githooks/pre-commit"

# Stub gofmt: parses flags like the real one and logs every argument. If it
# ever receives "-r <rule> -w <file>" as separate arguments it rewrites <file>
# in place, following symlinks exactly like gofmt -w.
cat > "$bin/gofmt" <<'EOF'
#!/bin/sh
for a in "$@"; do printf 'arg=%s\n' "$a" >> "$GOFMT_LOG"; done
write=0
while [ $# -gt 0 ]; do
  case $1 in
    --) shift; break ;;
    -l) shift ;;
    -w) write=1; shift ;;
    -r) shift; [ $# -gt 0 ] && shift ;;
    -*) shift ;;
    *) break ;;
  esac
done
for f in "$@"; do
  [ -e "$f" ] || continue
  [ "$write" = 1 ] && printf 'stub gofmt -w\n' > "$f"
done
exit 0
EOF
chmod +x "$bin/gofmt"

# Stub go: the hook's vet step is not what this test checks.
printf '#!/bin/sh\nexit 0\n' > "$bin/go"
chmod +x "$bin/go"

cd "$repo"
git init -q
git config user.email test@example.com
git config user.name test
printf 'package seed\n' > seed.go
git add seed.go
git commit -q -m seed
git config core.hooksPath .githooks

# The attack shape: a staged name that word-splitting turns into
# "-r x-y -w zz.go", plus a staged symlink zz.go pointing outside the repo.
printf 'package victim\n' > "$outside/victim.go"
MSYS=winsymlinks:nativestrict ln -s ../outside/victim.go zz.go 2>/dev/null || true
if [ ! -L zz.go ]; then
  echo "SKIP: platform cannot create symlinks" >&2
  exit 0
fi
printf 'package dummy\n' > '-r x-y -w zz.go'
git add -- zz.go '-r x-y -w zz.go'

GOFMT_LOG=$tmp/gofmt.log
export GOFMT_LOG
PATH=$bin:$PATH "$repo/.githooks/pre-commit" || true

status=0
if [ "$(cat "$outside/victim.go")" != "package victim" ]; then
  echo "FAIL: gofmt wrote through the staged symlink to $outside/victim.go" >&2
  status=1
fi
if ! grep -qxF -- 'arg=-r x-y -w zz.go' "$GOFMT_LOG"; then
  echo "FAIL: staged name did not reach gofmt as a single argument" >&2
  status=1
fi
if grep -qxF -- 'arg=-r' "$GOFMT_LOG" || grep -qxF -- 'arg=-w' "$GOFMT_LOG"; then
  echo "FAIL: staged name was split into gofmt flags" >&2
  status=1
fi
[ "$status" -eq 0 ] && echo "PASS: staged names stayed one argument; outside file untouched"
exit "$status"
