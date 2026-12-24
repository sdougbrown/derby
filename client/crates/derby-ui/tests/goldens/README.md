# Derby UI goldens

`hosts-unified` and `phone-hosts-unified` show the same session and project IDs on two hosts. Studio is offline; only Oak Hill's selection is highlighted. `hosts-new-choice` shows New session without a selected session or project, so both hosts are offered.

`launch-chooser` and `phone-launch-chooser` show the stopped local daemon and a saved server. The phone reserves 47 px above and 34 px below the card. `launch-remote` keeps an invalid address beside its error, `launch-working` shows local daemon startup in progress and `host-menu` opens the switcher from Oak Hill. These scenes inject local status and places without accessing a desktop profile or service.

Choose the model above the composer to open `model-picker`. Type `ds` for `model-picker-filtered`: contiguous matches come first, then earlier subsequences. Up/Down stop at the ends; Home/End jump there. Enter chooses, Escape dismisses. `model-picker-error` keeps the rejected draft beside the search while the chip shows the effective model. Choose **Reasoning** for `effort-popover`, or press Shift+Tab in the idle composer to cycle levels. `phone-model-picker` and `phone-effort-popover` show both panels anchored above the composer at 390×844.

`work-git-*` covers the three read-only Git views, a clean tree and a truncated staged diff. Compare `phone-work-git-status` with `phone-work-git-diff` at 390×844: the selected Git tab stays in view, the long path truncates and the patch extends past the right edge inside its own two-axis viewport. The mobile input tests pan it and check the page width.

`work-*` covers project overview, ledger paging, read-only Markdown, inline retry, tasks, automations and source. `work-source*` shows a directory, partial literal search and a truncated preview. Compare `work-editor` with `work-editor-stale`: the owner’s 900-second draft stays in the editor while the refreshed 300-second version appears above it. `phone-work-source` and `phone-editor-stale` exercise the same paths at touch sizes. `phone-work-*` shows the full-width stack and tab strip, `phone-project-menu` the project action sheet, and `tablet-work-tasks` the same stacked rows beside the narrow sidebar. The project disclosure toggles sessions; the name opens Work. From a session row press Left, then Return to open its project.

`sidebar-terminal` shows terminal-created sessions under a Terminal section after the projects, with job and feed activity labels and a running session spinner.

`new-session-harness` advertises `derby.harness` with `agy` and selects it, showing the harness choice and the optional agy Model field. `new-session-placement` adds the node placements choice with Paddock labelled, `new-session-placement-stale` disables it with a muted note, and `new-session-empty-placements` hides it when the node reports none. `agy-composer` shows the same session with its reduced capabilities (no attachments, model/effort chips or steer) and the sidebar `agy` label. `sidebar-harness` shows the muted `agy` label on a non-poo row, and `sidebar-harness-placement` shows the placement id after the harness label.

The `transcript-*` scenes cover streaming and rich Markdown, attachment previews, tool calls, live and retired permissions, child status and compaction/handoff. `transcript-avenor-runs` and `phone-transcript-avenor-runs` show the live supervisor run tree: nesting by depth, a `needs permission` pill on the alert accent, a working row with its current tool, and one `2 finished` disclosure per parent. `avenor-run-inspector` shows the selected run's event window, usage totals and terminal Markdown output, reached by selecting a row and closed with Back or Escape. The live ask owns the only yellow button. Its expanded arguments are from an explicitly linked tool call, not from the native request. The selected sidebar scenes also capture the empty transcript and its typing hint.

The `overview-*` scenes show the Avenor screen a host that advertises `derby.avenor` gets from the sidebar. `overview-attention` shows the attention list above conversations grouped by node and directory, nested under their parent; `phone-overview-attention` is the same stack at 390×844. `overview-groups` lists the boards with member counts and summary previews. `overview-group-detail` opens one: pinned summary as Markdown, roster with live and stale members, post log and composer; `phone-overview-group-detail` is its phone sheet. `overview-group-conflict` keeps the draft under a version-conflict banner offering **Use theirs** and **Overwrite**. `overview-groups-readonly` disables Edit, the composer and Close with one line naming the missing operator token. `overview-workflows` lists instances with their templates, states and node counts; `overview-workflow-detail` reads one workflow's nodes, gates and events.
`composer-completion` and `composer-completion-working` show the slash skill popup over the idle and working composers: Up/Down wrap the selection, Tab or Enter completes, and Escape dismisses it without stopping the run. `composer-pasted` shows a multiline paste as one atomic `[Pasted 3 lines]` chip that expands on send.

The run inspector reads the newest 200 events and follows a run's `latest_seq` on each change hint; the supervisor paginates forward only, so earlier events are not reachable and the panel says so when the window is full.

`menu-open` captures the session race card. Compare `silks-sheet` (defaults) with `silks-cobalt` (Cobalt, Compact, Large) to check the saddlecloth, selection, spacing and text scale. Scene runs use no desktop appearance store.

From the repository root on Linux x86-64:

```sh
python3 scripts/derby-swiftshader.py
cd client
cargo test --locked -p derby-ui --test goldens
# After reviewing a deliberate change:
DERBY_BLESS=1 cargo test --locked -p derby-ui --test goldens
```

The installer fetches only the SwiftShader ICD, Vulkan loader, manifest and licence notice from Chrome for Testing 138.0.7204.168 into `.cache/swiftshader`, verifying SHA-256 for each. The test checks that pin offline. Without the ICD only `fixture_goldens` skips locally; recording and GitHub Actions require it. The desktop app never loads this cache. Change the renderer pin and regenerate these files in the same commit.

`cargo run --locked -p derby-ui --bin derby -- --list-scenes` lists the fixtures. Each uses bundled Inter and IBM Plex Mono, both `--theme dark` and `--theme light`, and `--at 0 --settle --scale 1`. Set `--size` by scene:

| Scene | Size |
| --- | --- |
| `phone-landscape-composer` | `844x390` |
| Other `phone-*` | `390x844` |
| `tablet-*` | `820x1180` |
| Desktop (all remaining scenes) | `1280x800` |

The CLI doesn't expose device insets. `phone-composer-attachments` supplies 47 px top and 34 px bottom; landscape supplies 44 px on each side and 21 px bottom. Both use the normal frame layout. The input tests separately set Rune's safe area and keyboard inset at runtime.

The test runs Rune's `--snap` and `--tree` separately and compares exact PNG bytes and the entire `accessibility` object (pretty-printed JSON). Other Vulkan implementations are not interchangeable.
