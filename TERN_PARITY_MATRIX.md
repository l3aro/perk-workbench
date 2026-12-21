# Ma trận parity Tern native

Tài liệu này đối chiếu action thực tế từ command registry / feature packages với bề mặt native Tern, bàn phím, chuột, driver và bằng chứng kiểm thử. Ký hiệu:

- ✅ Có và đã kiểm chứng (test hoặc click-through live).
- ◐ Có nhưng mới kiểm chứng một phần, hoặc phụ thuộc nền tảng Tern.
- ✗ Không port có chủ đích / giới hạn nền tảng.

## 1. Shell và điều hướng

| Action | Native Tern | Phím | Chuột | Ghi chú / bằng chứng |
|---|---|---|---|---|
| Command palette | Palette overlay | `Ctrl+K` | Nút `Commands` | Live mở palette, lọc, chọn action; test `ternview`. |
| Focus pane schema/workspace/log/assistant | `focus=1/2/3/10` | `Alt+1`..`Alt+4` (toàn cục), `1`..`4`, `Tab`/`Shift+Tab` | Click vùng pane | Live chat focus qua palette `Assistant`; test shell/chat/global shortcuts. |
| Switch workspace tab | Tab strip | `Alt+H`/`Alt+L` (toàn cục), `Shift+H`/`Shift+L` khi pane giữ phím | Click tab | Test `viewer_test.go`. |
| Fullscreen pane | `f` / nút expand | `f` | Nút header/chat | Test shell/chat; live trạng thái dock/fullscreen trước đó. |
| Help / Settings overlay | Overlay `helpOpen`, `settingsOpen` | `F1`, palette | Nút | F1 theo context (Connections/workspace); tests `viewer`; native settings chỉ hiển thị session facts. |
| Quit / quit confirm | Hộp confirm native | `Ctrl+C`, `Ctrl+Q` | Nút | Test `app` quit/read-only; `--pin` chặn quit. |
| Read-only / pinned session | Badge `READONLY`, chặn ghi | — | — | Tests `app`/`ternview`; live `--pin` giữ target. |

## 2. Connection và plugin

| Action | Native Tern | Phím | Chuột | Ghi chú / bằng chứng |
|---|---|---|---|---|
| Mở connection từ target CLI | Tự kết nối | — | — | Live SQLite, MySQL, PostgreSQL, MongoDB; test `parseTarget`. |
| Connection screen: profile list, add/edit/test/delete/connect | Form native | `Ctrl+O` mở; `↑/↓`/`j/k`, `Enter` connect, `e` edit, `n` new, `/` filter, `Ctrl+Enter` connect, `Ctrl+S` save, `Ctrl+T` test, `Esc` back | Nút/ô nhập | Tests `connection_native_test.go` (Enter/search/edit/picker filter), `connection_security_test.go`. |
| SQLite file picker | Form native | `↑/↓`/`j/k`, `/` filter, `Home`/`End`, `PgUp`/`PgDn`, `Enter` choose, `Esc` clear/cancel | Nút/ô nhập | Tests `connection_native_test.go` (`TestConnectionSQLitePicker*`). |
| Credential che + reveal | Trường secret có nút Show/Hide | — | Nút | Tests và live AI settings secret; connection form tests. |
| Plugin list/status/refresh/inspect/enable/remove | Plugin manager native | `Ctrl+Shift+P` | Nút sidebar | Tests `plugin_native_test.go`; live mở Plugins, chọn mysql, thấy Restart/Remove. |
| Plugin restart + reconnect | Confirm modal, tự reconnect target | — | Nút `Restart plugin…` → `Restart` | Live MySQL: PID plugin đổi `117129 → 117556`, sidebar `office(8)` load lại; test `plugin_control_test.go`. |
| Plugin failure / terminal close | Thông báo actionable, giữ result cũ | — | — | Tests `plugin_control_test.go`, `tern_chat_error_test.go`. |

## 3. Schema, DDL và Structure

