---
created_at: 2026-12-04T16:57:53.972446953Z
updated_at: 2026-12-04T16:57:53.972446953Z
---
# config_set keeps comments inside edited tables (2026-12-04)

Continues [[desktop-team-area-host-config]] / [[config-edit-ops]]. José: "conserva los comentarios del toml".

## What changed
internal/config/edit.go: managed tables are no longer replaced wholesale. `mergeTable` + `scanStatements`/`scanValue` walk the table body: owned keys (relayKeys/pushKeys/teamKeys) get the new value on their own line (indent, key spelling, spacing, trailing comment kept); `sameValue` keeps the exact original text when the value decodes equal (multi-line arrays with comments survive); keys no longer wanted lose only their line; new keys go after the last statement; a key absent from the file whose new value equals the default (`tableSpec.defaults`) is not added; unknown keys, comments, blanks untouched. New tables still appended via `tableSpec.text()`. Removed block.keep / trailingTrivia. Commit a2e471d.

## Verified
go test -race ./internal/config, daemon Config/Info/Gate tests; new TestRewriteTablesKeepsComments; round trip on a copy of the real ~/.config/agentd/config.toml: echoing the loaded relay/push/team values leaves the file byte-identical, changing host_label adds one line only.