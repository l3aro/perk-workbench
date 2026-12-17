# Tern native parity plan

## Mục tiêu và nguyên tắc

Perk Workbench trên Tern có chức năng và quy tắc an toàn tương ứng với TUI hiện tại; hai giao diện dùng chung state, workflow, database services và cấu hình. TSP chỉ là lớp trình bày và input. Terminal không hỗ trợ TSP tiếp tục dùng TUI. Chỉ một runtime sở hữu TTY tại một thời điểm.

Tern dùng dispatcher gửi request vào model chính; snapshot chỉ phục vụ hiển thị và không thay thế model. Giữ TUI hoạt động trong suốt quá trình; chỉ coi là parity khi action chạy native đầy đủ, không tính fallback.

## Quyết định phạm vi (2026-12-15)

Các mục dưới đây là phạm vi đã chốt cho từng khu vực:

- **DDL native: parity đầy đủ.** Create/rename/delete database và schema, sửa column, create/edit/delete foreign key, edit index (kể cả unique/type theo driver), bên cạnh table/add-drop column/create-drop index. Giữ confirm cho thao tác phá hủy và kiểm tra khả năng driver như TUI.
- **Browse row limit:** limit chỉnh được trong filter panel, truyền qua `BrowseOptions.Limit`; bỏ hằng số 100 cố định. Giữ paging và sort khi đổi limit.
- **Completion:** popup danh sách do app vẽ, mở bằng Ctrl+Space, điều hướng j/k/↑/↓, Enter/Tab chấp nhận, Esc đóng. Không dựa vào selection của Tern; chèn theo caret hiện tại. Giữ ghost inline làm preview.
- **Chat:** render Markdown, apply SQL vào editor (Ctrl+A), slash commands (`/new`, `/history`, `/yolo on|off`, `/share on|off`), clear/delete conversation (Ctrl+L/Ctrl+D) và provider/AI setup wizard. Giữ approval và prompt history hiện có.
- **Palette:** sinh từ toàn bộ command registry như CLI, kèm availability theo state/focus; bỏ shortlist. CLI đổi mặc định `app.palette` sang Ctrl+K để khớp TSP.
- **Results grid:** scroll liên tục cả dòng và cột, selection reveal như TUI; bỏ phân trang 18×3. Giữ giới hạn 500 dòng/300 rune mỗi ô.
- **Settings:** giữ Tern-owned: theme/appearance thuộc Tern; không map `config.json` keybindings và không persist toggle vim native. Native vẫn nhận `VimMode` từ snapshot và toggle bằng badge.
- **Tiện ích TUI port:** phím yank/copy `y` cho cell và query log; focus pane 1/2/3/4; fullscreen pane `f`. Không làm context menu `,` (native dùng nút trên toolbar/modal).
- **Release gate:** kiểm chứng ghi native trên SQLite, MySQL, PostgreSQL và MongoDB document write (insert/replace/delete), kèm read-only, `--pin`, cancel, reconnect, Unicode và dữ liệu dài.

## Đã triển khai

