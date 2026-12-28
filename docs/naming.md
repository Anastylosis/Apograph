# How files are named

Apograph names each file from its scene's metadata, under
`layout.dest_root`. The `layout` section of the config sets the rules, and
`apograph plan` shows what they produce without changing anything:

```sh
apograph plan --performer "Example Performer" --studio "Example Studio" -o plan.tsv
```

`--side` picks which library's server to read: `destination` (the
default) replans files already in the curated library, and `source` plans
the files still in the catch-all library. Studios include their
sub-studios at any depth.

## Templates

A scene with a studio and a title is named by a template:
- `dated` for scenes with a date;
- `undated` for scenes without one.

```yaml
layout:
  dated: "{studio_path}/{year}/{date} - <{performers} - >{title}"
  undated: "{studio_path}/_undated/<{performers} - >{title}"
```

- `/` separates folders. The last part is the file name, without its
  extension.
- `{token}` is a value from the metadata.
- `<...>` is left out whole when any token inside it is empty. Above, a
  scene with no performers to name becomes `2021-05-06 - Title`, not
  `2021-05-06 -  - Title`.
- A folder that comes out empty is left out.

| Token | Value |
|---|---|
| `studio_path` | `Brand/Sub-studio` for a studio under a brand, otherwise the studio |
| `studio` | the scene's own studio |
| `brand` | the brand the studio is under, or the studio itself if it is a brand; empty otherwise |
| `parent` | the studio's parent on the server |
| `date`, `year`, `month`, `day` | `2021-05-06`, `2021`, `05`, `06` |
| `performers` | the performers named, as below |
| `title` | the title |
| `code` | the studio code, if it looks like a real code (below) |

Every value is cleaned for the file system (below). The defaults give:

```
videos/<Studio>/<Year>/<YYYY-MM-DD> - <Performers> - <Title> [<code>].<ext>
videos/<Brand>/<Sub-studio>/<Year>/...
videos/<Studio>/_undated/<Performers> - <Title>.<ext>
```

Another example:

```yaml
layout:
  dated: "{studio_path}/{year}/{month}/<[{code}] >{title}"
```

`apograph config check` reports a template with an unknown token, an
unclosed bracket, or a character a file name cannot hold.

## What the templates don't control

These parts keep names safe and unique, so they apply under any template.

**The code.** A code goes into the name only if it is at most
`code_max_len` characters long (16 by default), contains a digit, and
consists only of letters, digits, `.`, `_` and `-`. This rejects title
slugs. When the template has no `{code}`, the code is added at the end as
` [code]`.

**The end of the name.** After the template's text come, in this order:
1. ` (file 2)` for a scene's second file onwards;
2. ` [720p]` when copies with the same name differ in resolution;
3. ` [code]`;
4. ` (2)`, ` (3)`, ... for copies that would still collide;
5. the extension, in lower case.

The template's text is trimmed to fit `max_name_bytes` (180 by default);
this ending never is.

**Performers.** At most `max_performers` (3) are named, then `+N` for the
rest: women first, then everyone else, then men, alphabetically within
each group. Genders in `exclude_genders` (`MALE` by default) are never
named. A performer named like the studio, or like the start of its name
(a performer on a studio called after them plus "TV"), is left out: the
folder already says it.

**Brands.** Only studios listed in `brands` nest their sub-studios.
Another studio is its own top folder, even when the server gives it a
parent. `brand_studios` lists sub-studios a brand always claims, whatever
the server says. A sub-studio can belong to only one brand.

A brand matches its studio whatever the case and punctuation: `Example
Brand` in `brands` matches a studio the server calls `EXAMPLE BRAND`. The
folder is spelled as the server spells the studio, except when the brand
claims a studio through `brand_studios`, which gives the brand's own
spelling. A folder already on disk keeps its spelling either way
([below](#collisions)).

**Cleaning.** Names have to work over SMB, so Windows rules
apply:
- `:` becomes ` - `, and `/` and `\` become `-`;
- `"` becomes `'`;
- `< > | ? *` and control characters are removed;
- whitespace runs become one space, and leading or trailing spaces and
  trailing dots are removed;
- names are Unicode NFC;
- `CON`, `NUL`, `COM1` and the other reserved names get a `_` prefix.

## Files that can't be named

A scene missing its studio or its title goes to:

```
<Studio, or the fallback folder>/_unidentified/<source folders>/<original name>
```

A title or studio that cleans down to nothing counts as missing. A date that
isn't `YYYY-MM-DD` counts as no date, so the `undated` template is used.
- **Source folders** keep the file's folders from the source library, so
  you can still tell where it came from. A first folder named like the
  top folder is dropped.
- **The fallback** is `--fallback`, or else the first performer selected,
  or the first studio when no performer is.
- **Files already in the library** under `_unidentified` stay where they
  are, so a replan never nests `_unidentified` inside itself.

## Copies of one scene

This is about files within one library. For a scene that both libraries have,
see [duplicates.md](duplicates.md).

When files of several scenes carry the same stash-box scene (the
`duplicates_box` endpoint), the box's duration settles which are real:
- a copy more than `duration_tolerance` seconds off goes to `_unidentified`
  (note `dup-duration`), as long as another copy matches;
- oshashes in `keep_duplicates` are always kept.

`duplicates_box` must also be listed in `identify.stash_boxes`, with its
API key. Leave it empty to skip the check.

## Collisions

Names are compared without regard to case, since SMB clients compare them
that way.
- `[<height>p]` is added only when the colliding copies differ in
  resolution, and none of them already holds the plain name.
- `(2)`, `(3)`, ... come next. Files keep a name they already have; the
  rest are ordered by oshash, so a replan numbers them the same way.
- Numbers count only the files planned. Once a twin is gone, or left out by
  `ignore`, a replan gives its name to the next file: ` (2)` becomes the
  plain name, ` (3)` becomes ` (2)`.
- Two spellings of one folder that differ only in case are one folder, as
  over SMB. A folder already on the destination's disk keeps its spelling,
  so a studio the server now spells in capitals moves nothing; `replan`'s dry
  run looks at the disk too, and lists only the moves its commit makes. For a
  folder not there yet, the spelling of the scene with the lowest id wins.

If two files would still get the same name, the plan stops and lists them.

## The plan

`apograph plan` writes a TSV with one row per file, sorted by destination:

```
scene_id  src  dst  note  size  oshash  stashdb_id
```

Here `src` and `dst` are host paths, mapped through the side's `paths`.
The `note` column says why a file got its name:
- `code`;
- `undated`;
- `collision` (a resolution was added);
- `numbered`;
- `unidentified:<reason>`.

The oshash and stash-box id columns make the plan a manifest too: with it,
metadata can be attached again to files even if a server's database is lost.