| Action | Native Tern | Phím | Chuột | Ghi chú / bằng chứng |
|---|---|---|---|---|
| Schema tree, filter fuzzy/glob, collapse/expand | `ui.List` native | `/`, `h/l`, `Enter` | Click item/nút | Tests `schema_native_test.go`; live sidebar cả 4 driver. |
| Tabs SQL / Browse / Columns / Indexes / Foreign Keys / custom | `ui.Tabs` | `H`/`L`, `Shift+H/L` | Click tab | Tests `schema_*`, `workspace_view_test.go`; live SQL/Browse/Diagram. |
| Scope Diagram tab | `ui.Scroll` + `ui.Md` Mermaid flowchart | `D` / palette | Nút/palette | Tests `ternview/diagram_test.go`, `app/tern_scope_diagram_test.go`; host có Source/Copy/Open. |
| Focus relationship diagram (Foreign Keys) | `ui.Scroll` + `ui.Md` Mermaid flowchart | `g`, `{`/`}` | Palette | Tests `ternview/diagram_test.go`; dùng chung graph Mermaid với TUI. |
| Focus index diagram (Indexes) | `ui.Scroll` + `ui.Md` Mermaid flowchart, annotation `PK`/`UQ`/`IDX` | `g`, `{`/`}` | Palette | Tests `ternview/diagram_test.go`; toggle off xem bảng index đầy đủ. |
| Terminal diagrams | Mermaid flowchart render bằng `mermaidascii`, màu theme truecolor | `g`, `{`/`}` | Nút | Tests `diagram`, `schema`, `app/focus_diagram_test.go`, `relationship_diagram_test.go`; fallback list + `f` khi không đủ chỗ. |
| Create/rename/drop table/database/schema | Schema form/confirm | `a`, `m`/`r`, `d`, `A` | Nút/palette | Tests `schema_native.go`; live add-column; form dùng chung. |
| Add/alter/drop column | Schema form | `a`, `Enter`, `d` | Nút/palette | Live MySQL/PostgreSQL add-column; test `schema_form_native_test.go`. |
| Create/edit/drop index | Schema form | `n`, `Enter`, `d` | Nút/palette | Test `schema_form_native_test.go`; form native. |
| Create/edit/drop foreign key | Schema form | `N`, `Enter`, `d` | Nút/palette | Test `schema_form_native_test.go`; form native. |
| Confirm DDL phá hủy | Modal confirm | `Enter`/`Esc` | Nút | Tests confirm; live delete row/document. |
| Read-only chặn DDL/ghi | Ẩn/chặn action | — | — | Tests capability/read-only. |

## 4. Query editor, results và Query Log

| Action | Native Tern | Phím | Chuột | Ghi chú / bằng chứng |
|---|---|---|---|---|
| Editor multiline, Unicode, selection, undo/redo | `ui.Editor` native editing | `Ctrl+Z/Y`, `Ctrl+Home/End` | Click/chọn | Test `viewer_test.go`; live sửa lỗi precedence chữ `m`; Ctrl+Home/End đã kiểm live trước đó. |
| Query history / next / previous | History list | `Ctrl+P/N` | Nút `Previous/Next query` | Live trước đó; tests editor/history. |
| Completion popup + inline ghost | Popup + `Ghost` | `Ctrl+Space`, `Tab` | Click item | Test `completion_native_test.go`; live ghost xuất hiện khi gõ. |
| Run query async / cancel | Nút Run/Cancel, toast | `F5`, `Ctrl+Enter`, `Esc` | Nút | Live SQLite/MySQL/PostgreSQL/MongoDB; tests execute/cancel. |
| Failed query giữ bảng cũ | Shared query contract | — | — | Tests `query_execution_test.go`; live query lỗi ghi Query Log `failed`. |
| Result grid 500×300, chọn ô, cuộn cửa sổ, Home/End, page | `ui.Table` selectable | `Arrow`, `PgUp/Dn`, `Home/End`, `Ctrl+Home/End` | Click/scroll | Tests grid/results; planar scroll API là giới hạn Tern. |
| Visual explain | Graph/Summary/Raw plan views, node detail, cost heat/mismatch, `p` toggles view, arrows select | `e` on log, `alt+e`/palette on draft, `p` view | Picker + Explain draft + plan tabs | Driver-provided modes/plans (`ExplainProvider`); tests drivers + app + Tern native views. |
| External editor | Launch `$EDITOR` | `Ctrl+E` | Nút `Edit` | Test `external_editor_native_test.go`. |
| Query Log bảng, detail, copy, replay/load, explain, paging | `ui.Table` + detail | `Enter`, `y`, `e`, `n/p`, `g/G` | Nút/click | Live entry insert/delete/ALTER/document; tests query log. |
| Query Log detail read-only + Copy | Modal/detail native | `Enter`/`Esc`, nút Copy | Nút | Tests và live notification detail tương tự. |

