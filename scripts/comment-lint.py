import fnmatch
import hashlib
import re
import sys
from functools import cache
from pathlib import Path

from tree_sitter_language_pack import get_parser

ROOT = Path(__file__).resolve().parent.parent

IMMUTABLE = {
    "internal/database/migrations/0001_schema_migrations.sql": "5a9f6e4604c59c9da30c6c42b13917fb0d28c415d7759d93a586885555278541",
}

LANGUAGES = {
    ".conf": "gitignore", ".css": "css", ".cjs": "javascript", ".go": "go",
    ".html": "html", ".js": "javascript", ".json": "json", ".jsx": "javascript",
    ".mjs": "javascript", ".mk": "make", ".py": "python", ".sh": "bash",
    ".sql": "sql", ".toml": "toml", ".ts": "typescript", ".tsx": "tsx",
    ".yaml": "yaml", ".yml": "yaml", ".gitignore": "gitignore", ".gitattributes": "gitignore",
    ".dockerignore": "gitignore", ".prettierignore": "gitignore", "Makefile": "make",
    "makefile": "make", "go.mod": "gomod",
}

REFERENCE = rb"/// <reference (?:path|types|lib|no-default-lib)=([\"'])[^\"'\r\n]+\1[ \t]*/>"

DIRECTIVES = {
    "go": rb"//go:(?:build[ \t]+tools|embed[ \t]+(?!.*//)\S+(?:[ \t]+\S+)*)",
    "gomod": rb"// indirect",
    "sql": rb"-- name: [A-Za-z_][A-Za-z0-9_]* :(?:one|many|exec|execrows|execresult|batch|copyfrom)",
    "typescript": REFERENCE, "tsx": REFERENCE, "javascript": REFERENCE,
}

SHEBANG = rb"#![ \t]*/[^\s]+(?:[ \t]+[^\s#]+)*"
SH_SHEBANG = rb"#![^\n]*\b(?:bash|sh)\b"
DOCKER_SYNTAX = rb"# syntax=docker/dockerfile:[A-Za-z0-9_.-]+(?:@sha256:[0-9a-f]{64})?"
GH_VERSION = rb"# v[0-9]+\.[0-9]+\.[0-9]+"
GH_USES = rb"[ \t]*-[ \t]+uses:[ \t]*\S+@[0-9a-fA-F]{40}[ \t]*"
GH_EXPRESSION = re.compile(rb"\$\{\{[^}\n]*\}\}")

parser = cache(get_parser)


def walk(node):
    stack = [node]
    while stack:
        node = stack.pop()
        yield node
        stack.extend(reversed(node.named_children))


def run_key_pair(node):
    pair = node.parent.parent if node.parent and node.parent.parent else None
    if pair and pair.type == "block_mapping_pair":
        key = pair.child_by_field_name("key")
        if key is not None and key.text.strip(b"\"'") == b"run":
            return pair
    return None


def heredoc_command_name(node):
    command = node.parent.parent.child_by_field_name("body")
    name = command.child_by_field_name("name")
    return name.text.rsplit(b"/", 1)[-1] if name else None


def literal_shell_script(node):
    name = node.child_by_field_name("name")
    if name is None:
        return None
    arguments = list(node.children_by_field_name("argument"))
    command = name.text.rsplit(b"/", 1)[-1]
    if command in (b"run_in", b"env"):
        index = len(arguments)
        for i, arg in enumerate(arguments):
            if arg.text.rsplit(b"/", 1)[-1] in (b"sh", b"bash"):
                index = i
                break
        arguments = arguments[index + 1:]
    elif command not in (b"sh", b"bash"):
        return None
    for arg, script in zip(arguments, arguments[1:]):
        if arg.text == b"-c" and script.type in ("raw_string", "string"):
            return script
    return None


def make_comments(node, base):
    text = node.text
    ranges = [(child.start_byte, child.end_byte) for child in node.named_children]
    position = 0
    while position < len(text):
        start = text.find(b"#", position)
        if start == -1:
            return
        if any(low <= node.start_byte + start < high for low, high in ranges):
            position = start + 1
            continue
        head = text[:start]
        if (len(head) - len(head.rstrip(b"\\"))) % 2:
            position = start + 1
            continue
        end = text.find(b"\n", start)
        if end == -1:
            end = len(text)
        yield base + node.start_point.row + 1 + head.count(b"\n"), text[start:end].rstrip(b" \t\r")
        position = end


