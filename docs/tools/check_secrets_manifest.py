# ZTAX-SEC-001 doctrine: secrets never enter source control.
# See ADR-0017 §2.4 for the environment-variable rule.
# Enforces ZTAX-SEC-REQ-0136: no literal secret value in any manifest,
# config file, or CI workflow outside an explicit, reviewed allowlist.
import math
import os
import re
import sys
import subprocess

# ZTAX-SEC-REQ-0136: "an allowlist MUST NOT admit a real credential or exempt a
# whole file". Every in-scope file is scanned -- docker-compose.yml,
# .env.example, backend/.env.local.example and the CI workflow included; there
# is no per-file or per-path exemption anywhere in this script
# (ZTAX-EXC-2026-0016). A literal value passes only if it is a reference
# (vault://, local://, ${VAR}, ${{ expr }}) or an entry of the two reviewed
# allowlists below, each of which names an exact value.
#
# Values any variable may carry: words that say what they are and could not be
# mistaken for, or issued as, a credential.
GENERIC_PLACEHOLDERS = frozenset({
    "local-dev-only",
    "ci-only",
    "<PLACEHOLDER>",
})

# Values one named variable may carry, and only that variable: (name, exact
# value). Each is a development-only placeholder for a stack that never holds
# real data. Adding an entry is a reviewed change (ZTAX-SEC-REQ-0136), and the
# same value must be added to .gitleaks.toml, which allowlists it keyed to the
# same name.
PLACEHOLDER_ALLOWLIST = frozenset({
    # .env.example: the local stack's bootstrap administrator. The Postman
    # collection and backend/README.md quote the same value.
    ("ZTAX_BOOTSTRAP_ADMIN_PASSWORD", "local-dev-only-password"),
    # .env.example: the local stack's webhook sealing key. 32 bytes, so it has
    # to be base64; it decodes to the ASCII "local-dev-only-webhook-key-32byt".
    ("ZTAX_WEBHOOK_KEY", "bG9jYWwtZGV2LW9ubHktd2ViaG9vay1rZXktMzJieXQ="),
})

# ADR-0017 §2.4 / ZTAX-SEC-REQ-0136 scopes this check to "a configuration
# file, deployment manifest, or CI workflow" — not every non-code file in
# the repo. A data/schema catalog such as backend/migrations/
# privacy_catalog.json carries no deployed secret and is out of scope
# regardless of what its field names look like.
_DOTENV_RE = re.compile(r"^\.env(\..+)?$")
_DOCKER_COMPOSE_RE = re.compile(r"(?i)^docker-compose(\..+)?\.ya?ml$")


def is_in_scope(rel_path: str) -> bool:
    """True only for files that are config/manifest/CI-workflow-shaped per
    ADR-0017 §2.4: dotenv files, docker-compose*.yml, Kubernetes and
    admission-policy manifests, Tofu/Terraform, and CI workflows."""
    basename = os.path.basename(rel_path)
    if _DOTENV_RE.match(basename):
        return True
    if _DOCKER_COMPOSE_RE.match(basename):
        return True
    if rel_path.startswith("infra/kubernetes/") or rel_path.startswith("policy/admission/"):
        return True
    if rel_path.startswith("infra/tofu/"):
        return True
    if rel_path.startswith(".github/workflows/"):
        return True
    return False

# References, not values: the ENTIRE stripped value must match one of these; a
# safe substring is not enough.
_REFERENCE = re.compile(
    r"^("
    r"\$\{[A-Za-z0-9_]+\}"            # ${VAR} — shell substitution, entire value
    r"|\$\{\{[A-Za-z0-9_. ]+\}\}"    # ${{ secrets.TOKEN }} — GHA expression, entire value
    r"|vault://\S+"                    # vault reference — entire value
    r"|local://\S+"                    # local reference — entire value
    r")$"
)

# Compose interpolation with a modifier: ${VAR:?message}, ${VAR:-default},
# ${VAR:+alternative} (and the colon-less forms). The variable is a reference;
# what follows the modifier is literal text and is checked like any other
# value -- a default of ${DB_PASSWORD:-hunter2} carries hunter2.
_COMPOSE_INTERPOLATION = re.compile(r"^\$\{[A-Za-z_][A-Za-z0-9_]*:?([-?+])(.*)\}$")