## 5. Browse và ghi dữ liệu

| Action | Native Tern | Phím | Chuột | Ghi chú / bằng chứng |
|---|---|---|---|---|
| Browse table/view/collection async | `ui.Table` + filters | `/`, `s`, `r`, `n/p`, `Ctrl+PgUp/Dn` | Nút toolbar | Tests browse; live MySQL/PostgreSQL/MongoDB. |
| Filter nhiều cột, sort, limit 25/50/100/250, paging | Filter form/select | Form + `F5` | Nút | Tests browse filter/pager. |
| Cell detail / copy | Dialog native | `Enter`, `v` | Nút | Test cell viewer; không có clipboard programmatic (`y` = giới hạn SDK). |
| Insert row (DEFAULT/NULL/VALUE) | Form native + confirm | `a`, form keys | Nút `Insert row` | Live MySQL `TestLine`, PostgreSQL `T999`; tests `browse_write_native_test.go`. |
| Edit row / edit cell | Form native + confirm | `e`, `i` | Nút | Tests browse write; form native. |
| Delete row | Confirm + reload trang | `d` | Nút `Delete row` | Live MySQL/PostgreSQL; tests. |
| Document insert/replace/delete (MongoDB) | Document editor native + confirm | `a/e/d` (palette/nút) | Nút `New/Edit/Delete document` | Live MongoDB 3 thao tác; sửa wrapper plugin che `DocumentWriter`, thêm Delete document, route qua model ghi Query Log; tests `document_native_test.go`, `tern_browse_write_test.go`. |
| Document write preview + approval/read-only | Confirm modal | `Enter`/`Esc` | Nút | Tests document editor; read-only chặn. |
| Workspace view custom (MongoDB `Stats`) | Native tab | Tab | Click tab | Live MongoDB workspace; test `workspace_view_test.go`; đã giữ capability khi bọc workspace. |

## 6. Notification

| Action | Native Tern | Phím | Chuột | Ghi chú / bằng chứng |
|---|---|---|---|---|
| Popup toast | `ui.Toast` trong status dock, TTL cấu hình | — | Click mở sheet | Live toast `running query` quan sát với timeout 60s; tests notification. |
| Bell count + history sheet | Nút bell + side sheet | — | Click bell/entry | Live SQLite restart: bell `2`, sheet mục `Tern viewer: EOF`, `running query`, detail read-only + Copy, Escape đóng. |
| Persistence theo connection scope | SQLite `data.db` bảng `notifications` | — | — | Live SQLite: restart cùng `XDG_CONFIG_HOME` load lại history; tests `notification_test.go`. |
| Persistence với target trực tiếp non-SQLite | Cần kiểm tra thêm | — | — | Phát hiện khi test MySQL `--pin`: `connections.json` không lưu profile target trực tiếp nên history không gắn scope ổn định qua restart; chưa sửa trong đợt này. |

## 7. AI Chat và AI settings

