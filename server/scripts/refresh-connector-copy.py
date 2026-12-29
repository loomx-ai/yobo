"""Generate desktop connector copy from the pinned catalog and public OOMOL data."""

import argparse
import gzip
import json
import re
import subprocess
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from zipfile import ZipFile

import ctranslate2
import sentencepiece


ROOT = Path(__file__).resolve().parents[2]
CATALOG = ROOT / "server/internal/connectors/catalog"
CONNECTOR_COPY = ROOT / "server/assets/connector_copy.json.gz"
LABELS = ROOT / "apps/shared/locales/connector-tool-labels.json"
DETAILS = ROOT / "apps/shared/locales/connector-detail-labels.json"
PUBLIC = "https://connector.oomol.com/public/v1/apps"
HAN = re.compile(r"[\u3400-\u9fff]")
DETAILED = {
    "apify", "dingtalk_bot", "dingtalk_mcp", "feishu", "github", "gmail", "googlecalendar",
    "googledocs", "googledrive", "googlesheets", "linear", "netease_mail", "notion", "slack", "youtube",
}
COPY_RULES = json.loads((CATALOG / "locales/connector-copy-rules.json").read_text(encoding="utf-8"))
FALLBACK = COPY_RULES["fallback"]
DOKPLOY_ROUTE = re.compile(r"via (GET|POST) (/[^\s]+)\.(?:\s|$)")
PARENTHETICAL = re.compile(r"[ \t]*(?:\([^()]*\)|\uff08[^\uff08\uff09]*\uff09)")
SENTENCE_END = re.compile(r"(?<=[.!?])\s+(?=[A-Z])")
ENGLISH_RUN = re.compile(r"(?:[a-zA-Z]+[ \t]+){3,}[a-zA-Z]+")
PROSE_WORD = re.compile(r"\b(?:this|these|will|must|should|can|when|without|retrieve|available|supported|with|used|attempting|by)\b", re.IGNORECASE)
LITERAL = re.compile(
    r"`[^`\n]+`|https?://(?:<[^>\s]+>)?[^\s`<>,)\]]*[a-zA-Z0-9/#=]|"
    r"\b(?:[a-zA-Z][a-zA-Z0-9]+_[a-zA-Z0-9_]+|X-[a-zA-Z0-9-]+|Ocp-[a-zA-Z0-9-]+|[a-z]{2}-[a-z]+-\d+)\b|"
    r"(?<!\w)/v\d+\b|\b(?:[a-zA-Z0-9-]+\.)+[a-z]{2,}(?=[\s,;:!?./]|$)"
)
OPTION = re.compile(
    LITERAL.pattern + r"|\b(?:us\d*|eu|ca|uk|au|ap|cn|jp|de|apac|emea|in(?= for)|com(?= for)|"
    r"paper|sandbox|production|staging|global|china|test|live|prod|uat|master|japan|australia)\b"
)


def public_data(locale, service=""):
    path = f"/{service}" if service else ""
    url = f"{PUBLIC}{path}?locale={locale}"
    result = json.loads(subprocess.check_output(
        ["curl", "-fsSL", "--retry", "2", "--max-time", "30", url], encoding="utf-8",
    ))
    if not result["success"] or service and result["data"]["service"] != service:
        raise ValueError(f"Missing OOMOL data for {locale}/{service}")
    return result["data"]


def chinese_detail(service, cache):
    path = cache / (service + ".json") if cache else None
    if path and path.exists():
        detail = json.loads(path.read_text(encoding="utf-8"))
        if detail["service"] != service:
            raise ValueError(f"Invalid cached service: {service}")
        return detail
    detail = public_data("zh-CN", service)
    if path:
        path.write_text(json.dumps(detail, ensure_ascii=False), encoding="utf-8")
    return detail


def convert(texts, transform):
    return json.loads(subprocess.run(
        ["uconv", "-x", transform], input=json.dumps(texts, ensure_ascii=False),
        capture_output=True, encoding="utf-8", check=True,
    ).stdout)


