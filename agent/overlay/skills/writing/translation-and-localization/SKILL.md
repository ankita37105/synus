---
name: translation-and-localization
description: "Translate and localize documents, app strings (JSON/PO/XLIFF) and sites with a glossary and QA checks. Use when content must read natively in another language."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [translation, localization, i18n, l10n, gettext, json, xliff, glossary]
    related_skills: [long-form-article-writer, technical-documentation, fullstack-webapp]
---

# Translation and localization

Use when the user wants text, documents, app UI strings or a website in another language, or wants an existing translation reviewed. Localization adapts meaning, tone, formats and examples; it is not word-for-word replacement.

## 1. Inputs to ask for
- Source and target languages with locale (pt-BR vs pt-PT, es-MX vs es-ES, zh-Hans vs zh-Hant).
- Files or text, and the return format (same as the source unless told otherwise).
- Audience and register (formal vous/Sie/usted or informal), brand voice.
- Terms that must stay untranslated (product names, code, legal entity names) and any existing glossary or past translations.
- Purpose: publication, legal/medical use, or just understanding. This sets the review bar.

## 2. Set up
```bash
SLUG=<slug>; P=~/synus/projects/$SLUG; mkdir -p $P/src $P/out ~/synus/outputs/$SLUG; cd $P && git init -q
cp <source files> src/
```
Create `glossary.csv` with header `source,target,note` (one row per fixed term; target equal to source means do not translate). Write `style.md`: register, quotation marks, number/date/currency formats, units, gender-inclusive conventions for the locale.

## 3. Translate only what should be translated
- App JSON (i18next, vue-i18n, etc.): translate values, never keys. Keep placeholders exactly: `{name}`, `{{count}}`, `%s`, `%1$d`, `${x}`, `<b>...</b>`, `\n`. In ICU messages (`{count, plural, one {...} other {...}}`) translate only the inner text and add the plural categories the target language needs.
- gettext: `sudo apt install gettext` if missing. Fill `msgstr`, keep `msgid`; for `msgid_plural` provide as many `msgstr[n]` as the target's `Plural-Forms` header requires. Validate with `msgfmt -c -o /dev/null out/de.po`.
- XLIFF, HTML, Markdown, other formats: `uv tool install translate-toolkit` gives converters (`json2po`/`po2json`, `po2xliff`/`xliff2po`, `html2po`/`po2html`, `md2po`/`po2md`), so you can work in one PO format and convert back.
- DOCX: `pandoc in.docx -t markdown -o src/in.md`, translate, then `pandoc out/in.md --reference-doc=in.docx -o out/in.docx` to keep the styles.
- Never translate code, CLI commands, config keys, variable names or URLs (localize URL paths only if the site already has localized routes). Translate image alt text and page titles/meta descriptions.

## 4. Procedure
1. Read the whole source first; list ambiguous terms and add decisions to the glossary.
2. Translate in coherent chunks (one screen, one section) and apply the glossary every time.
3. Localize formats and content: dates, decimal and thousands separators, currency placement, units, address/phone formats, idioms and examples that do not travel. Check formats with Babel:
   ```bash
   uv run --with babel python3 -c "import datetime;from babel.dates import format_date;from babel.numbers import format_currency;print(format_date(datetime.date(2026,11,11),locale='de_DE'),format_currency(1234.5,'EUR',locale='de_DE'))"
   ```
4. UI strings: keep length close to the source (German and Finnish run ~30% longer); flag strings that may overflow buttons.
5. Log low-confidence segments in `review.md` with the reason (ambiguity, missing context, cultural risk).

## 5. QA before delivering
```bash
C=$(find ~ -path '*translation-and-localization/scripts/l10n_check.py' 2>/dev/null | head -1)
python3 "$C" src/en.json out/de.json --glossary glossary.csv
python3 "$C" src/messages.pot out/de.po
python3 -m json.tool out/de.json > /dev/null && echo json ok
```
The checker reports missing/extra keys, placeholder and HTML tag mismatches, empty or untranslated values, and unused glossary terms; exit code 1 on errors. Then render the result (open the page, run the app with the new locale, screenshot key screens) and skim. Optional: back-translate 5-10 random segments and compare meaning.

## Quality bar (definition of done)
- Same structure as the source: all keys present, none extra, files parse.
- All placeholders, tags and escapes preserved; plural forms correct for the target.
- Glossary applied consistently; do-not-translate terms untouched.
- Reads naturally to a native speaker of the target locale; formats localized; one consistent register.
- `review.md` lists every uncertain segment. Deliverables copied to `~/synus/outputs/<slug>/`.

## Pitfalls
- Translating JSON keys, placeholder names or ICU keywords.
- Mixing formal and informal address in one product.
- Literal idioms, false friends, wrong locale variant.
- Encoding damage: write UTF-8 and keep the source's BOM/no-BOM and line endings.
- Right-to-left languages (ar, he, fa): set `dir="rtl"`, check punctuation and embedded LTR runs.

## Safety
- Legal, medical, immigration, financial and safety-critical text: deliver as a draft, state it is not a certified or sworn translation and not professional advice, and recommend a qualified human translator before use.
- Do not send confidential documents to third-party or paid translation APIs without asking. Free offline machine translation if bulk MT is wanted: Argos Translate (`uv tool install argostranslate`); always review its output.
- Do not publish translated pages or push to a live site or translation platform without asking. If a CMS/TMS login is needed, use the vault entry by label; never print secrets.
