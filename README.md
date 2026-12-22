# TonkaGoPIM

Product data for [TonkaGo](https://github.com/TonkaGo/TonkaGoCore): import objects of
any class from CSV, Excel and JSON files. You assign the columns, check every row and
then import.

The bundle has no tables of its own. It writes normal data objects, and removing it
leaves them as they are.

## Install

Needs TonkaGoCore v0.2.0-beta.15 or later.

1. Register the bundle in `cmd/tonkago/main.go` and rebuild the application:

   ```go
   import pim "github.com/TonkaGo/TonkaGoPIM"

   tonkago.Run(os.Args[1:], os.Stdout,
   	tonkago.WithBundle(pim.Bundle()),
   )
   ```

2. Run `tonkago translations install`.
3. Give a role the right `pim.manage` under **Roles & rights**. The role also needs
   the rights to create, save and publish objects in the folders it imports into.

The page is under **Extensions > PIM**.

## Import a file

1. Choose the class and the file. The first row holds the column names.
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

## Files

| Format | Notes |
|---|---|
| CSV | separated by comma, semicolon, tab or \|; UTF-8, UTF-16 or Windows-1252 |
| Excel | `.xlsx` and `.xlsm`, one visible sheet; formulas count with their stored result, macros are ignored |
| JSON | a list of objects, or an object with one such list; `{"title": {"de": "…"}}` becomes one column per language |

A file has at most 16 MB, 5000 rows and 200 columns.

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

## Development

```bash
go test ./...
```

License: [LICENSE](LICENSE). Excel files are read with
[excelize](https://github.com/xuri/excelize) (BSD-3-Clause).