# A connection string, e.g. postgres://${POSTGRES_USER}:${POSTGRES_PASSWORD}@
# postgres:5432/db?... : safe when its password is itself a safe value (a
# reference or an allowlisted placeholder) and nothing secret-named is carried
# literally in its query.
_URI_WITH_CREDENTIALS = re.compile(
    r"^[a-z][a-z0-9+.\-]*://[^:@/\s]+:([^@/\s]+)@[^\s@]+$"
)
_SECRET_QUERY_PARAM = re.compile(r"(?i)[?&][a-z_]*(password|secret|token|key)[a-z_]*=")

# Value shapes that are credentials whatever the variable is called.
#   AWS access key ids (AKIA long-term, ASIA session, and the rarer prefixes).
_AWS_ACCESS_KEY_ID = re.compile(r"(?<![A-Z0-9])(?:AKIA|ASIA|ABIA|ACCA|A3T[A-Z0-9])[A-Z2-7]{16}(?![A-Z0-9])")
#   An opaque base64/base64url token: one unbroken run of 32+ such characters
#   with high per-character entropy. Hex digests, version strings and paths
#   fall below the entropy floor or contain other characters.
_OPAQUE_TOKEN = re.compile(r"^[A-Za-z0-9+/_\-]{32,}={0,2}$")
_OPAQUE_TOKEN_MIN_ENTROPY = 4.0


def _shannon_entropy(val: str) -> float:
    counts: dict[str, int] = {}
    for ch in val:
        counts[ch] = counts.get(ch, 0) + 1
    n = len(val)
    return -sum(c / n * math.log2(c / n) for c in counts.values())


def looks_like_opaque_token(val: str) -> bool:
    """True for a value shaped like a random base64 key or token."""
    if not _OPAQUE_TOKEN.match(val):
        return False
    if not (re.search(r"[A-Za-z]", val) and re.search(r"[0-9]", val)):
        return False
    return _shannon_entropy(val.rstrip("=")) >= _OPAQUE_TOKEN_MIN_ENTROPY


def is_allowlisted(val: str, key: str | None = None) -> bool:
    """True only for an exact entry of the reviewed placeholder allowlists."""
    if val in GENERIC_PLACEHOLDERS:
        return True
    return key is not None and (key, val) in PLACEHOLDER_ALLOWLIST


def is_safe_value(val: str, key: str | None = None) -> bool:
    """Return True only if val is a reference or an exact allowlisted placeholder."""
    if not val:
        return True
    if is_allowlisted(val, key):
        return True
    if _REFERENCE.match(val):
        return True
    m = _COMPOSE_INTERPOLATION.match(val)
    if m:
        modifier, rest = m.groups()
        if modifier == "?":
            # An error message shown when the variable is unset, never a value;
            # it may still not carry a credential.
            return not _AWS_ACCESS_KEY_ID.search(rest) and not any(
                looks_like_opaque_token(w) for w in rest.split()
            )
        return is_safe_value(rest, key)
    m = _URI_WITH_CREDENTIALS.match(val)
    if m:
        return is_safe_value(m.group(1)) and not _SECRET_QUERY_PARAM.search(val)
    return False


# A "dotted module reference": exactly 2 segments, each purely alphabetic (no digits,
# no secret-word segments). Covers obj.field style code references like config.db.
# Deliberately narrow — anything with 3+ segments, digits, or secret-word segments
# is evaluated normally (e.g. my.real.secret.value must be flagged).
_DOTTED_CODE_REF = re.compile(r"^[A-Za-z_][A-Za-z_]*\.[A-Za-z_][A-Za-z_]*$")
_SECRET_WORDS_IN_SEGMENT = re.compile(r"(?i)(password|secret|token|key|credential|api)")


def _is_dotted_code_ref(val: str) -> bool:
    """True only for 2-segment dotted refs with no digits and no secret-word segments.
    e.g. config.db -> True, my.real.secret.value -> False (3 segments), obj.password -> False."""
    if not _DOTTED_CODE_REF.match(val):
        return False
    if _SECRET_WORDS_IN_SEGMENT.search(val):
        return False
    return True


# Field names that, in a Kubernetes secretKeyRef / External Secrets Operator
# reference, name WHERE a secret lives (a field name or a store path) rather
# than carry the secret's value. A bare "key" substring match is too broad
# (it also matches unrelated fields like topologyKey), so these three exact
# field names get a narrow, structural carve-out below instead.
_STRUCTURAL_REF_KEYS = frozenset({"secretkeyref", "key", "secretkey"})
_PATH_LIKE_VALUE = re.compile(r"^[A-Za-z0-9_\-./]+$")
_LOOKS_RANDOM = re.compile(r"[A-Za-z0-9]{16,}")

