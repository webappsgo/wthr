# Translating

wthr ships in several languages. Translators can improve an existing supported
language by editing its JSON file. Adding a language also requires a registry
entry, enabled-language default, and documentation update.

`src/common/i18n/locales/en.json` is the single source. Translators never edit
it; they translate it.

## Supported languages

| Code | Language | Direction |
|------|----------|-----------|
| `en` | English | ltr |
| `es` | Spanish | ltr |
| `fr` | French | ltr |
| `de` | German | ltr |
| `it` | Italian | ltr |
| `ar` | Arabic | rtl |
| `zh` | Chinese | ltr |
| `ja` | Japanese | ltr |

The first six are the required minimum. Chinese and Japanese are extra languages
the project chose to keep. The count above always equals the number of files in
`src/common/i18n/locales/`.

## Who translates

Every new string is translated for all supported languages before it ships.
Human translators can correct an existing language at any time by opening a
pull request with that locale file `{lang}.json`. Human corrections are
preserved in later translation updates. To add a language, add its locale file,
registry entry, enabled-language default, and this page's language table in one
change; the build checks that the registry and locale files agree.

## File format

- UTF-8 JSON, same keys and key order as `en.json`, 2-space indent
- No trailing commas, no comments
- Keys are never translated or renamed; only values are
- The `meta` block holds `language`, `name`, `native_name`, `direction` (`ltr` or
  `rtl`), `version`, and optionally `translators`

## Placeholders

`{count}`, `{total}`, `{name}` and every other `{name}` stays exactly as in
English (same name, same braces); only its position in the sentence may move.
A value with a missing or renamed placeholder fails the build.

## Plurals

Provide every CLDR plural category the language needs (`zero`, `one`, `two`,
`few`, `many`, `other`). `other` is always required. A missing or extra category
fails the build.

| Language | Categories |
|----------|------------|
| English, Spanish, French, German | `one`, `other` |
| Italian | `one`, `many`, `other` |
| Arabic | `zero`, `one`, `two`, `few`, `many`, `other` |
| Chinese, Japanese | `other` |

## Style

- Each value is a complete phrase; never rely on joining fragments
- One consistent register per language (formal "you": `Sie`, `usted`, `vous`, `Lei`)
- Short and neutral, matching the English tone; no slang or idioms
- Follow the language's own typography (French non-breaking space before `: ; ! ?`)
- Numbers and currency use `golang.org/x/text` locale formatting, not translation
  strings. Dates and times use each locale's `format.date`, `format.time`, and
  `format.datetime` Go reference-time layouts; optional `format.am`, `format.pm`,
  and `format.digits` values localize day periods and numerals.
- Duration and size unit names use the `plurals.duration.*` and `plurals.size.*`
  messages. Each message needs every CLDR plural category required by its language.

## What stays untranslated

Product and brand names, protocol and technology names (API, Tor, `.onion`, I2P,
JSON, token), code, file names, config keys, URLs and literal values users type
(`dark`, `auto`, `metric`, `imperial`).

## Glossary

| English | Use the same term every time |
|---------|------------------------------|
| forecast | the multi-day outlook |
| alert | a severe weather warning |
| passkey | WebAuthn credential |
| token | API token (left untranslated) |
| saved location | a place a signed-in user stored |

## Layout check

Translations are often up to 40% longer than English. Open the app in the
language at 320, 768 and 1280 px and confirm nothing is clipped or overflowing.
Right-to-left languages are also checked mirrored.

## Adding a language

1. Copy `src/common/i18n/locales/en.json` to `src/common/i18n/locales/{lang}.json`
2. Translate every value and fill the `meta` block
3. Add the language to the registry and to `i18n.available_languages`
4. Add the row to the table above and update the language list in `README.md`
5. Run `make test` (`TestKeyConsistency` and `TestLocalesFS` check every language against `en.json`)

## Review

A maintainer checks that tests pass, placeholders and plurals are intact, the
glossary is respected, the layout check was done, and the README count and the
credits below are updated. Native-speaker review is welcome but not required to
merge.

## Credits

Translator credits are maintained in each locale file's `meta.translators`
field, using the contributor's chosen name or handle.