| Action | Native Tern | Phím | Chuột | Ghi chú / bằng chứng |
|---|---|---|---|---|
| Dock phải mặc định, ẩn/hiện, fullscreen | Pane 4 dock/fullscreen | `Ctrl+G`, `4`, `f` | Nút expand | Live + tests `chat_dock_native_test.go`. |
| Empty state, suggestion, conversation list/new/switch/delete/clear | Chat native | `Tab` điều khiển | Nút/tab | Live fake AI tạo conversation `Test conversation`; tests chat lifecycle. |
| Slash command list + params | Slash popup | `/`, `Tab`, `Enter` | Click item | Tests `chat_slash_native_test.go`; các command `/yolo on|off`, `/share on|off`, `/compact ...` live thủ công trước đó. |
| Streaming text | Stream events → message | — | — | Live fake AI trả lời `Done: read and wrote.`; tests chat stream. |
| Tool `sql_read` tự động | Tool activity → message | — | — | Live fake OpenAI server: request tool `sql_read`, vòng `assistant+tool`, kết quả trả về model. |
| Tool `sql_write` approval | Modal `Approve database write?` hiển thị target + SQL | `Enter`/`Esc` | Nút `Approve write`/`Cancel` | Live: trước approve DB chưa có row; sau approve row `TestAI` được insert, fake server nhận tool result và trả final text. Unit tests bao reject/stale approval. |
| Apply SQL từ chat | `Ctrl+A`/action | `Ctrl+A` | Nút | Tests `chat_apply_sql`/assistant write. |
| AI settings 3 lớp Providers/Models/Roles | Overlay tabs + `ui.Table`, row actions | Điều hướng form | Nút/tab | Live: mở `AI setup` từ palette, thấy tab `Providers (1) / Models (1) / Roles (1/3)`, bảng fake provider, nút Edit/Delete/Add provider, form Add provider, secret mask + Show/Hide (hiện `env:OPENAI_API_KEY`). CRUD đầy đủ add/model/role/save mới ở unit tests `ai_settings_native_test.go`, `ai_native_config_test.go`. |
| Delete guards provider/model/role | Chặn xóa khi role/model còn dùng | — | Nút | Unit tests `ai_settings_native_test.go`. |

## 8. Giới hạn nền tảng / không port

| Mục | Trạng thái | Lý do |
|---|---|---|
| `y` yank clipboard | ✗ | SDK không có clipboard programmatic; dùng nút Copy trong detail. |
| Scroll API ảo hóa | ✗ | Viewer không truy cập `Surface.Scroll/Reveal`; dùng cửa sổ cuộn 18×6. |
| Context menu `,` | ✗ | Quyết định không port; native dùng toolbar/modal/palette. |
| Theme/appearance/keybindings native | Tiện ích Tern | Giữ Tern-owned; native chỉ hiển thị session facts. |
| IME thật / selection preedit | ◐ | Native editing dùng node riêng; kết hợp preedit/commit còn phụ thuộc host Tern, cần thiết bị IME thật. |
| Screen reader thật | ◐ | Chỉ soi accessibility tree (roles/labels/actions); chưa chạy screen reader thật. |

## 9. Release gate theo driver và bề mặt

| Hạng mục | SQLite | MySQL | PostgreSQL | MongoDB | Bằng chứng |
|---|---|---|---|---|---|
| Connect + schema sidebar | ✅ | ✅ | ✅ | ✅ | Live native Tern; demo/chinook + demo stack. |
| Query chạy + Query Log | ✅ | ✅ | ✅ | ✅ | Live `select 1`, `select count(*)`, `db.movies.findOne()`. |
| Row write (insert/delete) | Tests | ✅ live | ✅ live | — | MySQL/PostgreSQL live insert+delete; unit tests shared. |
| DDL add-column | Tests | ✅ live | ✅ live | — | Live MySQL/PostgreSQL; test schema native. |
| Document insert/replace/delete | — | — | — | ✅ live | Live MongoDB, restore dữ liệu demo. |
| Plugin restart + reconnect | — | ✅ live | — | — | MySQL PID đổi và sidebar load lại; unit tests chung. |
| Read-only / `--pin` | ✅ tests/live | ✅ live `--pin` | ✅ live `--pin` | ✅ live `--pin` | CLI/flag + read-only tests; lưu ý history direct non-SQLite ở mục 6. |
| Cancel / failed query giữ bảng cũ | ✅ tests/live | tests | tests | tests | Contract test chung; live query lỗi giữ result rỗng/Query Log. |
| Unicode / dữ liệu dài | ✅ tests | tests | tests | tests | Tests shared display cap 500×300; chưa live Unicode dài cho từng driver. |
| Dark/light | ✅ live trước đó | — | — | — | Trước đây chụp cả hai theme; chưa lặp lại sau thay đổi cuối. |
| Resize / TTY cleanup / terminal thường | Tests | Tests | Tests | Tests | `TestBuiltHostSQLitePTYReachesReady`, shell tests; chưa lặp lại toàn bộ ma trận trên terminal thường. |
| Accessibility tree | ✅ | ✅ | ✅ | ✅ | Roles/labels/nút được soi qua `tern ctl tree`; screen reader thật chưa làm. |
| `TERN_TSP=0` | Tests | Tests | Tests | Tests | Đường TUI thường/shell tests; chưa click-through từng driver trong đợt này. |

