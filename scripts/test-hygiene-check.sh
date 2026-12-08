#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
if (($# > 0)); then
  echo "usage: $0" >&2
  exit 2
fi

python3 - "${ROOT}" <<'PY'
import os
from pathlib import Path
import re
import subprocess
import sys

root = Path(sys.argv[1])

DB_ENV_RE = re.compile(r"OCSERV_TEST_(?:OWNER_|INITIALIZATION_)?DATABASE_URL")
# Use rustfmt indentation for inline modules rather than counting braces inside Rust code and strings.
RUST_TEST_MODULE_RE = re.compile(
    r"^(?P<indent>[ \t]*)#\[cfg\(test\)\][ \t]*\n"
    r"(?:^(?P=indent)#\[[^\n]*\][ \t]*\n|^[ \t]*\n)*"
    r"^(?P=indent)(?:pub(?:\([^\n)]*\))? )?mod \w+ \{[^\n]*\n"
    r".*?^(?P=indent)\}",
    re.MULTILINE | re.DOTALL,
)

git = ["git", "-C", root]
files = subprocess.check_output([*git, "ls-files", "-z", "--cached", "--others", "--exclude-standard"])
attrs = subprocess.check_output([*git, "check-attr", "-z", "--stdin", "linguist-generated"], input=files).split(b"\0")
generated = {path for path, value in zip(attrs[::3], attrs[2::3]) if value == b"true"}
production = ("go", "rust", "web", "python_shell")
counts = dict.fromkeys((*production, "engineering", "schema_sql", "generated", "test"), 0)
violations = []
web_sources = {".ts", ".vue", ".js", ".mjs", ".css", ".html"}
config_suffixes = {".yaml", ".yml", ".toml", ".json", ".lock", ".mod", ".work", ".jq"}


def check_rust_sleep(rel, lines, start=1):
    for idx, line in enumerate(lines, start):
        if ("std::thread::sleep(" in line or "tokio::time::sleep(" in line) and "// virtual-time" not in line:
            violations.append(f"forbidden unit sleep at {rel}:{idx}")


for entry in sorted(set(files.split(b"\0")) - {b""}):
    rel = os.fsdecode(entry)
    path = root / rel
    name = path.name
    suffix = path.suffix
    parts = Path(rel).parts
    if entry in generated:
        category = "generated"
    elif (suffix in {".sum", ".md"} or name.endswith(("Cargo.lock", "-lock.json"))
          or {"testdata", "fixture", "fixtures"}.intersection(parts)):
        continue
    elif suffix == ".go":
        category = "test" if name.endswith("_test.go") else "go"
    elif suffix == ".rs":
        category = "rust"
        if "tests" in parts or "test-support" in parts or name.endswith(("_test.rs", "_tests.rs")) or name == "tests.rs":
            category = "test"
        elif name == "build.rs":
            category = "engineering"
    elif rel.startswith(("web/test/", "web/e2e/")):
        if suffix not in web_sources:
            continue
        category = "test"
    elif rel.startswith("web/") and suffix in web_sources:
        category = "test" if ".test." in name or ".spec." in name else "web"
    elif suffix in {".proto", ".sql"} or rel == "openapi/openapi.yaml":
        category = "schema_sql"
    elif parts[0] in {"scripts", "deploy"} and (suffix in {".sh", ".py"} or name.endswith("-hook")):
        category = "test" if name.endswith("-smoke.sh") else "python_shell" if parts[0] == "deploy" else "engineering"
    elif (parts[0] in {"deploy", ".github", ".agents"} or suffix in config_suffixes | {".Dockerfile", ".example"}
          or name in {"Makefile", "Dockerfile", ".nvmrc", ".tool-versions", ".node-version"}
          or name.endswith("ignore") or name == ".gitattributes"):
        category = "engineering"
    else:
        continue

    if not path.is_file() or path.is_symlink():
        continue
    try:
        data = path.read_bytes()
        if b"\0" in data:
            continue
        text = data.decode("utf-8")
    except (OSError, UnicodeDecodeError):
        continue
    text = text.replace("\r\n", "\n").replace("\r", "\n")
    lines = text.splitlines()
    counts[category] += len(lines)

    if suffix == ".go" and category == "test":
        has_int_tag = bool(lines and re.match(r"^//go:build\s+.*\bintegration\b", lines[0]))
        if DB_ENV_RE.search(text) and not has_int_tag:
            violations.append(f"missing '//go:build integration' on line 1: {rel}")
        if not has_int_tag and "synctest.Test" not in text:
            for idx, line in enumerate(lines, 1):
                if "time.Sleep(" in line and "// synctest" not in line:
                    violations.append(f"forbidden unit time.Sleep at {rel}:{idx}")
    elif suffix == ".rs" and category != "generated":
        if category == "test":
            check_rust_sleep(rel, lines)
        else:
            for module in RUST_TEST_MODULE_RE.finditer(text):
                inline_lines = module[0].splitlines()
                counts["test"] += len(inline_lines)
                counts[category] -= len(inline_lines)
                check_rust_sleep(rel, inline_lines, text.count("\n", 0, module.start()) + 1)

prod_lines = sum(counts[key] for key in production) + counts["schema_sql"]
ratio = counts["test"] / prod_lines if prod_lines else 0.0
breakdown = ", ".join(f"{key}={lines}" for key, lines in counts.items())
print(f"test-hygiene: {breakdown}, prod={prod_lines} lines, ratio={ratio:.2f}x (informational)")

if violations:
    for item in violations:
        print(f"FAIL: {item}", file=sys.stderr)
    sys.exit(1)
PY