def translate(texts, model):
    tokenizer = sentencepiece.SentencePieceProcessor(model_file=str(model / "sentencepiece.model"))
    translator = ctranslate2.Translator(str(model / "model"), device="cpu", compute_type="int8", intra_threads=8)
    output = {}
    for offset in range(0, len(texts), 256):
        batch = texts[offset:offset + 256]
        tokens = tokenizer.encode(batch, out_type=str)
        results = translator.translate_batch(tokens, beam_size=2, max_batch_size=64, max_decoding_length=160)
        values = [" ".join(tokenizer.decode(r.hypotheses[0]).replace("\u2581", " ").split()) for r in results]
        output.update(zip(batch, values, strict=True))
        if offset % 4096 == 0:
            print(f"Localized {min(offset + len(batch), len(texts))}/{len(texts)} phrases", flush=True)
    output.update(zip(output, convert(list(output.values()), "Hant-Hans"), strict=True))
    return output


def english_name(action):
    value = re.sub(r"([a-z\d])([A-Z])", r"\1 \2", action)
    return re.sub(r"[_.-]+", " ", value).strip().capitalize()


def clean_label(value):
    while PARENTHETICAL.search(value):
        value = PARENTHETICAL.sub("", value)
    return value.translate(str.maketrans("", "", "`()\uff08\uff09")).strip().rstrip(COPY_RULES["labelTrailingPunctuation"])


def caption(description):
    chunks = re.split(COPY_RULES["captionSeparator"], clean_label(description), maxsplit=1)
    # A leading condition or usage note does not describe the action.
    if chunks[0].startswith(tuple(COPY_RULES["captionQualifiers"])):
        return ""
    return chunks[0].strip()


def dokploy_copy(name, source):
    resource, operation = name.split("-", 1)
    match = DOKPLOY_ROUTE.search(source + " ")
    if not match:
        raise ValueError(f"Unrecognized Dokploy endpoint description: {name}")
    method, path = match.groups()
    text = COPY_RULES["dokployDescriptions"][method].format(path=path)
    if "Warning:" in source:
        text += COPY_RULES["dokployDescriptions"]["warning"]
    return text, resource, operation


def polish(text):
    for original, replacement in COPY_RULES["proseTerms"].items():
        text = re.sub(r"(?<![a-zA-Z0-9_])" + re.escape(original) + r"(?![a-zA-Z0-9_])", replacement, text)
    return text


def protect(sentence, options):
    literals = []

    def slot(match):
        literals.append(match.group())
        return f"[URL{len(literals) - 1}]"

    return (OPTION if options else LITERAL).sub(slot, sentence), literals