- **Runtime/state:** dispatcher có kiểu, routing async qua model chính, session/connection/request ID, revision snapshot, query cancel giữ kết quả trước, chờ các lượt đọc kết thúc trước khi đóng service. Khi có TSP lúc khởi động, tiến trình chạy native-only (headless state engine, Tern sở hữu TTY); không có TSP thì TUI chạy như cũ (`TERN_TSP=0`, terminal thường, screen/zellij hoặc tmux không có Tern). Esc chỉ đóng dialog; Ctrl+Q mở dialog Disconnect (D) / Quit (Q) / Cancel (C).
- **Grid và results/browse:** grid `el.Table` chọn từng ô bằng bàn phím/chuột, `aria-selected`, cuộn cửa sổ liên tục 18 dòng × 6 cột bám selection, chi tiết giá trị gốc + copy, Home/End/Ctrl+Home/End, phân trang dữ liệu Browse bằng nút hoặc Ctrl+PageUp/Down. Giữ 500 dòng/300 rune mỗi ô. Query Log là bảng ghim dưới cùng bên phải.
- **Shell, schema và DDL:** bố cục pane giống TUI, focus pane 1/2/3/4, fullscreen `f`, palette theo action khả dụng, help/settings overlay, confirmations là modal overlay. Sidebar schema có filter fuzzy/glob dùng chung, thu gọn/mở rộng, cây object, tabs `SQL | Browse | Columns | Indexes | Foreign Keys`, `SQL | Diagram`. Assistant là pane bên phải mặc định khi AI bật (Ctrl+G ẩn/hiện, `4` focus, nút expand hoặc `f` khi focus controls để fullscreen riêng). Structure dùng `ui.Table`. Diagram dùng chung một nguồn Mermaid flowchart canonical (`internal/workbench/diagram`): Tern đưa source vào `ui.Md` để host vẽ SVG (Source/Copy/Open) trong `ui.Scroll`; TUI vẽ cùng source bằng renderer pure-Go `mermaidascii` có màu truecolor. Scope Diagram tab tải async, có retry, quan hệ cha→con với cardinality `1 : 1`/`1 : N` suy luận từ unique/primary-key index của bảng con; mapping cột nằm trên node con. Tab Indexes/Foreign Keys có toggle `g` và depth `{`/`}` cho focus diagram; index diagram dùng annotation `PK`/`UQ`/`IDX` rút gọn (toggle off xem bảng index đầy đủ), palette có toggle/depth actions. DDL native đầy đủ: create/rename/drop table/database/schema, add/alter/drop column, create/replace/drop index, create/edit/drop foreign key; read-only ẩn/chặn thao tác; tự tải lại section liên quan.
- **Browse:** đọc table/view/collection async có cancel, filter nhiều cột (LIKE/pattern/so sánh/NULL), sort xoay vòng, paging, đổi limit 25/50/100/250, cell viewer/copy. Ghi row native: insert (DEFAULT/NULL/VALUE), edit cell, delete row với identity có kiểu, confirm, kiểm tra read-only và `RowsAffected == 1`, reload trang hiện tại. Có document editor native cho MongoDB (insert/replace/delete document), Delete document qua nút/palette/phím `d`, confirm và ghi Query Log; test tầng view/controller đầy đủ.
- **Query, editor và log:** editor multiline, Unicode/IME preedit/commit, selection + thay/xóa vùng chọn, undo/redo, history Ctrl+P/N, Ctrl+Left/Right theo từ Unicode, Ctrl+Home/End, Home/End theo dòng, validation, external editor (Ctrl+E), completion popup Ctrl+Space + ghost inline, Explain, Query Log chi tiết/paging/replay. Vim insert mode dùng node editor riêng không có `mode` label để Tern giữ native editing (selection/IME), còn normal mode vẫn tắt native editing. Đã sửa precedence của shortcut `m`/`r` từng nuốt chữ `m` khi gõ trong editor.
- **Connections, plugins và settings:** màn hình connection native (profile, TLS, file picker SQLite, test/connect, credential che, confirm remote không TLS); `--pin` và read-only giữ qua chuyển connection. Plugin manager dùng loader/config thật: status live, refresh, inspect/hash preview, enable, remove, restart và confirm gắn action/target; approve băm file trước/sau inspect. Settings overlay chỉ hiển thị session facts; theme/keybindings thuộc Tern. VimMode nhận từ snapshot, toggle bằng badge.
- **AI, notification và tiện ích:** notification popup + sheet history/detail, không phá draft/detail đang xem. Chat native dùng workflow chính cho gửi, streaming, history, hủy, approval; pane docked bên phải mặc định với header compact, nút expand/fullscreen và exit; thread dùng Tern `message`/`md` (GFM, code highlight), empty state có `suggestions` (rows ở dock, cards khi fullscreen), tool activity/`spinner`/lỗi dùng `tool`; slash command menu dạng `list` nổi trên composer (gõ `/` để mở, filter, Up/Down/Ctrl+K/J, Tab/Enter, click, Escape), completion hai cấp cho command có tham số ở cả native và TUI (`/yolo` → `/yolo on|off`, `/share` → `/share on|off`), `/new`, `/history`; Apply SQL Ctrl+A; Clear/Delete Ctrl+L/Ctrl+D. AI settings CRUD 3 lớp ở cả native Tern và TUI wizard: providers (endpoint + API driver + auth token), models thuộc provider kèm API driver override (`model_api`), roles `assistant`/`oracle`/`spark` (provider + model + system prompt); form native hỗ trợ focus/caret, masked secret, select provider/model và confirm khi xóa; lưu user AI config rồi reload client. Phím `r` reset sort/filter, `s` sort cột đang chọn.
- **Kiểm chứng đã chạy:** test race cho query/cancel/session cũ; Tern headless cho SQLite (query, Browse, ghi row, DDL add column, Explain, lọc/sort, notifications, chat một lượt, plugin manager); PostgreSQL 18 cô lập cho thu gọn schema và test tích hợp FK composite/constraint trùng tên; MongoDB 8 cô lập cho filter, sort, kết quả rỗng không metadata, document write; MySQL live service test cho add/alter/drop column, index replace/drop, FK create/drop; `TERN_TSP=0` mở TUI thường và chạy `select 42`; test race cho chat/ternview và kiểm tra live trên Tern cho slash command menu cùng `/yolo on|off` và `/share on|off`; PTY smoke `TestBuiltHostSQLitePTYReachesReady` exit sạch sau Ctrl+C (đã sửa lỗi auto-probe Tern lần hai trong TUI nuốt phím trong giây đầu).