## 10. Việc còn mở / rủi ro đã biết

1. History persistence cho target trực tiếp non-SQLite (`--pin mysql:...`) chưa ổn định scope vì profile không được ghi với target/connection fields; SQLite trực tiếp đã ổn.
2. AI settings CRUD live mới xác nhận mở overlay, tabs, bảng, form add provider, secret reveal; chưa tự động hóa đầy đủ add/edit/delete/save trên Tern.
3. IME thật, screen reader thật, TTY cleanup và resize toàn bộ ma trận cần môi trường/thiết bị.
4. CLI cancel/confirm/read-only/plugin failure đã có test package; chưa click-through lại từng tổ hợp driver × terminal thường trong đợt này.

## 11. Data transfer, SQL files, SSH, schema insight

| Action | Native Tern | Phím / palette | Ghi chú / bằng chứng |
|---|---|---|---|
| Export result set ra CSV/TSV/JSON | Palette `Export query result to file` | Palette `export result` / `Ctrl+X` | Host `ternDataAction` export; test `tern_data_test.go`. TUI có hộp thoại xác nhận ghi đè; Tern báo lỗi nếu không ghi được. |
| Copy toàn bộ result set | Palette `Copy result set` mở TSV + nút Copy | `Ctrl+Y` / palette `copy result set` | Test `TestResultSetCopyDetail`, `TestCopyCurrentResultSetCopiesTSV`. |
| Import file (CSV/TSV/JSON, row hoặc document) | Palette `Import data from file` | Palette `import file` / `Alt+I` (Browse) | Host `ternDataAction` import; test `TestTernDataActionImport`, `TestImportFormImportsCSVIntoSqliteTable`. Read-only bị chặn. |
| Chạy file `.sql` | Palette `Run SQL file` | Palette `run SQL file` / `Alt+O` | Host chạy tuần tự, dừng ở lỗi đầu; test `TestTernDataActionRunSQLFile`, `TestSQLFileRunsStatementsInOrderAndStopsOnError`, splitter `internal/sql`. |
| Chạy đoạn SQL được chọn | Native selection | Shift+Arrow/Home/End hoặc `Ctrl+A`, rồi F5/Ctrl+Enter | Test `TestRunQueryUsesEditorSelection`, `TestQueryTextareaShiftSelectionAndDelete`, `TestExecuteQueryRunsOnlySelection`. |
| SSH tunnel cho MySQL/PostgreSQL | Trường SSH trong connection form | Trường SSH trong connection form | `internal/sshunnel` (end-to-end test với SSH server nội bộ), `TestTunnelPlanRewritesTargetToLoopback`, `TestUpdateOpenClosesSupersededAndFailedTunnels`. Chưa live SSH server ngoài. |
| Schema objects ngoài table (view/trigger/routine/sequence + định nghĩa) | `v`/Enter với object không browse được; palette `Show definition` | `v` / palette `definition`; Enter với trigger/routine/sequence | Drivers SQLite/MySQL/PostgreSQL; test `TestListSchemaIncludesTriggersAndViewDefinitions`, `TestSchemaDefinitionViewerAndLineage`, `TestSchemaDefinitionAndLineageDetails`; đã smoke MySQL/PostgreSQL thật. |
| Schema diff | Palette `Schema diff` (nhập tên profile) | Palette `schema diff` | `internal/schemadiff`; test `TestTernDataAction`/`TestSchemaDiffDoneDisplaysReport`, `TestBuildSchemaSnapshot...` (Tern chưa có test riêng). |
| Lineage | Palette `Column lineage` (mức bảng) | Palette `column lineage` (bảng/cột đang chọn ở tab Columns) | `internal/lineage`; test package + `TestSchemaDefinitionViewerAndLineage`, `TestSchemaDefinitionAndLineageDetails`. |
