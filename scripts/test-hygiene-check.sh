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
SMOKE_SCRIPTS = {
    "deploy/production/controller-release-smoke.sh",
    "scripts/agent-package-lifecycle-smoke.sh", "scripts/database-postgres-smoke.sh",
    "scripts/e2e.sh", "scripts/release-controller-image-smoke.sh", "scripts/validate-release-packages.sh",
}
OPERATOR_SCRIPTS = {
    "scripts/check-agent-storage.sh", "scripts/export-node-sealing-keys.py",
    "scripts/postgres-backup.sh", "scripts/verify-bootstrap-endpoint.sh",
}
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


def check_rust_sleep(rel, lines, start=1):
    for idx, line in enumerate(lines, start):
        if ("std::thread::sleep(" in line or "tokio::time::sleep(" in line) and "// virtual-time" not in line:
            violations.append(f"forbidden unit sleep at {rel}:{idx}")


for entry in sorted(set(files.split(b"\0")) - {b""}):
    rel = os.fsdecode(entry)
    path = root / rel
    name = path.name
    suffix = path.suffix
    if (suffix in {".lock", ".sum", ".md"} or name in {"package-lock.json", "checksums.txt", "CODEOWNERS"}
            or {"testdata", "fixture", "fixtures"}.intersection(Path(rel).parts)):
        continue

    if entry in generated:
        category = "generated"
    elif rel in SMOKE_SCRIPTS:
        category = "test"
    elif suffix == ".go":
        category = "test" if name.endswith("_test.go") else "go"
    elif suffix == ".rs":
        if ("/tests/" in f"/{rel}" or rel.startswith("rust/crates/test-support/")
                or rel.endswith(("_test.rs", "_tests.rs", "/tests.rs"))):
            category = "test"
        else:
            category = "engineering" if name == "build.rs" else "rust"
    elif rel.startswith("web/") and suffix in {".ts", ".vue", ".js", ".mjs", ".css", ".html"}:
        if rel.startswith(("web/test/", "web/e2e/")) or ".test." in name or ".spec." in name:
            category = "test"
        else:
            category = "web" if rel.startswith("web/src/") or rel == "web/index.html" else "engineering"
    elif ((rel.startswith("deploy/") and suffix in {".sh", ".py"})
          or rel == "deploy/managed-node/vpn-session-hook" or rel in OPERATOR_SCRIPTS):
        category = "python_shell"
    elif (rel == "openapi/openapi.yaml" or (rel.startswith("proto/") and suffix == ".proto")
          or (rel.startswith(("control-plane/migrations/", "deploy/")) and suffix == ".sql")):
        category = "schema_sql"
    elif rel.startswith(("web/test/", "web/e2e/")):
        continue  # Non-source test data is not engineering configuration.
    elif (name == "Dockerfile" or suffix == ".Dockerfile"
          or (rel.startswith(("scripts/", "deploy/", ".github/", "proto/", "openapi/", "rust/", "web/"))
              and suffix in {".sh", ".py", ".jq", ".js", ".mjs", ".yaml", ".yml", ".toml",
                             ".service", ".conf", ".example", ".caddy", ".acme", ".template", ".sysusers", ".tmpfiles"})
          or name in {"Caddyfile", "go.mod"}
          or rel in {".agents/setup", ".gitattributes", ".gitignore", ".dockerignore", ".tool-versions", ".nvmrc",
                     ".node-version", "Makefile", "go.work", "install.env.example", "openapi/approved-retirements.txt",
                     "web/.prettierignore", "web/components.json", "web/package.json", "web/tsconfig.json"}):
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
