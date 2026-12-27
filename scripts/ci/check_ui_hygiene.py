#!/usr/bin/env python3
"""Static UI & Design-System Hygiene Gate for PaperForge-Desktop (MyGo + AsterUI).

Adapted from AsterLab's check_ui_hygiene.py with zero legacy debt from Day 0:
all active UI packages (cmd/, internal/floatbook/, internal/studio/, internal/uikit/, plugin/)
must pass with 0 violations.
"""

from __future__ import annotations

import pathlib
import re
import sys

ROOT = pathlib.Path(__file__).resolve().parents[2]

ACTIVE_UI_DIRS = [
    ROOT / "cmd",
    ROOT / "internal" / "floatbook",
    ROOT / "internal" / "studio",
    ROOT / "internal" / "uikit",
    ROOT / "plugin",
]

# Theme adapter package/file is the sole place allowed to bridge/calibrate colors.
THEME_EXEMPT_PREFIXES = (
    "internal/theme/",
    "plugin/theme.go",
)

LITERAL_COLOR_RE = re.compile(r"\b(?:ui|s|style)\.(Hex|RGBA)\(")
TINY_REM_RE = re.compile(r"\bt\.Rem\(\s*0?\.(?:[0-7]\d*|8[0-4])\s*\)")
RAW_CTX_MENU_RE = re.compile(r"\bcomponents\.ContextMenu\(")
LITERAL_FONT_RE = re.compile(r"\bFontSize\(\s*[0-9]")
LITERAL_RADIUS_RE = re.compile(r"\bRadius\(\s*(?!0(?:\.0+)?\s*\))[0-9]")
PADDING_CALL_RE = re.compile(r"\b(?:ui|s|style)\.Padding\(([^)]+)\)")
NUMERIC_ARG_RE = re.compile(r"^[0-9]+(?:\.[0-9]+)?$")
GRADIENT_RE = re.compile(r"\bui\.(?:GradientFill\(|LinearGradient\b)")
RAW_SELECT_BASE_RE = re.compile(r"\bui\.SelectBase\(")
SPACING_ARITH_RE = re.compile(r"Spacing[0-9]+\)\s*[+-]\s*[0-9]")
EMOJI_UI_RE = re.compile(r'ui\.Text\("[^"]*[\U0001F300-\U0001FAFF\u2600-\u27BF][^"]*"\)')


def iter_go_files(dirs: list[pathlib.Path]):
    seen: set[pathlib.Path] = set()
    for d in dirs:
        if not d.is_dir():
            continue
        for p in sorted(d.rglob("*.go")):
            rp = p.resolve()
            if p.name.endswith("_test.go") or rp in seen:
                continue
            seen.add(rp)
            yield p


def has_nonzero_literal_padding(line: str) -> str | None:
    for m in PADDING_CALL_RE.finditer(line):
        args = [a.strip() for a in m.group(1).split(",")]
        if any(NUMERIC_ARG_RE.match(a) and float(a) != 0 for a in args):
            return m.group(0)
    return None


def main() -> int:
    violations: list[str] = []
    checked = 0

    for path in iter_go_files(ACTIVE_UI_DIRS):
        checked += 1
        rel = path.relative_to(ROOT).as_posix()
        is_theme_pkg = any(rel.startswith(prefix) for prefix in THEME_EXEMPT_PREFIXES)

        for lineno, line in enumerate(path.read_text(encoding="utf-8").splitlines(), 1):
            stripped = line.strip()
            if stripped.startswith("//"):
                continue
            if not is_theme_pkg:
                if m := LITERAL_COLOR_RE.search(line):
                    violations.append(
                        f"{rel}:{lineno}: literal color {m.group(0)} banned; use AsterUI/internal/theme Tokens"
                    )
            if m := TINY_REM_RE.search(line):
                violations.append(
                    f"{rel}:{lineno}: sub-12px {m.group(0)} banned; use theme Tokens Text* floor"
                )
            if RAW_CTX_MENU_RE.search(line):
                violations.append(
                    f"{rel}:{lineno}: raw components.ContextMenu(...) banned; use AsterUI craft.ContextMenu"
                )
            if LITERAL_FONT_RE.search(line):
                violations.append(
                    f"{rel}:{lineno}: literal FontSize(...) banned; use tok.Text* tokens"
                )
            if pad := has_nonzero_literal_padding(line):
                violations.append(
                    f"{rel}:{lineno}: literal {pad} banned; use tok.Spacing* or tok.Space(...)"
                )
            if LITERAL_RADIUS_RE.search(line):
                violations.append(
                    f"{rel}:{lineno}: literal Radius(...) banned; use tok.ControlRadius/PanelRadius/DialogRadius/PillRadius or ConcentricRadius"
                )
            if m := GRADIENT_RE.search(line):
                violations.append(
                    f"{rel}:{lineno}: {m.group(0)} banned in active UI; use solid theme Tokens surfaces"
                )
            if RAW_SELECT_BASE_RE.search(line):
                violations.append(
                    f"{rel}:{lineno}: raw ui.SelectBase(...) banned; use components.Select/SelectString"
                )
            if m := SPACING_ARITH_RE.search(line):
                violations.append(
                    f"{rel}:{lineno}: spacing arithmetic evasion '{m.group(0)}' banned; use 4px grid tokens directly"
                )
            if EMOJI_UI_RE.search(line):
                violations.append(
                    f"{rel}:{lineno}: UI emoji banned; use AsterUI icons/lucide vector icons"
                )

    if violations:
        print("PaperForge-Desktop UI hygiene check failed:", file=sys.stderr)
        for v in violations:
            print("  " + v, file=sys.stderr)
        return 1

    print(f"ui hygiene check: ok ({checked} active UI Go files checked, 0 violations)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
