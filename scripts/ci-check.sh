#!/usr/bin/env bash
# Single-source-of-truth verification gate shared by local hooks and .github/workflows/release-turbo.yml (test-linux).
# Usage:
#   bash scripts/ci-check.sh --fast              # pre-commit (~3s): 500-line cap, gofmt, Linux+Windows go vet, PII/token grep
#   bash scripts/ci-check.sh --full              # exact 1:1 mirror of GitHub Actions test-linux (default)
#   bash scripts/ci-check.sh --ci --step go      # CI step 1: line-cap, gofmt, vet (Linux+Win), -race & coverage floors
#   bash scripts/ci-check.sh --ci --step node    # CI step 2: npm ci (if --ci), runtime-ts build, node --test
#   bash scripts/ci-check.sh --ci --step python  # CI step 3: python filter-bypass, LS contract, PII/token leak grep
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

MODE="full"
STEP="all"
IS_CI=0
while [ "$#" -gt 0 ]; do
  case "$1" in
    --fast) MODE="fast" ;;
    --full) MODE="full" ;;
    --ci) IS_CI=1 ;;
    --step)
      shift
      STEP="${1:-}"
      case "$STEP" in
        go|node|python|all) ;;
        *) echo "Unknown --step value: '$STEP' (use go, node, python, or all)" >&2; exit 2 ;;
      esac
      ;;
    *)
      echo "Unknown flag: $1 (use --fast, --full, --ci, --step go|node|python)" >&2
      exit 2
      ;;
  esac
  shift
done

export ANTIGRAVITY_TEST=1
export GOFLAGS="-mod=mod"

check_line_cap() {
  echo "[ci-check] Checking <= 500-line limit on non-test Go files (mawk/POSIX-safe wc -l)..."
  local go_files
  go_files="$(find cmd internal -name '*.go' ! -name '*_test.go')"
  if [ -n "$go_files" ]; then
    # Warn for files approaching the cap (490-500 lines) and fail strictly on > 500.
    wc -l $go_files | awk '
      $2 != "total" && $1 > 500 { printf "FAIL: %s has %d lines (> 500 limit)\n", $2, $1; err=1 }
      $2 != "total" && $1 >= 490 && $1 <= 500 { printf "WARN: %s has %d lines (close to 500 limit)\n", $2, $1 }
      END { exit err }
    '
  fi
}

check_fmt_and_vet() {
  echo "[ci-check] Checking gofmt + go vet (Linux + Windows amd64/arm64)..."
  local unfmt
  unfmt="$(gofmt -s -l cmd internal)"
  if [ -n "$unfmt" ]; then
    echo "FAIL: unformatted Go files (run: gofmt -s -w cmd internal):" >&2
    echo "$unfmt" >&2
    exit 1
  fi
  go vet ./...
  GOOS=windows GOARCH=amd64 go vet ./...
  GOOS=windows GOARCH=arm64 go vet ./...
}

check_pii_and_tokens() {
  echo "[ci-check] Checking PII & Google OAuth token leak gates..."
  if git grep -En '@(gmail|yahoo|hotmail)\.com' -- ':!tests/*' ':!*.md'; then
    echo "FAIL: real personal email domain matched PII gate" >&2
    exit 1
  fi
  if git grep -En 'ya29\.[A-Za-z0-9_-]{12,}' -- ':!tests/*' ':!*_test.go' ':!*.md'; then
    echo "FAIL: ya29.* token literal matched leak gate" >&2
    exit 1
  fi
}

run_step_go() {
  check_line_cap
  check_fmt_and_vet
  echo "[ci-check] Running Go -race tests & exact CI coverage floors..."
  local tmp_cov tmp_out total_cov
  tmp_cov="$(mktemp)"
  tmp_out="$(mktemp)"
  trap 'rm -f "$tmp_cov" "$tmp_out"' RETURN
  go test -race -count=1 -coverprofile="$tmp_cov" ./... | tee "$tmp_out"
  total_cov="$(go tool cover -func="$tmp_cov" | awk '/^total:/ {gsub("%","",$3); print $3}')"
  echo "Total Go statement coverage: ${total_cov}%"
  awk -v cov="$total_cov" 'BEGIN { if (cov + 0 < 54.0) { print "FAIL: Go coverage below 54.0% floor: " cov; exit 1 } }'
  awk '
    /internal\/redact[[:space:]]/  { gsub("%","",$5); if ($5+0 < 90.0) { print "FAIL: redact cov low: "$5; exit 1 } }
    /internal\/errlog[[:space:]]/  { gsub("%","",$5); if ($5+0 < 75.0) { print "FAIL: errlog cov low: "$5; exit 1 } }
    /internal\/sharegw[[:space:]]/ { gsub("%","",$5); if ($5+0 < 75.0) { print "FAIL: sharegw cov low: "$5; exit 1 } }
    /internal\/patcher[[:space:]]/ { gsub("%","",$5); if ($5+0 < 65.0) { print "FAIL: patcher cov low: "$5; exit 1 } }
    /internal\/safefs[[:space:]]/  { gsub("%","",$5); if ($5+0 < 60.0) { print "FAIL: safefs cov low: "$5; exit 1 } }
  ' "$tmp_out"
}

run_step_node() {
  echo "[ci-check] Building runtime-ts & running Node test suite..."
  if [ "$IS_CI" -eq 1 ] || [ ! -d runtime-ts/node_modules ]; then
    npm --prefix runtime-ts ci --ignore-scripts
  fi
  npm --prefix runtime-ts run build
  node --test tests/test_*.js
}

run_step_python() {
  echo "[ci-check] Running Python filter-bypass, LS contract & PII leak gates..."
  python3 plugins/antigravity-filter-bypass/test_filter_bypass.py
  go test -v ./internal/gateway -run "TestLSContract|TestInjectExperimentsOverridesProtoSchema"
  check_pii_and_tokens
}

if [ "$MODE" = "fast" ]; then
  check_line_cap
  check_fmt_and_vet
  check_pii_and_tokens
  echo "[ci-check] PASS (--fast)"
  exit 0
fi

case "$STEP" in
  go)     run_step_go ;;
  node)   run_step_node ;;
  python) run_step_python ;;
  all)
    run_step_go
    run_step_node
    run_step_python
    ;;
esac

echo "[ci-check] PASS (step=${STEP})"