## Đã kiểm chứng live

- **Driver native UI:** MySQL 8.4 (`office`, 8 bảng) query + insert/delete row + add-column DDL; PostgreSQL 18 (`employees`) query + insert/delete row + add-column DDL; MongoDB 8 (`atlas`, 7 collection) query + insert/replace/delete document. Đã sửa wrapper plugin che mất `RowWriter`/`DocumentWriter` khi có custom workspace view, thêm Delete document native kèm test, route document write qua model để ghi Query Log/status. Reconnect sau plugin restart kiểm live MySQL: PID plugin đổi, sidebar `office(8)` load lại; unit tests `plugin_control_test.go` bao restart thất bại/crashed session.
- **Notification:** toast `running query` với timeout 60s; bell đếm entry; sheet history/detail read-only + Copy; Escape đóng; persistence sau restart với SQLite trực tiếp cùng `XDG_CONFIG_HOME`.
- **Chat và phím:** fake OpenAI-compatible server xác nhận streaming/final message, `sql_read` tự chạy, `sql_write` approval (DB chưa đổi trước approve, đổi sau approve, tool result quay lại model); AI settings live xác nhận 3 tab, bảng, Edit/Delete/Add provider, form và secret mask/Show/Hide. Ctrl+Enter, Ctrl+P/N, Ctrl+Z/Y, Ctrl+Home/End đã xác minh live. Chat dock/empty state/suggestion/slash commands/fullscreen/Ctrl+G đã kiểm thủ công.

## Còn lại

- [ ] **Chat end-to-end.** Click-through đầy đủ CRUD 3 lớp (provider/model/role: add/edit/delete/save) trên Tern thật; hiện mới live bảng/form Add provider/secret mask, còn lại dựa vào unit tests. Chạy thêm với provider thật nếu cần, ngoài fake server.
- [ ] **IME và selection.** Còn kiểm thử IME thật trên thiết bị. Tern host hiện gửi key thay vì `edit` khi `preedit`→`commit` nên app không thay được vùng chọn; scenario `select-text` không tạo selection trên `textarea.tv-input` rỗng. Vim insert mode đã sửa để giữ native editing.
- [ ] **Hiệu năng và accessibility.** Đo lại render grid trên Tern thật với cửa sổ cuộn mới; kiểm thử screen reader thật (mới soi accessibility tree).
- [ ] **Parity matrix và release gate.** Ma trận action đã lập tại `TERN_PARITY_MATRIX.md`. Còn chạy đủ: SQLite/MySQL/PostgreSQL/MongoDB × plugin failure, cancel, confirmation, read-only, `--pin`; Unicode + dữ liệu dài từng driver; Tern dark/light sau thay đổi cuối; resize; accessibility tree; TTY cleanup; `TERN_TSP=0` và terminal thường. Rủi ro mở: history persistence cho target trực tiếp non-SQLite chưa gắn được profile scope ổn định.

## Giới hạn nền tảng / không làm

- **Scroll API:** `Surface.Scroll`/`Reveal` thuộc host surface, viewer không truy cập được; dùng cửa sổ cuộn thay vì render 500 hàng. `Resize` không báo chiều cao viewport.
- **Yank `y`:** SDK chỉ copy qua field button (`Act: "copy"`), không có clipboard programmatic; cell/query log copy bằng nút Copy trong detail.
- **Context menu `,`:** không port theo quyết định; native dùng nút trên toolbar/modal.
- **Settings native:** theme/appearance/keybindings thuộc Tern, không map `config.json`; native chỉ hiển thị session facts và nhận `VimMode` từ snapshot.

## Thứ tự ưu tiên

1. Release gate theo `TERN_PARITY_MATRIX.md`, gồm rủi ro mở history persistence cho target trực tiếp non-SQLite.
2. Chat end-to-end: click-through đầy đủ AI settings CRUD 3 lớp và provider thật.
3. IME/selection thật trên thiết bị và xử lý giới hạn `preedit`→`commit` của Tern host nếu còn trong phạm vi.
4. Đo hiệu năng grid trên Tern thật và kiểm thử screen reader.
