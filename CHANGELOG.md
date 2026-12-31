## 2026.12.2-beta

- **Variants**: messages appear as a popup of the Studio.

## 2026.12.1

- **Import**: drop the file or select it. Name and size are shown, a wrong type or a file above the limit is refused at once. The server checks both as before.
- The selects of the import and the output channels use the component of the Studio.

## 2026.12.0

First stable version, together with Core and Studio 2026.12.0, which it needs.

- [Versions](https://github.com/TonkaGo/TonkaGoCore/blob/main/docs/versions.md) now name the year and the month of a release. In `go.mod` this version is `v1.202612.0`.

## v1.0.0-rc.2

- Built and tested with Core v1.0.0-rc.9 and Studio v1.0.0-rc.2.
- The manifest declares the lowest core and studio version the bundle needs (`min_core`, `min_studio`); the core warns when the installed version is older.

## v1.0.0-rc.1

Release candidate for 1.0, built and tested with Core v1.0.0-rc.1. No changes to the behaviour since the previous version.

## v0.3.0-beta.1

Built and tested with Core v0.3.0-beta.1. Core, Skeleton and all bundles share this version number. No changes to the behaviour since the previous version.

## v0.2.0-beta.7

The pages use the slim tab bar of the Studio editors. Tab names appear on hover, and every tab has its own link. Needs the Studio of Skeleton v0.2.0-beta.30 or later.

## v0.2.0-beta.6

- Skip decompression when a required Excel part declares more bytes than remain in the import budget. The streaming byte limit still applies.

## v0.2.0-beta.5

Needs TonkaGoCore v0.2.0-beta.22 or later. Security fixes.

- Excel files are read as a stream with fixed limits, at most 30 seconds. A prepared file of a few kilobytes could use gigabytes of memory or block the import for hours. Parts that the import does not need, for example pivot tables, are no longer unpacked.
- The CSV export of a channel also protects against formulas after a comma, semicolon, tab or line break, which matters for spreadsheets with another list separator. The import removes the added apostrophes.

## v0.2.0-beta.4

Needs TonkaGoCore v0.2.0-beta.19 or later. Adds the table `pim_channels`.

- Output channels: a channel names the fields and languages that an output needs. The page shows how complete the published objects are, what is missing, and exports them as CSV or JSON. Variants include the values of their product.

## v0.2.0-beta.3

Needs TonkaGoCore v0.2.0-beta.18 or later.

- Product variants: a table shows all combinations of up to three select fields, creates the missing variants and changes their values.

## v0.2.0-beta.2

- The page is in the Studio menu under **Structure**, next to the classes, instead of **Extensions**.

## v0.2.0-beta.1

Needs TonkaGoCore v0.2.0-beta.15 or later.

- Import of objects from CSV, Excel and JSON with column mapping, a check of every row and a preview.
