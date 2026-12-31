# TonkaGoPIM

Product data for [TonkaGo](https://github.com/TonkaGo/TonkaGoCore): import objects of
any class from CSV, Excel and JSON files. You assign the columns, check every row and
then import.

The bundle has no tables of its own. It writes normal data objects, and removing it
leaves them as they are.

## Install

Needs Core 2026.12.0 or later.

In a project that started from the [Skeleton](https://github.com/TonkaGo/skeleton):

```bash
tonkago require pim
bash scripts/update.sh
```

The [project tool](https://github.com/TonkaGo/TonkaGoCore/blob/main/docs/project-tool.md) adds the matching version, registers the bundle and prepares
its database.

Without this tool, register `pim.Bundle()` from
`github.com/TonkaGo/TonkaGoPIM` with `tonkago.WithBundle` and run `tonkago translations install`.

Then give a role the right `pim.manage` under **Roles & rights**. The role also needs
the rights to create, save and publish objects in the folders it imports into.

The pages are under **Structure > Product import** and **Structure > Product variants**.

## Import a file

1. Choose the class and drop the file into the field, or select it. The first row holds
   the column names. A wrong type or a file above the limit is refused at once.
2. Assign the columns. Columns named like a field are assigned already, for a
   translated field also with the language: `title.de` or `Title de`.
3. Choose how existing objects are recognised: by folder and key, by ID or by the
   value of a field, for example the article number.
4. Choose **Check rows**. The check applies all rules and changes nothing. It shows for
   each row whether an object is new, changed or unchanged, and what is wrong.
5. Choose **Import**. Only the new and changed rows without a problem are imported.

Each row is checked again when it is imported and either imported completely or not at
all. If you cancel, the rows imported so far stay. Start the same file again: finished
rows are then unchanged.

## Create variants

Variants are objects below a product of the same class. They store only what differs
and inherit everything else, for example the description and the images.

1. Turn on **Allow object inheritance** in the class. The class needs at least one
   select field that is not translated, for example for size or colour.
2. Choose the product under **Structure > Product variants**.
3. Choose up to three fields and their values. The table shows every combination and
   which variants exist already. One request can hold up to 200 variants.
4. Publish the product before you publish its variants.
5. Change keys, prices and other values in the table and save. All rows are checked
   first; with a problem in one row nothing is saved.

New variants are drafts unless you publish them. The page never deletes a variant.
Creating and publishing need the same rights as in the object editor. Locked and
translated fields are changed in the object editor.

## Files

| Format | Notes |
|---|---|
| CSV | separated by comma, semicolon, tab or \|; UTF-8, UTF-16 or Windows-1252 |
| Excel | `.xlsx` and `.xlsm`, one visible sheet; formulas count with their stored result, macros are ignored |
| JSON | a list of objects, or an object with one such list; `{"title": {"de": "…"}}` becomes one column per language |

A file has at most 16 MB, 5000 rows and 200 columns, an Excel file at most 500 sheets.

## Columns

| Column | Content |
|---|---|
| **Key** | last part of the path. Without it, a new object takes the value that identifies it |
| **Folder** | path of the parent. It must exist, so import parents first |
| **Object ID** | only used when objects are recognised by ID |
| **Publish** | yes or no, replaces the option for this row. No does not take an object offline |
| a field | value of the field, one column per language for translated fields |

| Field | Written as |
|---|---|
| number | `1249.5`; in CSV also with thousands separators and, as chosen, a decimal comma |
| yes or no | `yes`, `no`, `1`, `0`, `true`, `false`, `x`, or the words in German, French, Italian and Spanish |
| date, time | `2026-12-24`, `24.12.2026`, `2026-12-24 18:30`, `18:30`, or an Excel date |
| file, related object | path or ID |
| several values | separated by \| |
| quantity | `1.5 kg` |
| period, field collection | JSON as in the API |

Empty cells change nothing, so an import cannot clear a field. Password fields cannot
be imported, locked fields cannot be changed.

## Output channels

A channel describes what one output needs, for example a web shop or a printed
catalog: a class, the fields to export, the fields that must be filled and the
languages. Open a channel to see how complete the published objects are per
language and what is missing.

- Only published objects count, and only those that the user may view. Variants include the published values of their product.
- The CSV file has a column `field.language` for each translated field, so the import can read it again. The columns `id`, `key` and `parent` identify the object. Texts that a spreadsheet would run as a formula get an apostrophe, which the import removes. Other programs can use the JSON file, it contains the texts unchanged.
- Files and related objects are exported by path. An object that the user may not view stays an ID.
- One file holds at most 64 MB. There is no public address: a download needs a Studio login with the right **Manage PIM**.

A channel is a setting of this bundle. Deleting it changes no object. Channels are removed together with their class.

## Development

```bash
go test ./...
```

License: [LICENSE](LICENSE). Excel dates are converted with
[excelize](https://github.com/xuri/excelize) (BSD-3-Clause).
