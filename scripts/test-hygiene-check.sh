#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
if (($# > 0)); then
  echo "usage: $0" >&2
  exit 2
fi

python3 - "${ROOT}" <<'PY'
import os
import re
import subprocess
import sys

root = sys.argv[1]

DB_ENV_RE = re.compile(r"OCSERV_TEST_(?:OWNER_|INITIALIZATION_)?DATABASE_URL")
TEST_SCRIPT_RE = re.compile(r"^(?:test-|.*-(?:smoke|acceptance|integration|e2e|resilience|probe|scenarios)|perf-bench|required-go-tests)")
# Use rustfmt indentation for inline modules rather than counting braces inside Rust code and strings.
RUST_TEST_MODULE_RE = re.compile(
    r"^(?P<indent>[ \t]*)#\[cfg\(test\)\][ \t]*\n"
    r"(?:^(?P=indent)#\[[^\n]*\][ \t]*\n|^[ \t]*\n)*"
    r"^(?P=indent)(?:pub(?:\([^\n)]*\))? )?mod \w+ \{[^\n]*\n"
    r".*?^(?P=indent)\}",
    re.MULTILINE | re.DOTALL,
)

files = subprocess.check_output(["git", "-C", root, "ls-files", "--cached", "--others", "--exclude-standard"], text=True).splitlines()
prod_lines = 0
test_lines = 0
violations = []

def check_rust_sleep(rel, lines, start=1):
    for idx, line in enumerate(lines, start):
        if ("std::thread::sleep(" in line or "tokio::time::sleep(" in line) and "// virtual-time" not in line:
            violations.append(f"forbidden unit sleep at {rel}:{idx}")

for rel in files:
    path = os.path.join(root, rel)
    if not os.path.isfile(path):
        continue
    if "/gen/" in f"/{rel}" or "/generated/" in f"/{rel}":
        continue
    try:
        text = open(path, encoding="utf-8", errors="ignore").read()
    except OSError:
        continue
    lines = text.splitlines()
    nlines = len(lines)

    if rel.endswith(".go"):
        if rel.endswith("_test.go"):
            test_lines += nlines
            has_int_tag = bool(lines and re.match(r"^//go:build\s+.*\bintegration\b", lines[0]))
            if DB_ENV_RE.search(text) and not has_int_tag:
                violations.append(f"missing '//go:build integration' on line 1: {rel}")
            if not has_int_tag and "synctest.Test" not in text:
                for idx, line in enumerate(lines, 1):
                    if "time.Sleep(" in line and "// synctest" not in line:
                        violations.append(f"forbidden unit time.Sleep at {rel}:{idx}")
        else:
            prod_lines += nlines
    elif rel.endswith(".rs"):
        is_test_file = "/tests/" in f"/{rel}" or rel.startswith("rust/crates/test-support/") or rel.endswith(("_test.rs", "_tests.rs", "/tests.rs"))
        if is_test_file:
            test_lines += nlines
            check_rust_sleep(rel, lines)
        else:
            prod_lines += nlines
            for module in RUST_TEST_MODULE_RE.finditer(text):
                inline_lines = module[0].splitlines()
                test_lines += len(inline_lines)
                prod_lines -= len(inline_lines)
                check_rust_sleep(rel, inline_lines, text.count("\n", 0, module.start()) + 1)
    elif rel.startswith("web/") and rel.endswith((".ts", ".vue", ".js", ".mjs")):
        if rel.startswith(("web/test/", "web/e2e/")) or ".test." in rel or ".spec." in rel:
            test_lines += nlines
        else:
            prod_lines += nlines
    elif rel.startswith("scripts/") and rel.endswith((".sh", ".py", ".mjs", ".jq", ".txt")):
        bn = os.path.basename(rel)
        if TEST_SCRIPT_RE.match(bn):
            test_lines += nlines
        else:
            prod_lines += nlines

ratio = (test_lines / prod_lines) if prod_lines else 0.0
print(f"test-hygiene: prod={prod_lines} lines, test={test_lines} lines, ratio={ratio:.2f}x (informational)")

if violations:
    for item in violations:
        print(f"FAIL: {item}", file=sys.stderr)
    sys.exit(1)
PY