def restore(text, literals):
    absent = []
    for i, value in enumerate(literals):
        token = re.compile(rf"[\[\uff3b]?\s*\bURL\s*{i}\b\s*[\]\uff3d]?", re.IGNORECASE)
        text, count = token.subn(lambda _: value, text)
        if not count:
            absent.append(value)
    if absent:
        text += COPY_RULES["preservedCredentialLiterals"].format(values=" / ".join(absent))
    return re.sub(r"(?:[ \t]+URL){2,}\b", " URL", text)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--model", type=Path, required=True, help="Extracted Argos Translate en-zh 1.9 model")
    parser.add_argument("--cache", type=Path, help="Optional directory to resume public zh-CN detail downloads")
    args = parser.parse_args()
    if args.cache:
        args.cache.mkdir(parents=True, exist_ok=True)

    with ZipFile(CATALOG / "connector_catalog.zip") as bundle:
        catalog = json.loads(bundle.read("catalog.json"))
        ids = sorted(app["id"] for app in catalog["apps"])
        actions = {app: json.loads(bundle.read(f"actions/{app}.json")) for app in ids}

    with ThreadPoolExecutor(max_workers=5) as pool:
        en_future = pool.submit(public_data, "en")
        cn = {a["service"]: a for a in public_data("zh-CN")}
        detailed_en = {app: pool.submit(public_data, "en", app) for app in DETAILED & cn.keys() & actions.keys()}
        known = sorted(cn.keys() & actions.keys())
        detail_cn = dict(zip(known, pool.map(lambda app: chinese_detail(app, args.cache), known), strict=True))
        en = {a["service"]: a for a in en_future.result()}
    print(f"Matched {len(known)}/{len(ids)} services to the public directory", flush=True)

    copy = {}
    missing = {}
    names = {}
    dokploy = {}
    for app, tools in actions.items():
        default_en, default_cn = FALLBACK.get(app, ("", ""))
        overview = {}
        if app in detailed_en:
            for locale, detail in (("en", detailed_en[app].result()), ("zh-CN", detail_cn[app])):
                if text := (detail.get("content") or {}).get("overview"):
                    overview[locale] = text
        record = {
            "description": {"en": en.get(app, {}).get("description") or default_en,
                            "zh-CN": polish(cn.get(app, {}).get("description") or default_cn)},
            "overview": overview,
            "tools": {},
        }
        copy[app] = record
        official = {tool["id"]: tool.get("description", "") for tool in detail_cn.get(app, {}).get("actions", [])}
        for id, tool in tools.items():
            _, public_id = id.split(".", 1)
            name = public_id.split(".", 1)[1]
            names[id] = english_name(name)
            source = tool["description"]
            zh = polish(official.get(public_id, ""))
            if not HAN.search(zh):
                zh = polish(source) if HAN.search(source) else ""
            if not zh and app == "dokploy":
                zh, resource, operation = dokploy_copy(name, source)
                dokploy[id] = (resource, operation)
            if not zh:
                missing[id] = source
            record["tools"][id] = {"zh-CN": zh}

    dokploy_parts = {english_name(part) for parts in dokploy.values() for part in parts}
    credentials = [entry for s in catalog["setups"].values() for m in s["methods"] for entry in (m, *m.get("fields", []))]
    credential_labels = {entry["label"] for entry in credentials if entry.get("label")}
    credential_notes = {entry["description"] for entry in credentials if entry.get("description")}
    label_overrides = COPY_RULES["credentialLabels"]
    note_overrides = COPY_RULES["credentialNotes"]
    note_sentences = {s: SENTENCE_END.split(s) for s in credential_notes - note_overrides.keys()}
    option_notes = {entry.get("description") for entry in credentials
                    if re.search("environment|region|mode|protocol|version", entry.get("id", ""), re.IGNORECASE)}
    option_sentences = {s for note, parts in note_sentences.items() if note in option_notes for s in parts}
    protected = {s: protect(s, s in option_sentences) for parts in note_sentences.values() for s in parts}
    auth_phrases = (credential_labels - label_overrides.keys()) | {p for p, _ in protected.values()}
    translated = translate(sorted(set(names.values()) | set(missing.values()) | dokploy_parts | auth_phrases), args.model)
    for id, source in missing.items():
        app = id.split(".", 2)[1]
        zh = polish(translated[source])
        if not HAN.search(zh):
            raise ValueError(f"Missing Chinese tool description: {id}")
        copy[app]["tools"][id]["zh-CN"] = zh

    labels = {}
    alternate = {}
    for id, source in sorted(names.items()):
        _, app, _ = id.split(".", 2)
        description = copy[app]["tools"][id]["zh-CN"]
        label = clean_label(translated[source])
        list_prefix = COPY_RULES["listPrefix"]
        if source.startswith("List ") and label.startswith(list_prefix["before"]):
            label = list_prefix["after"] + label.removeprefix(list_prefix["before"])
        alternate[id] = label
        if id in dokploy:
            resource, operation = dokploy[id]
            resource_label = COPY_RULES["dokployResources"].get(resource, translated[english_name(resource)])
            operation_label = COPY_RULES["dokployOperations"].get(operation, translated[english_name(operation)])
            if not HAN.search(operation_label):
                operation_label = COPY_RULES["dokployDescriptions"]["operation"].format(operation=operation_label)
            label = clean_label(f"{resource_label} · {operation_label}")
        elif id not in missing:
            short = caption(description)
            if 4 <= len(short) <= 36 and HAN.search(short) and not short.endswith(":"):
                label = short
        if not HAN.search(label):
            label = clean_label(re.split(COPY_RULES["descriptionSeparator"], description, maxsplit=1)[0])
        if not HAN.search(label):
            raise ValueError(f"Missing Chinese tool name: {id}")
        labels[id] = [label]

    # If the public descriptions share the same opening phrase, prefer distinct action names.
    for app_actions in actions.values():
        groups = {}
        for id in app_actions:
            groups.setdefault(labels[id][0], []).append(id)
        for ids in groups.values():
            alternatives = [alternate[id] for id in ids]
            if len(ids) > 1 and len(set(alternatives)) == len(ids) and all(map(HAN.search, alternatives)):
                for id, label in zip(ids, alternatives, strict=True):
                    if id not in dokploy:
                        labels[id][0] = label

    local_names = {}
    for app in catalog["apps"]:
        id, original = app["id"], app["name"]
        name = COPY_RULES["appNames"].get(id, cn.get(id, {}).get("displayName") or original)
        local_names[id] = {"en": original, "zh-CN": name}
    field_labels = {}
    for source in sorted(credential_labels):
        value = label_overrides.get(source) or polish(translated[source])
        if not HAN.search(value):
            value = COPY_RULES["technicalCredential"].format(label=source)
        field_labels[source] = {"zh-CN": value}
    field_notes = {}
    for source in sorted(credential_notes):
        value = note_overrides.get(source) or "".join(
            restore(polish(translated[p]), literals).rstrip(" .!?\u3002\uff01\uff1f") + "\u3002"
            for p, literals in (protected[s] for s in note_sentences[source])
        )
        if not HAN.search(value):
            raise ValueError(f"Missing credential note: {source}")
        field_notes[source] = {"zh-CN": value}
    for item in copy.values():
        if item["overview"].get("zh-CN"):
            item["overview"]["zh-CN"] = polish(item["overview"]["zh-CN"])
    localized = [text for item in copy.values()
                 for text in (item["description"], item["overview"], *item["tools"].values())
                 if text.get("zh-CN")]
    localized.extend([*field_labels.values(), *field_notes.values()])
    for text in localized:
        if not HAN.search(text["zh-CN"]):
            raise ValueError(f"Missing Chinese copy: {text}")
    leftovers = {
        s: phrase for s in (t["zh-CN"] for t in localized)
        for phrase in ENGLISH_RUN.findall(s)
        if (len(phrase.split()) >= 7 or PROSE_WORD.search(phrase)) and phrase not in COPY_RULES["officialTerms"]
    }
    if leftovers:
        raise ValueError(f"Untranslated English prose: {json.dumps(leftovers, ensure_ascii=False)}")
    localized.extend(local_names.values())
    traditional = convert([t["zh-CN"] for t in localized] + [v[0] for v in labels.values()], "Hans-Hant")
    for text, value in zip(localized, traditional[:len(localized)], strict=True):
        text["zh-TW"] = value
    for values, value in zip(labels.values(), traditional[len(localized):], strict=True):
        values.append(value)
    if not all(HAN.search(item["description"]["zh-CN"]) for item in copy.values()):
        raise ValueError("Missing a Chinese connector summary")
    # Keep lines short enough for the pre-push scanner to read the decompressed catalog.
    CONNECTOR_COPY.write_bytes(gzip.compress(
        (json.dumps(copy, ensure_ascii=False, indent=1, separators=(",", ":")) + "\n").encode(), mtime=0,
    ))
    rows = (f"  {json.dumps(name)}: {json.dumps(values, ensure_ascii=False)}" for name, values in labels.items())
    LABELS.write_text("{\n" + ",\n".join(rows) + "\n}\n", encoding="utf-8")
    DETAILS.write_text(json.dumps({"names": local_names, "labels": field_labels, "notes": field_notes},
                                  ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print(f"Refreshed {len(copy)} connectors, {sum(map(len, actions.values()))} tool descriptions "
          f"({len(missing) + len(dokploy)} localized from pinned metadata), {len(labels)} tool names, "
          f"{len(field_labels)} credential labels and {len(field_notes)} credential notes")


if __name__ == "__main__":
    main()