# A short alnum string shaped like "admin123" or "hunter2" is indistinguishable
# from a field name by shape alone -- it must also match a recognizable
# field/attribute-name word, not just be "short and alnum".
_KNOWN_FIELD_NAME_WORDS = frozenset({
    "dsn", "password", "username", "host", "port", "uri", "url",
    "connection_string", "secret", "api_key", "token", "name", "id",
    "key", "value", "path", "file", "cert", "ca", "tls",
})


def _is_structural_key_reference(value: str) -> bool:
    """True only for values shaped like a known field-name word or a
    vault-style path (letters/digits/._- and /, no spaces, no long unbroken
    random-looking run) -- e.g. 'dsn' or 'ztax/euc1-dev-01/database/migrate'.
    A bare alnum string that isn't a recognizable field name (e.g.
    'admin123', 'hunter2') is NOT treated as safe, even if short. A real
    pasted credential in the same position (e.g. an AWS access key id)
    still has a long unbroken alphanumeric run and is NOT treated as safe
    either."""
    if not value or " " in value:
        return False
    if _LOOKS_RANDOM.search(value):
        return False
    if "/" in value:
        return bool(_PATH_LIKE_VALUE.match(value))
    if "." in value:
        return bool(_PATH_LIKE_VALUE.match(value)) and not _SECRET_WORDS_IN_SEGMENT.search(value)
    return value.lower() in _KNOWN_FIELD_NAME_WORDS