def scan(language, data, base=0, direct=True):
    lines = data.splitlines()
    for node in walk(parser(language).parse(data).root_node):
        if node.type in ("comment", "marginalia"):
            if node.parent and node.parent.type in ("string", "quoted_attribute_value"):
                continue
            text = node.text.rstrip(b" \t\r")
            if node.start_byte == 0 and re.fullmatch(SHEBANG, text):
                continue
            if direct and allowed(language, lines, node):
                continue
            yield base + node.start_point.row + 1, text
        elif language == "make" and node.type == "text":
            yield from make_comments(node, base)
        elif language == "make" and node.type in ("recipe_line", "shell_command"):
            yield from scan("bash", node.text.lstrip(b"@+-").replace(b"$$", b"$"), base + node.start_point.row, False)
        elif language == "bash" and node.type == "command":
            script = literal_shell_script(node)
            if script is not None:
                body = script.text[1:-1]
                if body:
                    yield from scan("bash", body, base + script.start_point.row, False)
        elif language == "bash" and node.type == "heredoc_body":
            text = node.text
            first_line = text.split(b"\n", 1)[0].rstrip()
            if text.strip() and (re.match(SH_SHEBANG, first_line) or heredoc_command_name(node) in (b"bash", b"sh")):
                yield from scan("bash", text, base + node.start_point.row, False)
        elif language == "dockerfile" and node.type == "shell_command":
            yield from scan("bash", node.text, node.start_point.row, False)
        elif language == "html" and node.type in ("script_element", "style_element"):
            raw = next((child for child in node.named_children if child.type == "raw_text"), None)
            if raw is not None and raw.text.strip():
                embedded = "javascript" if node.type == "script_element" else "css"
                yield from scan(embedded, raw.text, raw.start_point.row, False)
        elif language == "yaml" and node.type == "block_scalar":
            if run_key_pair(node) is not None:
                body = node.text.partition(b"\n")[2]
                if body:
                    yield from scan("bash", GH_EXPRESSION.sub(b"x", body), node.start_point.row + 1, False)
        elif language == "yaml" and node.type in ("double_quote_scalar", "single_quote_scalar"):
            if run_key_pair(node) is not None:
                body = node.text[1:-1]
                if body:
                    yield from scan("bash", GH_EXPRESSION.sub(b"x", body), node.start_point.row, False)


def allowed(language, lines, node):
    text = node.text.rstrip(b" \t\r")
    prefix = lines[node.start_point.row][:node.start_point.column]
    if language == "dockerfile" and node.start_byte == 0:
        return bool(re.fullmatch(DOCKER_SYNTAX, text))
    if language == "make":
        if text.startswith(b"##@"):
            return not prefix
        return text.startswith(b"##") and bool(re.fullmatch(rb"[a-zA-Z0-9_-]+:[^#]*", prefix))
    if language == "yaml" and re.fullmatch(GH_VERSION, text):
        return bool(re.fullmatch(GH_USES, prefix))
    directive = DIRECTIVES.get(language)
    return bool(directive and re.fullmatch(directive, text)) and (language == "gomod" or not prefix.strip())


def main():
    patterns = [line.strip() for line in (ROOT / "scripts/generated-paths.conf").read_text().splitlines() if line.strip() and not line.startswith("#")]
    candidates = [p for pattern in patterns for p in (pattern, pattern.replace("/**/", "/"))]
    failed = False
    for name in sys.argv[1:]:
        path = Path(name)
        if not path.is_file() or path.is_symlink():
            continue
        data = path.read_bytes()
        try:
            data.decode("utf-8")
            relative = path.resolve().relative_to(ROOT).as_posix()
        except (UnicodeDecodeError, ValueError):
            continue
        if b"\0" in data:
            continue
        if relative.startswith("web/dist/") or any(fnmatch.fnmatchcase(relative, p + suffix) for p in candidates for suffix in ("", "/*")):
            continue
        digest = IMMUTABLE.get(relative)
        if digest and hashlib.sha256(data).hexdigest() == digest:
            continue
        language = "dockerfile" if path.name.startswith("Dockerfile") else LANGUAGES.get(path.name) or LANGUAGES.get(path.suffix)
        if language is None:
            continue
        for line, text in scan(language, data):
            message = " ".join(text.decode(errors="replace").split())
            print(f"{relative}:{line}: {message}")
            failed = True
    return int(failed)


if __name__ == "__main__":
    sys.exit(main())