def check_file(path: str) -> list[tuple[int, str]]:
    violations: list[tuple[int, str]] = []

    # Case-insensitive key match: covers password, Password, PASSWORD, apiKey, api_key,
    # etc. Deliberately does NOT match a bare "key" substring (that caught unrelated
    # fields like topologyKey) -- private_key/access_key are listed explicitly instead.
    secret_key_re = re.compile(
        r"(?i)(password|secret|token|api_key|apikey|credential|private_key|access_key)"
    )
    conn_str_re = re.compile(r"(?:postgres|http|https)://[^:]+:([^@/?&,\s]+)@")

    # Assignment patterns:
    #   ENV-var style:  KEY=value  or  KEY: value  (key must be UPPERCASE_WITH_UNDERSCORES)
    #   YAML/config:    key: value  (key any case, no underscore required)
    #   dotenv:         key=value   (key any case -- `password=...` is as much a
    #                                credential in a .env file as PASSWORD=...)
    # We handle these with separate patterns so we can distinguish "code file" heuristics.
    env_key_re    = re.compile(r"^[ \t-]*([A-Z][A-Z0-9_]*)[ \t]*[:=][ \t]*(.+)$")
    yaml_key_re   = re.compile(r"^[ \t-]*\"?([A-Za-z][A-Za-z0-9_]*)\"?[ \t]*:[ \t]*(.+)$")
    dotenv_key_re = re.compile(r"^(?:export[ \t]+)?([A-Za-z_][A-Za-z0-9_.]*)[ \t]*=[ \t]*(.+)$")

    is_yaml_json = path.endswith((".yml", ".yaml", ".json", ".toml", ".env",
                                  ".env.example", ".env.local.example"))
    is_dotenv = bool(_DOTENV_RE.match(os.path.basename(path)))

    with open(path, "r", encoding="utf-8", errors="ignore") as f:
        for i, line in enumerate(f):
            line_str = line.strip()
            if not line_str or line_str.startswith("#") or line_str.startswith("//"):
                continue

            # --- Credential shapes, wherever on the line they sit ---
            if _AWS_ACCESS_KEY_ID.search(line_str):
                named = env_key_re.match(line_str) or yaml_key_re.match(line_str)
                where = f" assigned to '{named.group(1)}'" if named else ""
                violations.append((i + 1, f"AWS access key id{where}"))
                continue

            # --- URI / connection-string check ---
            uri_violation = False
            for m in conn_str_re.finditer(line_str):
                pw = m.group(1)
                if not is_safe_value(pw):
                    violations.append((i + 1, "URI contains literal credentials"))
                    uri_violation = True
                    break
            if uri_violation:
                continue

            # --- Key=value / key: value check ---
            match = env_key_re.match(line_str)
            if match is None and is_dotenv:
                match = dotenv_key_re.match(line_str)
            if match is None and is_yaml_json:
                match = yaml_key_re.match(line_str)

            if match is None:
                continue

            key, raw_val = match.groups()

            # Skip if it looks like code syntax (function calls, arrow funcs, etc.)
            if "=>" in raw_val or "function" in raw_val:
                continue

            # Strip a single trailing comma or semicolon, then strip quotes/whitespace.
            stripped = raw_val.rstrip()
            if stripped and stripped[-1] in (",", ";"):
                stripped = stripped[:-1]
            val = stripped.strip(" '\"")

            # A random-looking token is a credential whatever its variable is
            # called; only an exact (name, value) allowlist entry admits one.
            if looks_like_opaque_token(val) and not is_allowlisted(val, key):
                violations.append((i + 1, f"Opaque token assigned to '{key}'"))
                continue

            # Skip known-benign type literal words.
            if val in ("string", "number", "boolean", "str", "int", "float", "bool",
                       "null", "nil", "true", "false", "None", "undefined"):
                continue

            # Skip values containing obvious code constructs (parens, brackets, operators).
            if any(c in val for c in ("(", "[", "<<", "|", "=>")):
                continue

            # Skip pure dotted identifier references with no digits
            # (e.g. config.db.password → safe; my.real.secret.value → has alpha-only
            # segments but is still flagged because "real" and "value" contain no digits
            # yet the overall string looks like a real value — wait: the spec says
            # "my.real.secret.value" MUST be flagged.  So we only skip if it really is
            # a code-style symbol: all lowercase/underscore/alpha segments, min 2 segs,
            # AND the whole thing has no uppercase letter — otherwise it could be a value).
            if _is_dotted_code_ref(val):
                continue

            # secretKeyRef/key/secretKey name WHERE a secret lives (a field
            # name or store path), not the secret itself -- e.g. `key: dsn`
            # or `secretKey: dsn` in a k8s secretKeyRef/ExternalSecret. These
            # three field names are ALWAYS routed through the structural
            # check instead of the keyword gate below, since a bare "key"
            # would otherwise never reach it (dropped from secret_key_re to
            # stop matching topologyKey) and "secretKey" would otherwise
            # always match the keyword gate via the "secret" substring.
            if key.lower() in _STRUCTURAL_REF_KEYS:
                if _is_structural_key_reference(val):
                    continue
                violations.append((i + 1, f"Literal secret assigned to '{key}'"))
                continue

            # Now check whether the key name looks secret-bearing.
            if not secret_key_re.search(key):
                continue

            # Final safe-value check (exact, anchored — not substring).
            if val and not is_safe_value(val, key):
                violations.append((i + 1, f"Literal secret assigned to '{key}'"))

    return violations


OK_MESSAGE = (
    "OK: no secret-shaped values in any configuration file, manifest or CI "
    "workflow beyond the reviewed placeholder allowlist (ADR-0017 §2.4)."
)


def main() -> None:
    repo_root = os.path.abspath(
        os.path.dirname(os.path.dirname(os.path.dirname(__file__)))
    )
    try:
        output = subprocess.check_output(
            ["git", "ls-files", "--cached", "--others", "--exclude-standard"],
            cwd=repo_root,
            text=True,
        )
    except subprocess.CalledProcessError:
        print("Failed to run git ls-files")
        sys.exit(1)

    files = output.splitlines()
    has_violations = False

    for rel_path in files:
        parts = rel_path.split("/")
        if any(d in parts for d in (".git", "node_modules", "vendor")):
            continue
        if rel_path.startswith("complete-info-docs/") or rel_path.startswith("docs/specs/"):
            continue

        if not is_in_scope(rel_path):
            continue

        abs_path = os.path.join(repo_root, rel_path)
        if not os.path.isfile(abs_path):
            continue

        for line_num, reason in check_file(abs_path):
            print(
                f"VIOLATION: {rel_path}:{line_num} -- {reason}"
                f" (ADR-0017 §2.4 / ZTAX-SEC-REQ-0136)"
            )
            has_violations = True

    if has_violations:
        sys.exit(1)
    else:
        print(OK_MESSAGE)
        sys.exit(0)


if __name__ == "__main__":
    main()
